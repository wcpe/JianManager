package gitops

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
)

func (r repository) importPreview(ownerID, id uint) (*model.GitOpsImportBatch, []model.GitOpsImportEntry, error) {
	var batch model.GitOpsImportBatch
	if err := r.db.Where("id = ? AND owner_id = ?", id, ownerID).First(&batch).Error; err != nil {
		return nil, nil, importDBError(err)
	}
	var entries []model.GitOpsImportEntry
	if err := r.db.Where("batch_id = ?", id).Order("target_path ASC").Find(&entries).Error; err != nil {
		return nil, nil, err
	}
	return &batch, entries, nil
}

// 写事务按绑定、旧层、采集批次、导入批次顺序取锁。只复核本地记录，网络读取均在事务外完成。
func (r repository) verifyImportInputs(p *importPlan) error {
	lock := clause.Locking{Strength: "UPDATE"}
	var src model.GitOpsSource
	if err := r.db.Clauses(lock).First(&src, p.source.ID).Error; err != nil {
		return importDBError(err)
	}
	if src.GitOpsBinding != p.source.GitOpsBinding || src.Commit != p.source.Commit || src.Tree != p.source.Tree {
		return ErrSourceChanged
	}
	if p.instance != nil {
		current, err := instanceBinding(r.db, p.batch.InstanceID, true)
		if err != nil || current != *p.instance {
			return ErrSourceChanged
		}
	}
	if len(p.legacy) > 0 {
		ids := make([]uint, 0, len(p.legacy))
		for _, input := range p.legacy {
			ids = append(ids, input.id)
		}
		current, err := r.importLayers(ids)
		if err != nil {
			return err
		}
		if !slices.Equal(current, p.legacy) {
			return ErrSourceChanged
		}
	}
	if p.batch.CollectionID == "" {
		return nil
	}
	var collection model.GitOpsCollection
	if err := r.db.Clauses(lock).Where("id = ? AND owner_id = ?", p.batch.CollectionID, p.batch.OwnerID).First(&collection).Error; err != nil {
		return importDBError(err)
	}
	if collection.State != "finished" || collection.ErrorCode != "" || collection.AllowlistRevision != p.allowlistRevision {
		return ErrSourceChanged
	}
	var snapshots []model.GitOpsCollectionSnapshot
	if err := r.db.Clauses(lock).Where("collection_id = ? AND instance_id = ?", collection.ID, p.batch.InstanceID).
		Order("path ASC").Find(&snapshots).Error; err != nil {
		return err
	}
	if len(snapshots) != len(p.snapshots) {
		return ErrSourceChanged
	}
	for i, snap := range snapshots {
		old := p.snapshots[i]
		if snap.Path != old.Path || snap.SHA256 != old.SHA256 || snap.SizeBytes != old.SizeBytes || snap.Status != old.Status ||
			snap.Source != old.Source || snap.ErrorCode != old.ErrorCode || snap.ModTime != old.ModTime || !snap.SampledAt.Equal(old.SampledAt) {
			return ErrSourceChanged
		}
	}
	return nil
}

func (r repository) saveImportPreview(p *importPlan) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		repo := repository{tx}
		if err := repo.verifyImportInputs(p); err != nil {
			return err
		}
		result := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "idempotency_key"}}, DoNothing: true}).Create(&p.batch)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 || p.batch.ID == 0 {
			var previous model.GitOpsImportBatch
			if err := tx.Where("owner_id = ? AND idempotency_key = ?", p.batch.OwnerID, p.batch.IdempotencyKey).First(&previous).Error; err != nil {
				return importDBError(err)
			}
			_, entries, err := repo.importPreview(previous.OwnerID, previous.ID)
			if err != nil {
				return err
			}
			if !p.matches(entries) {
				return ErrSourceChanged
			}
			p.batch = previous
			return nil
		}
		entries := make([]model.GitOpsImportEntry, 0, len(p.paths))
		for _, name := range p.paths {
			e := p.files[name].entry
			e.BatchID = p.batch.ID
			entries = append(entries, e)
		}
		if err := tx.CreateInBatches(&entries, 32).Error; err != nil {
			return err
		}
		for _, entry := range entries {
			if entry.State != ConflictStateOpen {
				continue
			}
			conflict := model.GitOpsImportConflict{BatchID: p.batch.ID, EntryID: entry.ID, OwnerID: p.batch.OwnerID,
				Path: entry.TargetPath, GitHash: entry.GitHash, TargetHash: entry.TargetHash, LegacyHash: entry.LegacyHash, InstanceHash: entry.InstanceHash,
				State: ConflictStateOpen, Revision: 1}
			if err := tx.Create(&conflict).Error; err != nil {
				return err
			}
			if err := importCAS(tx.Model(&model.GitOpsImportEntry{}).Where("id = ? AND batch_id = ?", entry.ID, entry.BatchID).
				Update("conflict_id", conflict.ID)); err != nil {
				return err
			}
		}
		return nil
	})
}

