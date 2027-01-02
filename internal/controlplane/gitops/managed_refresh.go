package gitops

import (
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// ManagedFileBaseline 是操作员确认时看到的旧绑定，不能用服务端新查到的值替代。
type ManagedFileBaseline struct {
	ID, EntryID  uint
	Commit, Hash string
}

func (b ManagedFileBaseline) valid() bool {
	return b.ID > 0 && b.EntryID > 0 && objectID.MatchString(b.Commit) && sampleDigest.MatchString(b.Hash)
}

func (b ManagedFileBaseline) matches(r model.GitOpsManagedFile) bool {
	return b.ID == r.ID && b.EntryID == r.EntryID && b.Commit == r.SourceCommit && b.Hash == r.ExpectedHash
}

// RefreshManagedFile 只允许在确认的单个实例条目上切换期望值，不删除映射或执行交付。
func (s *ImportDriftService) RefreshManagedFile(ctx context.Context, ownerID, instanceID, batchID, entryID uint, commit string, previous ManagedFileBaseline) (ManagedFileResponse, error) {
	rows, e := s.adoptFiles(ctx, ownerID, instanceID, batchID, []uint{entryID}, commit, false, &previous)
	if e != nil {
		return ManagedFileResponse{}, e
	}
	return rows[0], nil
}

type baselineProof struct {
	previous       ManagedFileBaseline
	target         string
	revision       uint64
	hash, semantic string
	sampled        time.Time
}

// 远程调用在事务外完成，不让慢节点长时间占用数据库写锁。
func (s *ImportDriftService) readBaseline(ctx context.Context, row model.GitOpsManagedFile, old ManagedFileBaseline) (*baselineProof, error) {
	db := s.db.WithContext(ctx)
	var current model.GitOpsManagedFile
	if db.Where("id=? AND instance_id=? AND path=?", old.ID, row.InstanceID, row.Path).First(&current).Error != nil || !old.matches(current) || current.BatchID >= row.BatchID {
		return nil, ErrSourceChanged
	}
	var inst model.Instance
	if db.Select("lifecycle_revision").First(&inst, row.InstanceID).Error != nil {
		return nil, ErrSourceChanged
	}
	target, e := (repository{db}).sampleTarget(row.InstanceID)
	if e != nil {
		return nil, e
	}
	out, e := s.sampleWorker(ctx, row.InstanceID, &workerpb.SampleGitOpsConfigRequest{Paths: []string{row.Path}})
	if e != nil {
		return nil, e
	}
	if len(out.Files) != 1 {
		return nil, ErrSourceChanged
	}
	proof := &baselineProof{previous: old, target: target.generation(""), revision: inst.LifecycleRevision, hash: out.Files[0].Sha256, sampled: time.Now()}
	if proof.hash != old.Hash {
		proof.semantic = out.Files[0].SemanticSha256
		if !proof.matchesSemantic(db, row) {
			return nil, ErrSourceChanged
		}
	}
	verified, e := s.sampleWorker(ctx, row.InstanceID, &workerpb.SampleGitOpsConfigRequest{Paths: []string{row.Path}})
	if e != nil {
		return nil, e
	}
	if verified.Generation != out.Generation || len(verified.Files) != 1 || verified.Files[0].Sha256 != proof.hash || verified.Files[0].SemanticSha256 != out.Files[0].SemanticSha256 {
		return nil, ErrSourceChanged
	}
	return proof, nil
}

// 持有来源和实例锁后重核确认记录、生命周期和实测摘要，旧绑定由同一事务内的条件更新核验。
func (s *ImportDriftService) verifyBaseline(tx *gorm.DB, proof *baselineProof, batch *model.GitOpsImportBatch, row model.GitOpsManagedFile) error {
	var inst model.Instance
	if tx.Select("lifecycle_revision,runtime_drift_pid,import_state").First(&inst, row.InstanceID).Error != nil || inst.LifecycleRevision != proof.revision || inst.RuntimeDriftPID != 0 || inst.ImportState != "" {
		return ErrSourceChanged
	}
	cur, e := (repository{tx}).sampleTarget(row.InstanceID)
	if e != nil || cur.generation("") != proof.target || cur.NodeStatus != model.NodeStatusOnline {
		return ErrSourceChanged
	}
	if _, ok := s.pool.Get(cur.NodeUUID); !ok {
		return ErrWorkerUnavailable
	}
	var active int64
	closed := []model.DeliveryBatchState{model.DeliveryBatchSucceeded, model.DeliveryBatchFailed, model.DeliveryBatchCancelled}
	if e := tx.Table("delivery_targets t").Joins("JOIN delivery_batches b ON b.id=t.batch_id").
		Where("t.target_id=? AND b.state NOT IN ?", row.InstanceID, closed).Count(&active).Error; e != nil {
		return e
	}
	if active != 0 {
		return ErrSourceChanged
	}
	if e := tx.Model(&model.ReleaseOperation{}).Where("instance_id=? AND state=?", row.InstanceID, "running").Count(&active).Error; e != nil {
		return e
	}
	if active != 0 {
		return ErrSourceChanged
	}
	return verifyRefreshEntry(tx, proof, batch, row)
}

func verifyRefreshEntry(tx *gorm.DB, proof *baselineProof, batch *model.GitOpsImportBatch, row model.GitOpsManagedFile) error {
	var b model.GitOpsImportBatch
	var entry model.GitOpsImportEntry
	lock := clause.Locking{Strength: "UPDATE"}
	if tx.Clauses(lock).First(&b, batch.ID).Error != nil || b.OwnerID != batch.OwnerID || b.State != ImportStateConfirmed || b.SourceType != ImportSourceInstanceGit ||
		b.WorkspaceID != batch.WorkspaceID || b.SourceID != row.SourceID || b.Revision != batch.Revision || b.SourceCommit != row.SourceCommit || b.SourceTree != row.SourceTree ||
		b.BindingRevision != row.BindingRevision || b.Environment != row.Environment || b.InstanceID != row.InstanceID {
		return ErrSourceChanged
	}
	if tx.Clauses(lock).First(&entry, row.EntryID).Error != nil || !entry.Selected || entry.State != ImportStateConfirmed || entry.BatchID != b.ID ||
		entry.RepoPath != row.RepoPath || entry.TargetPath != row.Path || entry.SourceKind != b.SourceType || entry.InstanceID != b.InstanceID ||
		entry.Environment != b.Environment || entry.SourceHash != row.ExpectedHash {
		return ErrSourceChanged
	}
	if time.Since(proof.sampled) > 10*time.Second || proof.hash != proof.previous.Hash && !proof.matchesSemantic(tx, row) {
		return ErrSourceChanged
	}
	return nil
}

// 后端启动会改写注释和键序。只承认与旧 Git 基准绑定的语义摘要，不能拿新提交或上次采样代替本次读回。
func (p *baselineProof) matchesSemantic(db *gorm.DB, row model.GitOpsManagedFile) bool {
	if row.Path != gitopsconfig.Properties || !sampleDigest.MatchString(p.semantic) {
		return false
	}
	var drift model.GitOpsDrift
	if db.Where("owner_id=0 AND instance_id=? AND path=? AND environment=? AND source_type=? AND source_revision=? AND expected_hash=?", row.InstanceID, row.Path, row.Environment, managedGitSourceType, p.previous.Commit, p.previous.Hash).Take(&drift).Error != nil {
		return false
	}
	return drift.ExpectedSemanticHash == p.semantic
}
