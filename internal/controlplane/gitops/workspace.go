package gitops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

const workspaceRoot = "gitops-workspaces"

var (
	ErrRevisionConflict = Code("REVISION_CONFLICT")
	ErrBranchProtected  = Code("BRANCH_PROTECTED")
	ErrMergeConflict    = Code("MERGE_CONFLICT")
	ErrWorkspaceBusy    = Code("WORKSPACE_BUSY")
	ErrInvalidPath      = Code("INVALID_PATH")
	ErrInvalidReference = Code("INVALID_REFERENCE")
)

// WorkspaceService 提供不接触实例运行目录的 GitOps 工作区、基线和密钥预检。
type WorkspaceService struct{ db *gorm.DB }

func NewWorkspaceService(db *gorm.DB) *WorkspaceService { return &WorkspaceService{db: db} }

func validateWorkspacePath(path string) bool {
	if path == "" || filepath.IsAbs(path) || strings.ContainsRune(path, '\x00') {
		return false
	}
	clean := filepath.ToSlash(filepath.Clean(path))
	return clean == path && clean != "." && !strings.HasPrefix(clean, "../") && clean != ".." && !strings.Contains(clean, "/../")
}

func (s *WorkspaceService) CreateWorkspace(ctx context.Context, ownerID, sourceID uint, branch string) (*model.GitOpsWorkspace, error) {
	if ownerID == 0 || sourceID == 0 || !validBranch(branch) {
		return nil, ErrInvalidRequest
	}
	var src model.GitOpsSource
	if err := s.db.WithContext(ctx).First(&src, sourceID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if !src.Enabled {
		return nil, ErrSourceDisabled
	}
	ws := &model.GitOpsWorkspace{SourceID: sourceID, OwnerID: ownerID, Branch: branch, HeadCommit: src.Commit, State: "ready", Revision: 1}
	// 物理根只由工作区 ID 构造，禁止落到实例/世界/备份目录。
	if err := s.db.WithContext(ctx).Create(ws).Error; err != nil {
		return nil, err
	}
	ws.RootPath = filepath.Join(workspaceRoot, fmt.Sprint(ownerID), fmt.Sprint(ws.ID))
	if err := s.db.WithContext(ctx).Model(ws).Update("root_path", ws.RootPath).Error; err != nil {
		return nil, err
	}
	return ws, nil
}

func (s *WorkspaceService) workspace(ctx context.Context, id, ownerID uint) (*model.GitOpsWorkspace, error) {
	var ws model.GitOpsWorkspace
	q := s.db.WithContext(ctx).Where("id = ? AND owner_id = ?", id, ownerID).First(&ws)
	if errors.Is(q.Error, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &ws, q.Error
}

func (s *WorkspaceService) GetWorkspace(ctx context.Context, id, ownerID uint) (*model.GitOpsWorkspace, error) {
	return s.workspace(ctx, id, ownerID)
}

func (s *WorkspaceService) ListWorkspaces(ctx context.Context, ownerID uint, page, pageSize int, state string) ([]model.GitOpsWorkspace, int64, error) {
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 50
	}
	q := s.db.WithContext(ctx).Model(&model.GitOpsWorkspace{}).Where("owner_id = ?", ownerID)
	if state != "" {
		q = q.Where("state = ?", state)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var out []model.GitOpsWorkspace
	err := q.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&out).Error
	return out, total, err
}

func (s *WorkspaceService) Files(ctx context.Context, id, ownerID uint, path string) ([]model.GitOpsWorkspaceFile, error) {
	if path != "" && !validateWorkspacePath(path) {
		return nil, ErrInvalidPath
	}
	if _, err := s.workspace(ctx, id, ownerID); err != nil {
		return nil, err
	}
	q := s.db.WithContext(ctx).Where("workspace_id = ?", id)
	if path != "" {
		q = q.Where("path = ?", path)
	}
	var files []model.GitOpsWorkspaceFile
	err := q.Order("path ASC").Find(&files).Error
	return files, err
}

func (s *WorkspaceService) WriteFile(ctx context.Context, id, ownerID uint, path, content string, revision uint64) (*model.GitOpsWorkspaceFile, error) {
	if !validateWorkspacePath(path) {
		return nil, ErrInvalidPath
	}
	var out model.GitOpsWorkspaceFile
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ws model.GitOpsWorkspace
		if err := tx.Where("id = ? AND owner_id = ?", id, ownerID).First(&ws).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		var file model.GitOpsWorkspaceFile
		q := tx.Where("workspace_id = ? AND path = ?", id, path).First(&file)
		if q.Error != nil && !errors.Is(q.Error, gorm.ErrRecordNotFound) {
			return q.Error
		}
		if errors.Is(q.Error, gorm.ErrRecordNotFound) {
			if revision != 0 {
				return ErrRevisionConflict
			}
			file = model.GitOpsWorkspaceFile{WorkspaceID: id, Path: path, Content: content, BaseContent: "", Revision: 1}
			if err := tx.Create(&file).Error; err != nil {
				return err
			}
		} else {
			if revision != file.Revision {
				return ErrRevisionConflict
			}
			file.Content, file.Revision, file.Staged = content, file.Revision+1, false
			if err := tx.Save(&file).Error; err != nil {
				return err
			}
		}
		ws.Revision++
		if err := tx.Model(&ws).Updates(map[string]any{"revision": ws.Revision, "state": "dirty"}).Error; err != nil {
			return err
		}
		out = file
		return nil
	})
	return &out, err
}

