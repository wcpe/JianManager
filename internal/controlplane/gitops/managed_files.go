package gitops

import (
	"context"
	"errors"
	"fmt"
	"github.com/wcpe/JianManager/internal/platform/pluginconfig"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
)

const managedGitSourceType = "managed_git"

// ManagedFileResponse 是实例受管文件的公开视图，不返回正文。
type ManagedFileResponse struct {
	ID              uint      `json:"id"`
	InstanceID      uint      `json:"instanceId"`
	Path            string    `json:"path"`
	Environment     string    `json:"environment"`
	RepoPath        string    `json:"repoPath"`
	BatchID         uint      `json:"batchId"`
	EntryID         uint      `json:"entryId"`
	SourceID        uint      `json:"sourceId"`
	BindingRevision uint64    `json:"bindingRevision"`
	SourceCommit    string    `json:"sourceCommit"`
	SourceTree      string    `json:"sourceTree"`
	ExpectedHash    string    `json:"expectedHash"`
	CreatedBy       uint      `json:"createdBy"`
	CreatedAt       time.Time `json:"createdAt"`
}

func managedFileResponse(row model.GitOpsManagedFile) ManagedFileResponse {
	return ManagedFileResponse{
		ID: row.ID, InstanceID: row.InstanceID, Path: row.Path, Environment: row.Environment,
		RepoPath: row.RepoPath, BatchID: row.BatchID, EntryID: row.EntryID, SourceID: row.SourceID,
		BindingRevision: row.BindingRevision, SourceCommit: row.SourceCommit, SourceTree: row.SourceTree,
		ExpectedHash: row.ExpectedHash, CreatedBy: row.CreatedBy, CreatedAt: row.CreatedAt,
	}
}

// ListManagedFiles 返回实例级受管文件。受管关系不按创建者过滤，授权由路由层按实例范围完成。
func (s *ImportDriftService) ListManagedFiles(ctx context.Context, instanceID uint) ([]ManagedFileResponse, error) {
	if instanceID == 0 {
		return nil, ErrInvalidRequest
	}
	var rows []model.GitOpsManagedFile
	if err := s.db.WithContext(ctx).Where("instance_id = ?", instanceID).Order("path ASC").Find(&rows).Error; err != nil {
		if managedTableMissing(err) {
			return []ManagedFileResponse{}, nil
		}
		return nil, err
	}
	out := make([]ManagedFileResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, managedFileResponse(row))
	}
	return out, nil
}

// AdoptManagedFile 只接管已确认批次中的实例条目，并以当前 Git 绑定提交重读最终仓库文件。
// 草稿、采样快照、旧层正文和手工正文都不能自行证明唯一来源。
func (s *ImportDriftService) AdoptManagedFile(ctx context.Context, ownerID, instanceID, batchID, entryID uint, sourceCommit string) (ManagedFileResponse, error) {
	rows, err := s.adoptFiles(ctx, ownerID, instanceID, batchID, []uint{entryID}, sourceCommit, false, nil)
	if err != nil {
		return ManagedFileResponse{}, err
	}
	return rows[0], nil
}

// AdoptPluginFiles 在一次源读取和事务中接管同一批次选中的插件配置。
func (s *ImportDriftService) AdoptPluginFiles(ctx context.Context, ownerID, instanceID, batchID uint, entryIDs []uint, sourceCommit string) ([]ManagedFileResponse, error) {
	return s.adoptFiles(ctx, ownerID, instanceID, batchID, entryIDs, sourceCommit, true, nil)
}

