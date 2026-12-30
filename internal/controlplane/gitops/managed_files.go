package gitops

import (
	"context"
	"errors"
	"fmt"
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
	var zero ManagedFileResponse
	if ownerID == 0 || instanceID == 0 || batchID == 0 || entryID == 0 || !objectID.MatchString(sourceCommit) {
		return zero, ErrInvalidRequest
	}
	batch, entries, err := s.authorizedImport(ctx, ownerID, batchID)
	if err != nil {
		return zero, err
	}
	var entry *model.GitOpsImportEntry
	for i := range entries {
		if entries[i].ID == entryID {
			entry = &entries[i]
			break
		}
	}
	if entry == nil || IsTopologyPath(entry.TargetPath) || IsTopologyPath(entry.RepoPath) || batch.State != ImportStateConfirmed || batch.WorkspaceID == 0 || !entry.Selected || entry.State != ImportStateConfirmed || entry.InstanceID != instanceID || !gitopsconfig.SamplePath(entry.TargetPath) || !ValidRemotePath(entry.RepoPath) || !sampleDigest.MatchString(entry.SourceHash) {
		return zero, ErrNotFound
	}

	var source model.GitOpsSource
	if err := s.db.WithContext(ctx).First(&source, batch.SourceID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return zero, ErrNotFound
		}
		return zero, err
	}
	if !source.Enabled || source.Revision == 0 || source.Revision != batch.BindingRevision || sourceCommit != source.Commit || !objectID.MatchString(source.Commit) || !objectID.MatchString(source.Tree) || s.gitReader == nil {
		return zero, ErrSourceChanged
	}
	var binding instanceImportBinding
	var declaration string
	if batch.SourceType == ImportSourceInstanceGit {
		if batch.SourceCommit != source.Commit || batch.SourceTree != source.Tree || entry.Environment != batch.Environment || entry.SourceKind != ImportSourceInstanceGit {
			return zero, ErrSourceChanged
		}
		binding, err = instanceBinding(s.db.WithContext(ctx), instanceID, false)
		if err != nil || !binding.matchesEnvironment(batch.Environment) ||
			entry.RepoPath != binding.root(batch.Environment)+"files/"+entry.TargetPath ||
			(binding.Role == model.InstanceRoleProxy) != (entry.TargetPath == gitopsconfig.Velocity) {
			return zero, ErrSourceChanged
		}
		declaration = binding.root(batch.Environment) + "instance.yaml"
	} else if entry.TargetPath == gitopsconfig.Velocity {
		return zero, ErrNotFound
	}
	files, err := s.gitReader.ReadImportFiles(ctx, source, func(name string) bool { return name == entry.RepoPath || declaration != "" && name == declaration })
	if err != nil {
		if errors.Is(err, ErrInvalidReference) {
			return zero, ErrSensitivePath
		}
		return zero, err
	}
	if declaration != "" {
		if err = binding.validate(batch.Environment, files[declaration]); err != nil {
			return zero, err
		}
	}
	text, ok := files[entry.RepoPath]
	if !ok || importDigest(text) != entry.SourceHash {
		return zero, ErrSourceChanged
	}

	semantic := gitopsconfig.SemanticDigest(entry.TargetPath, text)
	row := model.GitOpsManagedFile{
		InstanceID: instanceID, Path: entry.TargetPath, Environment: entry.Environment, RepoPath: entry.RepoPath,
		BatchID: batch.ID, EntryID: entry.ID, SourceID: source.ID, BindingRevision: source.Revision,
		SourceCommit: source.Commit, SourceTree: source.Tree, ExpectedHash: entry.SourceHash, CreatedBy: ownerID,
	}
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if declaration != "" {
			var latest model.GitOpsSource
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&latest, source.ID).Error; err != nil {
				return err
			}
			if latest.GitOpsBinding != source.GitOpsBinding || latest.Commit != source.Commit || latest.Tree != source.Tree {
				return ErrSourceChanged
			}
			cur, checkErr := instanceBinding(tx, instanceID, true)
			if checkErr != nil || cur != binding {
				return ErrSourceChanged
			}
		}
		var current model.GitOpsManagedFile
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("instance_id = ? AND path = ?", instanceID, entry.TargetPath).First(&current).Error
		switch {
		case err == nil:
			if current.SourceID != row.SourceID || current.BindingRevision != row.BindingRevision || current.RepoPath != row.RepoPath || current.Environment != row.Environment || current.ExpectedHash != row.ExpectedHash {
				return ErrSourceChanged
			}
			if current.BatchID == row.BatchID && current.EntryID == row.EntryID && current.SourceCommit == row.SourceCommit && current.SourceTree == row.SourceTree {
				row = current
				return nil
			}
			// 只接续同一实例、同一仓库绑定和同一正文。拓扑单独前进无需先撤管。
			// 新批次仍须完成预览和确认，提交切换后重新采样。
			if declaration == "" || current.SourceCommit == row.SourceCommit {
				return ErrSourceChanged
			}
			var previous model.GitOpsImportBatch
			if err := tx.Where("id = ? AND instance_id = ? AND source_type = ? AND state = ?", current.BatchID, instanceID, ImportSourceInstanceGit, ImportStateConfirmed).First(&previous).Error; err != nil || previous.SourceCommit != current.SourceCommit || previous.SourceTree != current.SourceTree {
				return ErrSourceChanged
			}
			if err := importCAS(tx.Model(&current).Where("source_commit = ? AND entry_id = ?", current.SourceCommit, current.EntryID).
				Updates(map[string]any{"batch_id": row.BatchID, "entry_id": row.EntryID, "source_commit": row.SourceCommit, "source_tree": row.SourceTree})); err != nil {
				return err
			}
			row.ID, row.CreatedAt, row.CreatedBy = current.ID, current.CreatedAt, current.CreatedBy
		case !errors.Is(err, gorm.ErrRecordNotFound):
			return err
		default:
			if err := tx.Create(&row).Error; err != nil {
				var duplicate model.GitOpsManagedFile
				if tx.Where("instance_id = ? AND path = ?", instanceID, entry.TargetPath).First(&duplicate).Error == nil {
					return ErrSourceChanged
				}
				return err
			}
		}
		nowValues := map[string]any{
			"expected_semantic_hash": semantic, "actual_semantic_hash": "", "expected_hash": entry.SourceHash, "actual_hash": "", "state": DriftStateUnknown, "reason": "not_sampled",
			"source_type": managedGitSourceType, "source_revision": source.Commit, "collection_id": "",
			"sample_generation": "", "sampled_at": nil, "updated_at": time.Now().UTC(),
		}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "owner_id"}, {Name: "instance_id"}, {Name: "path"}, {Name: "environment"}},
			DoUpdates: clause.Assignments(nowValues),
		}).Create(&model.GitOpsDrift{OwnerID: 0, ExpectedSemanticHash: semantic, InstanceID: instanceID, Path: entry.TargetPath, Environment: entry.Environment, ExpectedHash: entry.SourceHash,
			State: DriftStateUnknown, Reason: "not_sampled", SourceType: managedGitSourceType, SourceRevision: source.Commit}).Error
	}); err != nil {
		return zero, err
	}
	return managedFileResponse(row), nil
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
