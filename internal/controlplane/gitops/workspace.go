package gitops

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

const workspaceRoot = "gitops-workspaces"

var (
	// ErrRevisionConflict 要求操作者重新确认当前修订。
	ErrRevisionConflict = Code("REVISION_CONFLICT")
	// ErrBranchProtected 表示所选分支不可写入。
	ErrBranchProtected = Code("BRANCH_PROTECTED")
	// ErrMergeConflict 表示无法自动线性整合变更。
	ErrMergeConflict = Code("MERGE_CONFLICT")
	// ErrWorkspaceBusy 表示有在途操作或尚未保存的工作。
	ErrWorkspaceBusy = Code("WORKSPACE_BUSY")
	// ErrInvalidPath 表示不能作为受管文本的路径或内容。
	ErrInvalidPath = Code("INVALID_PATH")
	// ErrInvalidReference 表示引用越过了配置密钥用途边界。
	ErrInvalidReference = Code("INVALID_REFERENCE")
)

// WorkspaceService 仅在控制面持有隔离草稿，不在实例目录创建工作副本。
type WorkspaceService struct {
	db       *gorm.DB
	remote   *Service
	inflight sync.Map
}

// NewWorkspaceService 创建工作区服务；未装配配置源时远程操作明确失败。
func NewWorkspaceService(db *gorm.DB) *WorkspaceService { return &WorkspaceService{db: db} }

// WithRemote 在控制面启动时注入现有配置源，复用同一个出站通道与生命周期。
func (s *WorkspaceService) WithRemote(remote *Service) *WorkspaceService {
	s.remote = remote
	return s
}

// 持久化前核对来源修订。仅在短事务内锁定绑定行，不跨网络调用。
func checkWorkspaceSource(tx *gorm.DB, ws *model.GitOpsWorkspace) error {
	var src model.GitOpsSource
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "revision", "enabled").Where("id = ?", ws.SourceID).Take(&src).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrSourceChanged
		}
		return err
	}
	if !src.Enabled {
		return ErrSourceDisabled
	}
	if src.Revision == 0 || src.Revision != ws.SourceRevision {
		return ErrSourceChanged
	}
	return nil
}

// CreateWorkspace 必须先取得真实分支及完整可编辑快照，失败时不留下空壳工作区。
func (s *WorkspaceService) CreateWorkspace(ctx context.Context, ownerID, sourceID uint, branch string) (*model.GitOpsWorkspace, error) {
	if ownerID == 0 || sourceID == 0 || !validBranch(branch) {
		return nil, ErrInvalidRequest
	}
	if s.remote == nil {
		return nil, errUnavailable
	}
	src, err := s.remote.Source(ctx)
	if err != nil {
		return nil, err
	}
	if src == nil || src.ID != sourceID {
		return nil, ErrNotFound
	}
	head, err := s.remote.RemoteHead(ctx, *src, branch)
	if err != nil {
		return nil, err
	}
	files, err := s.remote.ReadRemoteFiles(ctx, *src, head.Commit, head.Tree, nil)
	if err != nil {
		return nil, err
	}
	ws := &model.GitOpsWorkspace{
		SourceID: sourceID, SourceRevision: src.Revision, OwnerID: ownerID, Branch: branch,
		HeadCommit: head.Commit, HeadTree: head.Tree, BaseCommit: head.Commit, BaseTree: head.Tree,
		RootPath: path.Join(workspaceRoot, strconv.FormatUint(uint64(ownerID), 10), uuid.NewString()),
		State:    "ready", Revision: 1,
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := checkWorkspaceSource(tx, ws); err != nil {
			return err
		}
		if err := tx.Create(ws).Error; err != nil {
			return err
		}
		return saveWorkspaceFiles(tx, ws, nil, snapshotFiles(files))
	})
	if err != nil {
		return nil, err
	}
	return ws, nil
}

func (s *WorkspaceService) boundWorkspace(ctx context.Context, id, ownerID uint) (*model.GitOpsWorkspace, *model.GitOpsSource, error) {
	if id == 0 || ownerID == 0 {
		return nil, nil, ErrNotFound
	}
	var ws model.GitOpsWorkspace
	err := s.db.WithContext(ctx).Where("id = ? AND owner_id = ?", id, ownerID).First(&ws).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	if s.remote == nil {
		return nil, nil, errUnavailable
	}
	src, err := s.remote.Source(ctx)
	if err != nil {
		return nil, nil, err
	}
	if src == nil || src.ID != ws.SourceID || ws.SourceRevision == 0 || src.Revision != ws.SourceRevision {
		return nil, nil, ErrSourceChanged
	}
	if !src.Enabled {
		return nil, nil, ErrSourceDisabled
	}
	if !objectID.MatchString(ws.HeadCommit) || !objectID.MatchString(ws.HeadTree) || !objectID.MatchString(ws.BaseCommit) || !objectID.MatchString(ws.BaseTree) {
		return nil, nil, ErrSourceChanged
	}
	return &ws, src, nil
}