func (s *ImportDriftService) adoptFiles(ctx context.Context, ownerID, instanceID, batchID uint, entryIDs []uint, sourceCommit string, pluginsOnly bool, previous *ManagedFileBaseline) ([]ManagedFileResponse, error) {
	if ownerID == 0 || instanceID == 0 || batchID == 0 || len(entryIDs) == 0 || len(entryIDs) > gitopsconfig.MaxFiles || !objectID.MatchString(sourceCommit) {
		return nil, ErrInvalidRequest
	}
	batch, entries, err := s.authorizedImport(ctx, ownerID, batchID)
	if err != nil {
		return nil, err
	}
	plugins := batch.SourceType == ImportSourcePluginGit
	bound := batch.SourceType == ImportSourceInstanceGit || plugins
	if previous != nil && (batch.SourceType != ImportSourceInstanceGit || batch.Environment != "test" && batch.Environment != "dev" || len(entryIDs) != 1 || !previous.valid()) {
		return nil, ErrInvalidRequest
	}
	if pluginsOnly && !plugins || batch.State != ImportStateConfirmed || batch.WorkspaceID == 0 {
		return nil, ErrNotFound
	}
	ids := map[uint]bool{}
	for _, id := range entryIDs {
		if id == 0 || ids[id] {
			return nil, ErrInvalidRequest
		}
		ids[id] = true
	}
	selected := make([]model.GitOpsImportEntry, 0, len(ids))
	paths := map[string]bool{}
	for _, e := range entries {
		if !ids[e.ID] {
			continue
		}
		allowed := gitopsconfig.SamplePath(e.TargetPath)
		if plugins {
			allowed = pluginconfig.ValidPath(e.TargetPath) && sampleDigest.MatchString(e.InstanceHash) && e.TargetKind == "plugin_config"
		}
		if !allowed || !e.Selected || e.State != ImportStateConfirmed || e.InstanceID != instanceID || !ValidRemotePath(e.RepoPath) || IsTopologyPath(e.TargetPath) || IsTopologyPath(e.RepoPath) || !sampleDigest.MatchString(e.SourceHash) || paths[e.RepoPath] {
			return nil, ErrNotFound
		}
		if bound && (e.Environment != batch.Environment || e.SourceKind != batch.SourceType) {
			return nil, ErrSourceChanged
		}
		if !bound && e.TargetPath == gitopsconfig.Velocity {
			return nil, ErrNotFound
		}
		paths[e.RepoPath] = true
		selected = append(selected, e)
	}
	if len(selected) != len(ids) {
		return nil, ErrNotFound
	}
	var source model.GitOpsSource
	db := s.db.WithContext(ctx)
	if err = db.First(&source, batch.SourceID).Error; err != nil {
		return nil, importDBError(err)
	}
	if !source.Enabled || source.Revision == 0 || source.Revision != batch.BindingRevision || sourceCommit != source.Commit || !objectID.MatchString(source.Tree) || s.gitReader == nil {
		return nil, ErrSourceChanged
	}
	var binding instanceImportBinding
	if bound {
		if batch.SourceCommit != source.Commit || batch.SourceTree != source.Tree {
			return nil, ErrSourceChanged
		}
		binding, err = instanceBinding(db, instanceID, false)
		if err != nil || !binding.matchesEnvironment(batch.Environment) {
			return nil, ErrSourceChanged
		}
		for _, e := range selected {
			if !binding.acceptsConfig(batch.Environment, e.RepoPath, e.TargetPath) {
				return nil, ErrSourceChanged
			}
		}
		paths[binding.root(batch.Environment)+"instance.yaml"] = true
	}
	files, err := s.gitReader.ReadImportFiles(ctx, source, func(name string) bool { return paths[name] })
	if errors.Is(err, ErrInvalidReference) {
		return nil, ErrSensitivePath
	}
	if err != nil {
		return nil, err
	}
	if bound {
		if err = binding.validate(batch.Environment, files[binding.root(batch.Environment)+"instance.yaml"]); err != nil {
			return nil, err
		}
	}
	rows := make([]model.GitOpsManagedFile, 0, len(selected))
	semantics := map[string]string{}
	for _, e := range selected {
		text, ok := files[e.RepoPath]
		if plugins {
			text, err = renderPlugin(batch.Environment, binding, e.TargetPath, files)
			if err != nil {
				return nil, ErrSourceChanged
			}
		}
		if !ok || importDigest(text) != e.SourceHash {
			return nil, ErrSourceChanged
		}
		row := model.GitOpsManagedFile{InstanceID: instanceID, Path: e.TargetPath, Environment: e.Environment, RepoPath: e.RepoPath, BatchID: batch.ID, EntryID: e.ID, SourceID: source.ID, BindingRevision: source.Revision, SourceCommit: source.Commit, SourceTree: source.Tree, ExpectedHash: e.SourceHash, CreatedBy: ownerID}
		if plugins {
			row.PluginPlan = text
			row.PluginBaseline = e.InstanceHash
		} else {
			semantics[row.Path] = gitopsconfig.SemanticDigest(row.Path, text)
		}
		rows = append(rows, row)
	}
	if _, _, err = s.authorizedImport(ctx, ownerID, batchID); err != nil {
		return nil, err
	}
	var proof *baselineProof
	if previous != nil {
		if source.State != "ready" || previous.Hash == rows[0].ExpectedHash || previous.Commit == source.Commit {
			return nil, ErrSourceChanged
		}
		claim, done, err := s.sampling.claim(ctx, ownerID, []uint{instanceID})
		if err != nil {
			return nil, err
		}
		defer done()
		proof, err = s.readBaseline(claim, rows[0], *previous)
		if err != nil {
			return nil, err
		}
		if _, _, err = s.authorizedImport(claim, ownerID, batchID); err != nil {
			return nil, err
		}
		db = s.db.WithContext(claim)
	}
	out := make([]ManagedFileResponse, 0, len(rows))
	err = db.Transaction(func(tx *gorm.DB) error {
		if bound {
			var latest model.GitOpsSource
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&latest, source.ID).Error; err != nil {
				return err
			}
			if proof != nil && latest.State != "ready" || latest.GitOpsBinding != source.GitOpsBinding || latest.Commit != source.Commit || latest.Tree != source.Tree {
				return ErrSourceChanged
			}
			cur, err := instanceBinding(tx, instanceID, true)
			if err != nil || cur != binding {
				return ErrSourceChanged
			}
		}
		for i := range rows {
			row := &rows[i]
			if proof != nil {
				if err := s.verifyBaseline(tx, proof, batch, *row); err != nil {
					return err
				}
			}
			if err := persistManaged(tx, row, batch.SourceType, semantics[row.Path], proof); err != nil {
				return err
			}
			out = append(out, managedFileResponse(*row))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func persistManaged(tx *gorm.DB, row *model.GitOpsManagedFile, sourceType, semantic string, proof *baselineProof) error {
	instanceID := row.InstanceID
	pluginEntry := sourceType == ImportSourcePluginGit
	bound := pluginEntry || sourceType == ImportSourceInstanceGit
	var current model.GitOpsManagedFile
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("instance_id = ? AND path = ?", instanceID, row.Path).First(&current).Error
	if proof != nil && (err != nil || !proof.previous.matches(current) || current.BatchID >= row.BatchID) {
		return ErrSourceChanged
	}
	switch {
	case err == nil:
		if current.SourceID != row.SourceID || current.BindingRevision != row.BindingRevision || current.RepoPath != row.RepoPath || current.Environment != row.Environment || (!pluginEntry && proof == nil && current.ExpectedHash != row.ExpectedHash) {
			return ErrSourceChanged
		}
		if current.BatchID == row.BatchID && current.EntryID == row.EntryID && current.SourceCommit == row.SourceCommit && current.SourceTree == row.SourceTree {
			*row = current
			return nil
		}
		// 基础配置变更必须携带旧绑定与本次实测凭据。插件配置按字段复核。
		// 新批次仍须完成预览和确认，提交切换后重新采样。
		if !bound || !pluginEntry && current.SourceCommit == row.SourceCommit || pluginEntry && current.BatchID >= row.BatchID {
			return ErrSourceChanged
		}
		var previous model.GitOpsImportBatch
		if err := tx.Where("id = ? AND instance_id = ? AND source_type = ? AND state = ?", current.BatchID, instanceID, sourceType, ImportStateConfirmed).First(&previous).Error; err != nil || previous.SourceCommit != current.SourceCommit || previous.SourceTree != current.SourceTree {
			return ErrSourceChanged
		}
		if err := importCAS(tx.Model(&current).Where("source_commit = ? AND entry_id = ? AND expected_hash = ?", current.SourceCommit, current.EntryID, current.ExpectedHash).
			Updates(map[string]any{"batch_id": row.BatchID, "entry_id": row.EntryID, "source_commit": row.SourceCommit, "source_tree": row.SourceTree, "expected_hash": row.ExpectedHash, "plugin_plan": row.PluginPlan, "plugin_baseline": row.PluginBaseline})); err != nil {
			return err
		}
		row.ID, row.CreatedAt, row.CreatedBy = current.ID, current.CreatedAt, current.CreatedBy
	case !errors.Is(err, gorm.ErrRecordNotFound):
		return err
	default:
		if err := tx.Create(row).Error; err != nil {
			var duplicate model.GitOpsManagedFile
			if tx.Where("instance_id = ? AND path = ?", instanceID, row.Path).First(&duplicate).Error == nil {
				return ErrSourceChanged
			}
			return err
		}
	}
	nowValues := map[string]any{
		"expected_semantic_hash": semantic, "actual_semantic_hash": "", "expected_hash": row.ExpectedHash, "actual_hash": "", "state": DriftStateUnknown, "reason": "not_sampled",
		"source_type": managedGitSourceType, "source_revision": row.SourceCommit, "collection_id": "",
		"sample_generation": "", "sampled_at": nil, "updated_at": time.Now().UTC(),
	}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "owner_id"}, {Name: "instance_id"}, {Name: "path"}, {Name: "environment"}},
		DoUpdates: clause.Assignments(nowValues),
	}).Create(&model.GitOpsDrift{OwnerID: 0, ExpectedSemanticHash: semantic, InstanceID: instanceID, Path: row.Path, Environment: row.Environment, ExpectedHash: row.ExpectedHash,
		State: DriftStateUnknown, Reason: "not_sampled", SourceType: managedGitSourceType, SourceRevision: row.SourceCommit}).Error
}

