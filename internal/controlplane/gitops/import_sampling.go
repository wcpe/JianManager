package gitops

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func validateImportPath(name string) error {
	if name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00") {
		return ErrInvalidPath
	}
	lower := strings.ToLower(name)
	for part := range strings.SplitSeq(lower, "/") {
		if part == "world" || strings.HasPrefix(part, "world_") || part == "worlds" {
			return ErrSensitivePath
		}
	}
	if strings.HasPrefix(lower, ".env") || strings.Contains(lower, "secret") || strings.Contains(lower, "credential") || strings.Contains(lower, "password") || strings.Contains(lower, "token") || strings.Contains(lower, "private_key") || strings.Contains(lower, "id_rsa") {
		return ErrSensitivePath
	}
	for _, ext := range []string{".jar", ".exe", ".bin", ".dll", ".so", ".class", ".zip", ".gz", ".tar", ".7z"} {
		if strings.HasSuffix(lower, ext) {
			return ErrSensitivePath
		}
	}
	return nil
}

// Allowlist 展示实际由控制面和节点共同执行的允许清单。
func (s *ImportDriftService) Allowlist(_ context.Context, instanceID uint) CollectionAllowlist {
	return CollectionAllowlist{InstanceID: instanceID, Revision: gitopsconfig.Revision,
		Paths:  []string{gitopsconfig.Properties, gitopsconfig.Directory + "/"},
		Rules:  []string{"仅采集配置文本", "拒绝世界、凭据、二进制、绝对路径、父级路径和软链接"},
		Safety: sampleSafety()}
}

func sampleSafety() map[string]bool {
	return map[string]bool{"readOnly": true, "noWriteRPC": true, "contentOmitted": true}
}

// Collection 先一次登记完整目标，再在事务外同步读取。任何目标失败，整批都不能用于导入。
func (s *ImportDriftService) Collection(ctx context.Context, ownerID uint, instanceIDs []uint, revision uint64) (*CollectionResponse, error) {
	if ownerID == 0 || len(instanceIDs) == 0 || len(instanceIDs) > maxCollectionTargets {
		return nil, ErrInvalidRequest
	}
	if revision != gitopsconfig.Revision {
		return nil, ErrAllowlistViolation
	}
	ids := slices.Clone(instanceIDs)
	seen := make(map[uint]bool, len(ids))
	for _, id := range ids {
		if id == 0 || seen[id] {
			return nil, ErrInvalidRequest
		}
		seen[id] = true
	}
	if check, ok := ctx.Value(instanceAccessKey).(func(uint) bool); ok {
		if err := s.CheckImportTargets(ctx, ids, check); err != nil {
			return nil, err
		}
	}
	ctx, done, err := s.sampling.claim(ctx, ownerID, ids)
	if err != nil {
		return nil, err
	}
	defer done()
	row := model.GitOpsCollection{ID: uuid.NewString(), OwnerID: ownerID, AllowlistRevision: revision, InstanceIDs: joinIDs(ids), State: "running", StartedAt: time.Now().UTC()}
	if err := (repository{s.db.WithContext(ctx)}).beginCollection(&row, ids); err != nil {
		return nil, err
	}
	var snapshots []model.GitOpsCollectionSnapshot
	var failure error
	for _, id := range ids {
		result, err := s.sampleWorker(ctx, id, &workerpb.SampleGitOpsConfigRequest{})
		now := time.Now().UTC()
		if err == nil && len(result.Files) == 0 {
			err = sampleFailure{ErrSourceChanged, "missing"}
		}
		if err != nil {
			if failure == nil || ErrorCode(err) == ErrInternal {
				failure = err
			}
			snapshots = append(snapshots, model.GitOpsCollectionSnapshot{CollectionID: row.ID, InstanceID: id, Status: DriftStateUnknown, Source: "worker", SampledAt: now, ErrorCode: string(ErrorCode(err))})
			continue
		}
		for _, f := range result.Files {
			snapshots = append(snapshots, model.GitOpsCollectionSnapshot{CollectionID: row.ID, InstanceID: id, Path: f.Path, SHA256: f.Sha256, SizeBytes: f.SizeBytes, ModTime: f.ModTime, Status: DriftStateChecked, Source: "worker", SampledAt: now})
		}
	}
	if failure == nil && ctx.Err() != nil {
		failure = sampleRPCFailure(ctx.Err())
	}
	// 客户端断开也必须写出终态；独立、短时的收尾上下文不能用于再次访问节点。
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), sampleWriteTimeout)
	defer cancel()
	r := repository{s.db.WithContext(persist)}
	if err := r.finishCollection(&row, snapshots, failure); err != nil {
		// 快照写入本身失败时，单独补记失败，不能让批次永久占有执行权。
		fallback, stop := context.WithTimeout(context.WithoutCancel(ctx), sampleWriteTimeout)
		defer stop()
		closeErr := (repository{s.db.WithContext(fallback)}).closeCollection(&row, ErrInternal)
		return nil, errors.Join(err, closeErr)
	}
	out, err := s.collectionProjection(persist, &row)
	if err != nil {
		return nil, err
	}
	return out, failure
}