func (s *WorkspaceService) setStaged(ctx context.Context, id, ownerID uint, paths []string, staged bool) (int, error) {
	if len(paths) == 0 {
		return 0, ErrInvalidRequest
	}
	if _, err := s.workspace(ctx, id, ownerID); err != nil {
		return 0, err
	}
	for _, path := range paths {
		if !validateWorkspacePath(path) {
			return 0, ErrInvalidPath
		}
	}
	result := s.db.WithContext(ctx).Model(&model.GitOpsWorkspaceFile{}).Where("workspace_id = ? AND path IN ?", id, paths).Update("staged", staged)
	if result.Error != nil {
		return 0, result.Error
	}
	if result.RowsAffected != int64(len(paths)) {
		return 0, ErrNotFound
	}
	return int(result.RowsAffected), nil
}

func (s *WorkspaceService) Stage(ctx context.Context, id, ownerID uint, paths []string) error {
	_, err := s.setStaged(ctx, id, ownerID, paths, true)
	return err
}
func (s *WorkspaceService) Unstage(ctx context.Context, id, ownerID uint, paths []string) error {
	_, err := s.setStaged(ctx, id, ownerID, paths, false)
	return err
}

func (s *WorkspaceService) Discard(ctx context.Context, id, ownerID uint, paths []string, confirm bool) error {
	if !confirm {
		return ErrInvalidRequest
	}
	if len(paths) == 0 {
		return ErrInvalidRequest
	}
	if _, err := s.workspace(ctx, id, ownerID); err != nil {
		return err
	}
	for _, path := range paths {
		if !validateWorkspacePath(path) {
			return ErrInvalidPath
		}
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, path := range paths {
			var f model.GitOpsWorkspaceFile
			if err := tx.Where("workspace_id = ? AND path = ?", id, path).First(&f).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrNotFound
				}
				return err
			}
			f.Content, f.Staged, f.Revision = f.BaseContent, false, f.Revision+1
			if err := tx.Save(&f).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *WorkspaceService) Commit(ctx context.Context, id, ownerID uint, message, expectedHead string) (*model.GitOpsWorkspaceCommit, error) {
	if strings.TrimSpace(message) == "" || len(message) > 512 {
		return nil, ErrInvalidRequest
	}
	var out model.GitOpsWorkspaceCommit
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ws model.GitOpsWorkspace
		if err := tx.Where("id = ? AND owner_id = ?", id, ownerID).First(&ws).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if ws.HeadCommit != expectedHead {
			return ErrRevisionConflict
		}
		var files []model.GitOpsWorkspaceFile
		if err := tx.Where("workspace_id = ? AND staged = ?", id, true).Order("path ASC").Find(&files).Error; err != nil {
			return err
		}
		if len(files) == 0 {
			return ErrInvalidRequest
		}
		h := sha256.New()
		h.Write([]byte(ws.HeadCommit))
		h.Write([]byte(message))
		for _, f := range files {
			h.Write([]byte(f.Path))
			h.Write([]byte(f.Content))
		}
		sha := hex.EncodeToString(h.Sum(nil))[:40]
		out = model.GitOpsWorkspaceCommit{WorkspaceID: id, Commit: sha, Parent: ws.HeadCommit, AuthorID: ownerID, Message: message, Revision: ws.Revision + 1}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&out).Error; err != nil {
			return err
		}
		if err := tx.Model(&ws).Updates(map[string]any{"head_commit": sha, "revision": ws.Revision + 1, "state": "ready"}).Error; err != nil {
			return err
		}
		return tx.Model(&model.GitOpsWorkspaceFile{}).Where("workspace_id = ? AND staged = ?", id, true).Updates(map[string]any{"staged": false, "base_content": gorm.Expr("content")}).Error
	})
	return &out, err
}

func (s *WorkspaceService) Push(ctx context.Context, id, ownerID uint, expectedHead string) (*model.GitOpsWorkspace, error) {
	ws, err := s.workspace(ctx, id, ownerID)
	if err != nil {
		return nil, err
	}
	if ws.HeadCommit != expectedHead {
		return nil, ErrRevisionConflict
	}
	if ws.Branch == "main" || ws.Branch == "master" {
		return nil, ErrBranchProtected
	}
	return ws, nil
}