func importCAS(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrSourceChanged
	}
	return nil
}

func mutableImport(tx *gorm.DB, ownerID, batchID uint) *gorm.DB {
	return tx.Model(&model.GitOpsImportBatch{}).Where("id = ? AND owner_id = ? AND workspace_id = 0 AND state IN ?",
		batchID, ownerID, []string{ImportStatePreview, ImportStateDraft})
}

func (r repository) resolveImportConflict(row *model.GitOpsImportConflict, decision, content string) error {
	now := time.Now().UTC()
	err := r.db.Transaction(func(tx *gorm.DB) error {
		// 先与确认争用批次，再对冲突行作版本比较；任一行不匹配则连同批次修订一起回滚。
		if err := importCAS(mutableImport(tx, row.OwnerID, row.BatchID).Updates(map[string]any{
			"state": ImportStateDraft, "revision": gorm.Expr("revision + 1"),
		})); err != nil {
			return err
		}
		if err := importCAS(tx.Model(&model.GitOpsImportConflict{}).
			Where("id = ? AND batch_id = ? AND owner_id = ? AND revision = ? AND state = ?", row.ID, row.BatchID, row.OwnerID, row.Revision, ConflictStateOpen).
			Updates(map[string]any{"decision": decision, "manual_content": content, "resolved_by": row.OwnerID,
				"resolved_at": now, "revision": row.Revision + 1, "state": ConflictStateResolved})); err != nil {
			return err
		}
		return importCAS(tx.Model(&model.GitOpsImportEntry{}).
			Where("id = ? AND batch_id = ? AND conflict_id = ? AND state = ?", row.EntryID, row.BatchID, row.ID, ConflictStateOpen).
			Update("state", ConflictStateResolved))
	})
	if err == nil {
		row.State, row.Decision, row.ResolvedBy, row.ResolvedAt, row.Revision = ConflictStateResolved, decision, row.OwnerID, &now, row.Revision+1
	}
	return err
}

