package gitops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"gorm.io/gorm"
)

// history 返回零值批次仅表示历史清单从未联动过 JAR。配置和插件不能分别取自不同批次。
func (s *RollbackService) history(ctx context.Context, m model.ReleaseManifest, ids []uint) (model.DeliveryBatch, error) {
	b, err := jarHistory(s.db.WithContext(ctx), m, ids)
	if err == nil && b.ID == 0 {
		err = s.delivered(ctx, m, ids)
	}
	return b, err
}

// jarHistory 优先选择最近一次成功的联合交付。联合历史损坏时拒绝回退，
// 不能悄悄选用同一清单的配置交付，或在审批期间改用另一份制品。
func jarHistory(db *gorm.DB, m model.ReleaseManifest, ids []uint) (model.DeliveryBatch, error) {
	var b model.DeliveryBatch
	err := db.Where("manifest_id = ?", fmt.Sprint(m.ID)).
		Where("jar_lock_id <> '' OR jar_lock_digest <> '' OR jar_receipt <> '' OR jar_plugin <> '' OR jar_version <> '' OR jar_sha256 <> '' OR jar_baseline <> ''").
		Order("CASE WHEN state = 'succeeded' THEN 0 ELSE 1 END, id DESC").Take(&b).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return b, nil
	}
	if err != nil {
		return b, err
	}
	if b.State != model.DeliveryBatchSucceeded || b.CreatedBy != m.CreatedBy || b.ManifestDigest != m.Digest || !jarScope(m, ids) {
		return b, ErrTargetVersionUnavailable
	}
	if err = recheckManifestTargets(db, m.ID, ids); err != nil {
		return b, err
	}
	var rows []model.DeliveryTarget
	if err = db.Where("batch_id = ?", b.ID).Limit(2).Find(&rows).Error; err != nil {
		return b, err
	}
	if len(rows) != 1 || rows[0].TargetID != ids[0] {
		return b, ErrTargetDrifted
	}
	expected, err := expectedReceipts(db, m.ID, ids)
	if err != nil {
		return b, err
	}
	if !verifiedJarTarget(db, b, rows[0], expected[ids[0]]) {
		return b, ErrArtifactUnavailable
	}
	return b, nil
}

// 除运行回执外，核对同一批次的配置摘要、实际目录锁及目标文件版本。
func verifiedJarTarget(db *gorm.DB, b model.DeliveryBatch, t model.DeliveryTarget, digest string) bool {
	if t.State != model.DeliveryTargetStateActivated || t.CurrentStep != "" || t.BatchID != b.ID ||
		digest == "" || t.ExpectedDigest != digest || t.AppliedDigest != digest || !VerifiedJarReceipt(b, t.TargetID) {
		return false
	}
	var r model.JarReceipt
	if json.Unmarshal([]byte(b.JarReceipt), &r) != nil || r.ConfigDigest != digest {
		return false
	}
	var lock model.ReleaseArtifactLock
	if err := db.First(&lock, "id = ?", b.JarLockID).Error; err != nil || lock.ID != b.JarLockID || lock.Digest != b.JarLockDigest {
		return false
	}
	option, err := jarOption(db, b.CreatedBy, t.TargetID, lock)
	return err == nil && option.Plugin == r.Plugin && option.Version == r.Version && option.SHA256 == r.SHA256
}

// 同一回退的两份证据必须来自不同进程。恢复旧版本时不能把旧进程的回执当成新进程激活。
func replayJarActivated(tx *gorm.DB, o model.RollbackOrder, b model.DeliveryBatch, t model.DeliveryTarget, digest string) bool {
	if !verifiedJarTarget(tx, b, t, digest) {
		return false
	}
	var old model.DeliveryBatch
	if tx.First(&old, o.HistoryDeliveryID).Error != nil || old.CreatedBy != o.CreatedBy || old.ManifestID != fmt.Sprint(o.TargetManifestID) ||
		old.ManifestDigest != o.HistoryDigest || old.JarLockID != o.JarLockID || old.JarLockDigest != o.JarLockDigest ||
		!VerifiedJarReceipt(old, t.TargetID) {
		return false
	}
	var before, after model.JarReceipt
	return json.Unmarshal([]byte(old.JarReceipt), &before) == nil && json.Unmarshal([]byte(b.JarReceipt), &after) == nil &&
		before.ConfigDigest == digest && before.Generation != after.Generation
}