// SecretPreflight 只返回引用可用性，不读取或返回环境变量值。
type SecretPreflightResult struct {
	TargetIDs  []uint                  `json:"targetIds"`
	References []SecretReferenceStatus `json:"references"`
}
type SecretReferenceStatus struct {
	Name      string `json:"name"`
	Available bool   `json:"available"`
}

func (r SecretPreflightResult) String() string {
	var b strings.Builder
	for _, ref := range r.References {
		fmt.Fprintf(&b, "%s:%t;", ref.Name, ref.Available)
	}
	return b.String()
}
func (s *WorkspaceService) SecretPreflight(_ context.Context, refs []string, targets []uint) (SecretPreflightResult, error) {
	out := SecretPreflightResult{TargetIDs: append([]uint(nil), targets...)}
	for _, ref := range refs {
		if !tokenPattern.MatchString(ref) && !webhookPattern.MatchString(ref) {
			return out, ErrInvalidReference
		}
		_, ok := os.LookupEnv(ref)
		out.References = append(out.References, SecretReferenceStatus{Name: ref, Available: ok})
	}
	return out, nil
}

// Baselines 返回指定环境的类型基线。
func (s *WorkspaceService) Baselines(ctx context.Context, ownerID uint, environment string) ([]model.GitOpsBaseline, error) {
	q := s.db.WithContext(ctx).Where("owner_id = ?", ownerID)
	if environment != "" {
		q = q.Where("environment = ?", environment)
	}
	var out []model.GitOpsBaseline
	err := q.Order("environment ASC, type ASC").Find(&out).Error
	return out, err
}
func (s *WorkspaceService) SaveBaseline(ctx context.Context, b *model.GitOpsBaseline, ownerID uint) (*model.GitOpsBaseline, error) {
	if b == nil || b.SourceID == 0 || b.Environment == "" || b.Type == "" || len(b.Content) > 4<<20 {
		return nil, ErrInvalidRequest
	}
	if b.ID != 0 {
		var old model.GitOpsBaseline
		if err := s.db.WithContext(ctx).Where("id = ? AND owner_id = ?", b.ID, ownerID).First(&old).Error; err != nil {
			return nil, ErrNotFound
		}
		if old.Revision != b.Revision {
			return nil, ErrRevisionConflict
		}
		b.Revision++
	} else {
		b.OwnerID, b.Revision = ownerID, 1
	}
	b.OwnerID = ownerID
	if err := s.db.WithContext(ctx).Save(b).Error; err != nil {
		return nil, err
	}
	return b, nil
}

// EffectiveConfig 返回基线并叠加实例覆盖，valueMasked 保证密钥引用不出现在响应中。
type EffectiveConfigPreview struct {
	Environment string                `json:"environment"`
	InstanceID  uint                  `json:"instanceId,omitempty"`
	Path        string                `json:"path,omitempty"`
	Items       []EffectiveConfigItem `json:"items"`
}
type EffectiveConfigItem struct {
	Path              string `json:"path"`
	ValueMasked       string `json:"valueMasked"`
	Source            string `json:"source"`
	AffectedInstances []uint `json:"affectedInstances"`
}

func (s *WorkspaceService) EffectiveConfig(ctx context.Context, ownerID uint, environment string, instanceID uint, path string) (EffectiveConfigPreview, error) {
	if environment == "" {
		return EffectiveConfigPreview{}, ErrInvalidRequest
	}
	var bases []model.GitOpsBaseline
	if err := s.db.WithContext(ctx).Where("owner_id = ? AND environment = ?", ownerID, environment).Find(&bases).Error; err != nil {
		return EffectiveConfigPreview{}, err
	}
	out := EffectiveConfigPreview{Environment: environment, InstanceID: instanceID, Path: path}
	for _, b := range bases {
		if path != "" && b.Type != path {
			continue
		}
		item := EffectiveConfigItem{Path: b.Type, ValueMasked: maskSecret(b.Content), Source: "baseline"}
		if instanceID != 0 {
			var overrides []model.GitOpsInstanceOverride
			if err := s.db.WithContext(ctx).Where("baseline_id = ? AND instance_id = ?", b.ID, instanceID).Find(&overrides).Error; err != nil {
				return EffectiveConfigPreview{}, err
			}
			for _, override := range overrides {
				if path != "" && override.Path != path {
					continue
				}
				item.Path, item.ValueMasked, item.Source = override.Path, maskSecret(override.Content), "instance_override"
				item.AffectedInstances = []uint{instanceID}
			}
		}
		out.Items = append(out.Items, item)
	}
	sort.Slice(out.Items, func(i, j int) bool { return out.Items[i].Path < out.Items[j].Path })
	return out, nil
}
func maskSecret(content string) string {
	for _, ref := range strings.Fields(content) {
		if tokenPattern.MatchString(strings.Trim(ref, "${}")) || webhookPattern.MatchString(strings.Trim(ref, "${}")) {
			content = strings.ReplaceAll(content, ref, "***")
		}
	}
	return content
}