// confirmImport 不跨事务调用工作区公开创建接口，后者可能检出整棵远端树。
// 本地工作区、文件、来源映射、期望摘要和确认回执共享同一次提交。
func (s *ImportDriftService) confirmImport(ctx context.Context, batch model.GitOpsImportBatch, p *importPlan, selected map[uint]bool) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		r := repository{tx}
		if err := r.verifyImportInputs(p); err != nil {
			return err
		}
		claim := mutableImport(tx, batch.OwnerID, batch.ID).Where("revision = ? AND idempotency_key = ? AND error_code = ''", batch.Revision, p.batch.IdempotencyKey).
			Updates(map[string]any{"state": ImportStateConfirmed, "revision": batch.Revision + 1})
		if claim.Error != nil {
			return claim.Error
		}
		current, entries, err := r.importPreview(batch.OwnerID, batch.ID)
		if err != nil {
			return err
		}
		if claim.RowsAffected != 1 {
			if current.State == ImportStateConfirmed && sameConfirmation(current, entries, batch.Revision, selected) {
				return nil
			}
			return ErrSourceChanged
		}
		if !p.matches(entries) {
			return ErrSourceChanged
		}
		var rows []model.GitOpsImportConflict
		if err := tx.Where("batch_id = ? AND owner_id = ?", batch.ID, batch.OwnerID).Find(&rows).Error; err != nil {
			return err
		}
		conflicts := make(map[uint]model.GitOpsImportConflict, len(rows))
		for _, row := range rows {
			if row.State != ConflictStateResolved {
				return ErrConflictUnresolved
			}
			conflicts[row.EntryID] = row
		}
		ws := model.GitOpsWorkspace{OwnerID: batch.OwnerID, SourceID: p.source.ID, Branch: fmt.Sprintf("import/%d", batch.ID),
			SourceRevision: p.source.Revision, BranchPending: true, HeadCommit: p.source.Commit, HeadTree: p.source.Tree,
			BaseCommit: p.source.Commit, BaseTree: p.source.Tree, State: "dirty", Revision: 1 + uint64(len(selected)),
			RootPath: filepath.Join(workspaceRoot, fmt.Sprint(batch.OwnerID), uuid.NewString())}
		// 插件来源只有确认回执。禁止把派生的节点规则当作声明提交回 Git。
		if batch.SourceType == ImportSourcePluginGit {
			ws.State = "clean"
		}
		if err := tx.Create(&ws).Error; err != nil {
			return err
		}
		written, total := 0, 0
		for _, e := range entries {
			kind, revision, text, err := p.selectedSource(e, conflicts[e.ID])
			if err != nil {
				return err
			}
			if !selected[e.ID] {
				continue
			}
			total += len(text)
			if total > importMaxBytes {
				return ErrPayloadTooLarge
			}
			base, exists := p.files[e.TargetPath].texts[importSourceTarget]
			file := model.GitOpsWorkspaceFile{WorkspaceID: ws.ID, Path: e.RepoPath, Content: text, Revision: 1,
				BaseContent: base, BaseExists: exists}
			if batch.SourceType != ImportSourcePluginGit {
				if err := tx.Create(&file).Error; err != nil {
					return err
				}
			}
			mapping := model.GitOpsSourceMapping{BatchID: batch.ID, EntryID: e.ID, WorkspaceID: ws.ID, OwnerID: batch.OwnerID,
				InstanceID: e.InstanceID, RepoPath: e.RepoPath, TargetPath: e.TargetPath, TargetKind: e.TargetKind, Environment: e.Environment,
				SourceType: kind, SourceRevision: revision, SourceHash: importDigest(text)}
			if err := tx.Create(&mapping).Error; err != nil {
				return err
			}
			if err := importCAS(tx.Model(&model.GitOpsImportEntry{}).Where("batch_id = ? AND id = ?", batch.ID, e.ID).
				Updates(map[string]any{"state": ImportStateConfirmed, "selected": true, "source_kind": kind, "source_hash": mapping.SourceHash, "size_bytes": len(text)})); err != nil {
				return err
			}
			if e.InstanceID != 0 && batch.SourceType != ImportSourcePluginGit {
				if err := r.setImportExpectation(mapping, text); err != nil {
					return err
				}
			}
			written++
		}
		if written == 0 || written != len(selected) {
			return ErrSourceChanged
		}
		return importCAS(tx.Model(&model.GitOpsImportBatch{}).
			Where("id = ? AND owner_id = ? AND state = ? AND workspace_id = 0 AND revision = ?", batch.ID, batch.OwnerID, ImportStateConfirmed, batch.Revision+1).
			Update("workspace_id", ws.ID))
	})
}

func (r repository) setImportExpectation(m model.GitOpsSourceMapping, text string) error {
	// 切换期望不宣称已经采样；保留最近的实际读数，留给下一次采样重新判定。
	row := model.GitOpsDrift{ExpectedSemanticHash: gitopsconfig.SemanticDigest(m.TargetPath, text), OwnerID: m.OwnerID, InstanceID: m.InstanceID, Path: m.TargetPath, Environment: m.Environment,
		ExpectedHash: m.SourceHash, State: DriftStateUnknown, Reason: "not_sampled", SourceType: m.SourceType, SourceRevision: m.SourceRevision}
	return r.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "owner_id"}, {Name: "instance_id"}, {Name: "path"}, {Name: "environment"}},
		DoUpdates: clause.AssignmentColumns([]string{"expected_semantic_hash", "actual_semantic_hash", "expected_hash", "state", "reason", "source_type", "source_revision", "updated_at"}),
	}).Create(&row).Error
}
