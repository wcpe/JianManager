package gitops

import (
	"context"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

const singletonID = 1

type repository struct{ db *gorm.DB }

func (r repository) source(ctx context.Context) (*model.GitOpsSource, error) {
	var current model.GitOpsSource
	result := r.db.WithContext(ctx).Where("id = ?", singletonID).Limit(1).Find(&current)
	if result.Error != nil || result.RowsAffected == 0 {
		return nil, result.Error
	}
	return &current, nil
}

func (r repository) save(ctx context.Context, b model.GitOpsBinding) (*model.GitOpsSource, error) {
	state := "pending"
	if !b.Enabled {
		state = "disabled"
	}
	if b.Revision == 0 {
		b.Revision = 1
		src := model.GitOpsSource{ID: singletonID, GitOpsBinding: b, State: state}
		result := r.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&src)
		if result.Error != nil {
			return nil, result.Error
		}
		if result.RowsAffected == 0 {
			return nil, ErrSourceChanged
		}
		return &src, nil
	}
	old, err := r.source(ctx)
	if err != nil {
		return nil, err
	}
	if old == nil || b.Revision != old.Revision {
		return nil, ErrSourceChanged
	}
	updates := map[string]any{
		"revision": b.Revision + 1, "owner": b.Owner, "repo": b.Repo, "branch": b.Branch,
		"enabled": b.Enabled, "poll_seconds": b.PollSeconds, "token_env": b.TokenEnv,
		"webhook_env": b.WebhookEnv, "state": state, "last_error_code": "",
	}
	// 同一分支只写绑定字段，避免覆盖上次读表后刚完成的一轮观测。
	if !strings.EqualFold(old.Owner, b.Owner) || !strings.EqualFold(old.Repo, b.Repo) || old.Branch != b.Branch {
		updates["last_attempt_at"], updates["last_success_at"] = nil, nil
		updates["commit_sha"], updates["tree_sha"], updates["sync_trigger"] = "", "", ""
	}
	if old.TokenEnv != b.TokenEnv {
		updates["retry_at"] = nil
	}
	var saved *model.GitOpsSource
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&model.GitOpsSource{}).Where("id = ? AND revision = ?", singletonID, b.Revision).Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrSourceChanged
		}
		var err error
		saved, err = (repository{tx}).source(ctx)
		return err
	})
	return saved, err
}

func activeRevision(db *gorm.DB, revision uint64) *gorm.DB {
	return db.Model(&model.GitOpsSource{}).Where("id = ? AND revision = ? AND enabled = ?", singletonID, revision, true)
}

func (r repository) begin(ctx context.Context, revision uint64, trigger string) (bool, error) {
	result := activeRevision(r.db.WithContext(ctx), revision).Updates(map[string]any{
		"state": "syncing", "sync_trigger": trigger, "last_attempt_at": time.Now().UTC(),
		"last_error_code": "", "retry_at": nil,
	})
	return result.RowsAffected == 1, result.Error
}

func (r repository) fail(ctx context.Context, revision uint64, code Code, retryAt *time.Time) error {
	return activeRevision(r.db.WithContext(ctx), revision).Updates(map[string]any{
		"state": "error", "last_error_code": string(code), "retry_at": retryAt,
	}).Error
}

func (r repository) succeed(ctx context.Context, b model.GitOpsBinding, v revision) error {
	now := time.Now().UTC()
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 先以修订号争取更新资格。迟到的旧版本即使从未出现过，也不再写入观测表。
		result := activeRevision(tx, b.Revision).Updates(map[string]any{
			"state": "ready", "commit_sha": v.commit, "tree_sha": v.tree, "last_success_at": now,
			"last_error_code": "", "retry_at": nil,
		})
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		obs := model.GitOpsObservation{
			Owner: strings.ToLower(b.Owner), Repo: strings.ToLower(b.Repo), Branch: b.Branch,
			BranchDigest: model.IdentityDigest(b.Branch),
			Commit:       v.commit, Tree: v.tree, ObservedAt: now,
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&obs).Error; err != nil {
			return err
		}
		return pruneObservations(tx, obs)
	})
}

// 当前成功观测占一个席位。回到旧版本时仍保留首次时间，不能用插入结果推断已有行的主键。
func pruneObservations(tx *gorm.DB, current model.GitOpsObservation) error {
	const capacity, batch = 4096, 64
	pinned := tx.Model(&model.GitOpsObservation{}).Select("id").
		Where("owner = ? AND repo = ? AND branch_digest = ? AND commit_sha = ?",
			current.Owner, current.Repo, current.BranchDigest, current.Commit)
	// 按主键逆序跳过要保留的记录，旧库积压分多轮收敛，避免整表计数和大批量删除。
	var ids []uint64
	if err := tx.Model(&model.GitOpsObservation{}).Where("id <> (?)", pinned).
		Order("id DESC").Offset(capacity-1).Limit(batch).Pluck("id", &ids).Error; err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	return tx.Delete(&model.GitOpsObservation{}, ids).Error
}