func (s *WorkspaceService) workspace(ctx context.Context, id, ownerID uint) (*model.GitOpsWorkspace, error) {
	ws, _, err := s.boundWorkspace(ctx, id, ownerID)
	return ws, err
}

// GetWorkspace 对其他操作员隐藏工作区是否存在。
func (s *WorkspaceService) GetWorkspace(ctx context.Context, id, ownerID uint) (*model.GitOpsWorkspace, error) {
	return s.workspace(ctx, id, ownerID)
}

// ListWorkspaces 只列出当前来源修订下的个人工作区，保留旧修订数据但不再允许使用。
func (s *WorkspaceService) ListWorkspaces(ctx context.Context, ownerID uint, page, pageSize int, state string) ([]model.GitOpsWorkspace, int64, error) {
	if ownerID == 0 {
		return nil, 0, ErrNotFound
	}
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 50
	}
	if page > 1000000 {
		return nil, 0, ErrInvalidRequest
	}
	q := s.db.WithContext(ctx).Model(&model.GitOpsWorkspace{}).Where("owner_id = ? AND source_revision > 0", ownerID).
		Where("EXISTS (?)", s.db.Model(&model.GitOpsSource{}).Select("1").Where("id = gitops_workspaces.source_id AND revision = gitops_workspaces.source_revision AND enabled = ?", true))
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

// SecretPreflightResult 只返回引用可用性，不传递密钥值。
type SecretPreflightResult struct {
	TargetIDs  []uint                  `json:"targetIds"`
	References []SecretReferenceStatus `json:"references"`
}

// SecretReferenceStatus 表示单个配置变量的预检结果。
type SecretReferenceStatus struct {
	Name      string `json:"name"`
	Available bool   `json:"available"`
}

// String 只保留变量名与可用性，方便诊断预检失败。
func (r SecretPreflightResult) String() string {
	var b strings.Builder
	for _, ref := range r.References {
		fmt.Fprintf(&b, "%s:%t;", ref.Name, ref.Available)
	}
	return b.String()
}

var valueReferencePattern = regexp.MustCompile(`^JM_GITOPS_VALUE_[A-Z0-9_]{1,239}$`)

// SecretPreflight 仅允许配置专用变量，拒绝读取仓库与通知用途的引用。
func (s *WorkspaceService) SecretPreflight(_ context.Context, refs []string, targets []uint) (SecretPreflightResult, error) {
	if len(refs) > maxRemoteFiles || len(targets) > maxRemoteFiles {
		return SecretPreflightResult{}, ErrPayloadTooLarge
	}
	out := SecretPreflightResult{TargetIDs: append([]uint(nil), targets...)}
	for _, ref := range refs {
		if !valueReferencePattern.MatchString(ref) {
			return SecretPreflightResult{}, ErrInvalidReference
		}
		out.References = append(out.References, SecretReferenceStatus{Name: ref, Available: strings.TrimSpace(os.Getenv(ref)) != ""})
	}
	return out, nil
}

// EffectiveConfigPreview 仅覆盖本次明确选择的环境、类型和授权实例。
type EffectiveConfigPreview struct {
	Environment string                `json:"environment"`
	Type        string                `json:"type,omitempty"`
	InstanceID  uint                  `json:"instanceId,omitempty"`
	Path        string                `json:"path,omitempty"`
	Items       []EffectiveConfigItem `json:"items"`
}

// EffectiveConfigItem 将覆盖和基线修订分开，删除覆盖后重新继承基线。
type EffectiveConfigItem struct {
	BaselineID        uint   `json:"baselineId"`
	Type              string `json:"type"`
	Revision          uint64 `json:"revision"`
	OverrideRevision  uint64 `json:"overrideRevision"`
	Path              string `json:"path"`
	ValueMasked       string `json:"valueMasked"`
	Source            string `json:"source"`
	AffectedInstances []uint `json:"affectedInstances"`
}