// ReleaseManagedFile 取消实例路径的 Git 接管，仅清理受管策略和共享漂移投影。
func (s *ImportDriftService) ReleaseManagedFile(ctx context.Context, instanceID, id uint) (ManagedFileResponse, error) {
	var out ManagedFileResponse
	if instanceID == 0 || id == 0 {
		return out, ErrInvalidRequest
	}
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.GitOpsManagedFile
		if err := tx.Where("id = ? AND instance_id = ?", id, instanceID).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		out = managedFileResponse(row)
		if err := tx.Delete(&row).Error; err != nil {
			return err
		}
		return tx.Where("owner_id = ? AND instance_id = ? AND path = ? AND environment = ? AND source_type = ?", 0, instanceID, row.Path, row.Environment, managedGitSourceType).
			Delete(&model.GitOpsDrift{}).Error
	}); err != nil {
		return ManagedFileResponse{}, err
	}
	return out, nil
}

// ManagedFilePathError 返回受管文件写入错误的稳定文本，供旧入口映射为业务错误。
func ManagedFilePathError(path string) error {
	return fmt.Errorf("Git 受管文件禁止通过旧入口写入: %s", strings.TrimSpace(path))
}

func managedFileTableAvailable(db *gorm.DB) bool {
	return db != nil && db.Migrator().HasTable(&model.GitOpsManagedFile{})
}

func managedTableMissing(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "no such table") || strings.Contains(message, "doesn't exist") || strings.Contains(message, "1146")
}