func joinIDs(ids []uint) string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = fmt.Sprint(id)
	}
	return strings.Join(out, ",")
}

func (r repository) beginCollection(row *model.GitOpsCollection, ids []uint) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		// 顺序锁定目标，最多一个允许批次；只包括实例校验、冲突检查和两次插入，不跨节点调用。
		var targets []model.Instance
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id IN ?", ids).Order("id").Find(&targets).Error; err != nil {
			return err
		}
		if len(targets) != len(ids) {
			return ErrNotFound
		}
		var active int64
		overlap := tx.Model(&model.GitOpsCollectionTarget{}).Select("collection_id").Where("instance_id IN ?", ids)
		if err := tx.Model(&model.GitOpsCollection{}).Where("state = ? AND (owner_id = ? OR id IN (?))", "running", row.OwnerID, overlap).Count(&active).Error; err != nil {
			return err
		}
		if active > 0 {
			return ErrCollectionInProgress
		}
		if err := tx.Create(row).Error; err != nil {
			return err
		}
		ledger := make([]model.GitOpsCollectionTarget, len(ids))
		for i, id := range ids {
			ledger[i] = model.GitOpsCollectionTarget{CollectionID: row.ID, InstanceID: id}
		}
		return tx.Create(&ledger).Error
	})
}

func (r repository) finishCollection(row *model.GitOpsCollection, snapshots []model.GitOpsCollectionSnapshot, failure error) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.CreateInBatches(&snapshots, 32).Error; err != nil {
			return err
		}
		return (repository{tx}).closeCollection(row, failure)
	})
}

func (r repository) closeCollection(row *model.GitOpsCollection, failure error) error {
	finished := time.Now().UTC()
	row.State, row.FinishedAt, row.ErrorCode = "finished", &finished, ""
	if failure != nil {
		row.State, row.ErrorCode = ImportStateFailed, string(ErrorCode(failure))
	}
	return importCAS(r.db.Model(&model.GitOpsCollection{}).Where("id = ? AND state = ?", row.ID, "running").Updates(map[string]any{
		"state": row.State, "finished_at": finished, "error_code": row.ErrorCode,
	}))
}

// GetCollection 仅供内部按操作员读取，面向用户的历史查询必须同时校验全部原始目标。
func (s *ImportDriftService) GetCollection(ctx context.Context, ownerID uint, id string) (*CollectionResponse, error) {
	var row model.GitOpsCollection
	if err := s.db.WithContext(ctx).Where("id = ? AND owner_id = ?", id, ownerID).First(&row).Error; err != nil {
		return nil, importDBError(err)
	}
	return s.collectionProjection(ctx, &row)
}

func (s *ImportDriftService) collectionProjection(ctx context.Context, row *model.GitOpsCollection) (*CollectionResponse, error) {
	var snaps []model.GitOpsCollectionSnapshot
	if err := s.db.WithContext(ctx).Where("collection_id = ?", row.ID).Order("instance_id ASC, path ASC").Find(&snaps).Error; err != nil {
		return nil, err
	}
	out := &CollectionResponse{ID: row.ID, OwnerID: row.OwnerID, AllowlistRevision: row.AllowlistRevision, State: row.State, ErrorCode: row.ErrorCode, StartedAt: row.StartedAt, FinishedAt: row.FinishedAt, Snapshots: make([]SnapshotResponse, 0, len(snaps)), Safety: sampleSafety()}
	for _, snap := range snaps {
		// 旧快照曾直接保存节点回包；历史中的非法值同样不能成为导入依据或通过摘要字段回显。
		if snap.Status == DriftStateChecked && (!sampleDigest.MatchString(snap.SHA256) || snap.SampledAt.IsZero() || !gitopsconfig.SamplePath(snap.Path)) {
			snap.Status, snap.ErrorCode = DriftStateUnknown, string(ErrSourceChanged)
		}
		if snap.Status != DriftStateChecked {
			snap.SHA256 = ""
		}
		out.Snapshots = append(out.Snapshots, SnapshotResponse{InstanceID: snap.InstanceID, Path: snap.Path, SHA256: snap.SHA256, SizeBytes: snap.SizeBytes, ModTime: snap.ModTime, Status: snap.Status, ErrorCode: snap.ErrorCode, Source: snap.Source, SampledAt: snap.SampledAt})
	}
	return out, nil
}
