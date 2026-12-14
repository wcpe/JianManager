package service

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// worldBackupStore 将任务和备份记录作为一对提交，事务中不做节点调用、凭证解析或告警分发。
type worldBackupStore struct{ db *gorm.DB }

func (r worldBackupStore) instance(id uint) (*model.Instance, error) {
	var inst model.Instance
	err := r.db.Select("id", "uuid", "status", "node_id").Where("id = ?", id).Take(&inst).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrInstanceNotFound
	}
	return &inst, err
}

func (r worldBackupStore) policy(id uint) (*model.WorldBackupPolicy, error) {
	var p model.WorldBackupPolicy
	err := r.db.Where("instance_id = ?", id).Take(&p).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &p, err
}

// WorldBackupRunPage 仅返回实例范围内的执行记录。
type WorldBackupRunPage struct {
	Items    []model.WorldBackupRun `json:"items"`
	Total    int64                  `json:"total"`
	Page     int                    `json:"page"`
	PageSize int                    `json:"pageSize"`
}

func (s *WorldBackupService) ListRuns(instanceID uint, page, pageSize int) (*WorldBackupRunPage, error) {
	if _, err := s.store.instance(instanceID); err != nil {
		return nil, err
	}
	out := &WorldBackupRunPage{Items: []model.WorldBackupRun{}, Page: page, PageSize: pageSize}
	q := s.store.db.Model(&model.WorldBackupRun{}).Where("instance_id = ?", instanceID)
	if err := q.Count(&out.Total).Error; err != nil {
		return nil, err
	}
	if err := q.Order("created_at DESC, id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&out.Items).Error; err != nil {
		return nil, err
	}
	return out, nil
}

type worldJob struct {
	run     model.WorldBackupRun
	policy  model.WorldBackupPolicy
	task    model.Task
	stopped bool
}

func (r worldBackupStore) admit(id, actor uint, due *time.Time) (*worldJob, error) {
	job := &worldJob{}
	err := r.db.Transaction(func(tx *gorm.DB) error {
		store := worldBackupStore{db: tx}
		inst, err := store.instance(id)
		if err != nil {
			return err
		}
		p, err := store.policy(id)
		if err != nil {
			return err
		}
		if p == nil {
			return gorm.ErrRecordNotFound
		}
		job.policy = *p
		job.stopped = inst.Status == model.InstanceStatusStopped
		trigger := "manual"
		if due != nil {
			// 按当前修订和到期时间认领一次，插入失败时事务回滚，下一轮仍可尝试。
			trigger = "scheduled"
			claim := tx.Model(&model.WorldBackupPolicy{}).Where("instance_id = ? AND revision = ? AND enabled = ? AND next_run_at <= ?", id, p.Revision, true, *due).Update("next_run_at", nextWorldRun(p, *due))
			if claim.Error != nil {
				return claim.Error
			}
			if claim.RowsAffected != 1 {
				return ErrWorldPolicyChanged
			}
		} else if !job.stopped {
			return ErrInstanceNotStopped
		}
		var conflicts int64
		if err := tx.Model(&model.Task{}).Where("instance_id = ? AND kind IN ? AND state IN ?", id, []string{model.TaskKindWorldBackup, model.TaskKindSnapshotRollback, model.TaskKindBackupRestore, model.TaskKindBinaryUpgrade, model.TaskKindProvision, model.TaskKindBinaryProvision, model.TaskKindImport, model.TaskKindClone}, []model.TaskState{model.TaskStateRunning, model.TaskStatePending}).Count(&conflicts).Error; err != nil {
			return err
		}
		if conflicts != 0 {
			return ErrBackupInFlight
		}
		job.run = model.WorldBackupRun{RunID: uuid.NewString(), TaskID: uuid.NewString(), InstanceID: id, ActiveInstanceID: &id, InstanceUUID: inst.UUID, Revision: p.Revision, StorageID: p.StorageID, Location: p.Location, Trigger: trigger, State: "pending", Retention: "skipped", CreatedAt: time.Now().UTC()}
		if err := tx.Create(&job.run).Error; err != nil {
			if isUniqueViolation(err) {
				return ErrBackupInFlight
			}
			return err
		}
		job.task = model.Task{TaskID: job.run.TaskID, InstanceID: id, NodeID: inst.NodeID, Kind: model.TaskKindWorldBackup, State: model.TaskStatePending, Title: fmt.Sprintf("实例 #%d 世界备份", id), Detail: "等待执行", CreatedBy: actor}
		if err := tx.Create(&job.task).Error; err != nil {
			return err
		}
		return NewAuditService(tx).Record(actor, "world_backup.start", "instance", fmt.Sprint(id), worldAuditDetail(&job.run), "")
	})
	return job, err
}

func worldAuditDetail(run *model.WorldBackupRun) string {
	return fmt.Sprintf(`{"runId":%q,"taskId":%q,"revision":%d,"trigger":%q,"state":%q,"retention":%q}`, run.RunID, run.TaskID, run.Revision, run.Trigger, run.State, run.Retention)
}

func (r worldBackupStore) markRunning(job *worldJob) error {
	start := time.Now().UTC()
	return r.db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&model.WorldBackupRun{}).Where("run_id = ? AND state = ?", job.run.RunID, "pending").Updates(map[string]any{"state": "running", "started_at": start})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		return NewTaskService(tx).MarkRunning(job.run.TaskID)
	})
}

// worldHistory 同一个定位必须始终指向同一个仓库。外部快照和已移除的引用不进入保留白名单。
func worldHistory(db *gorm.DB, run *model.WorldBackupRun) *gorm.DB {
	return db.Model(&model.WorldBackupRun{}).Where("instance_id = ? AND instance_uuid = ? AND storage_id = ? AND location = ? AND state = ? AND removed_at IS NULL", run.InstanceID, run.InstanceUUID, run.StorageID, run.Location, "succeeded")
}

func (r worldBackupStore) history(run *model.WorldBackupRun, retention bool) (string, []string, error) {
	var rows []model.WorldBackupRun
	q := worldHistory(r.db, run).Select("repository_id", "snapshot_id").Order("id DESC")
	if !retention {
		q = q.Limit(1)
	}
	if err := q.Find(&rows).Error; err != nil {
		return "", nil, err
	}
	var repo string
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		if !worldDigest.MatchString(row.RepositoryID) || !worldDigest.MatchString(row.SnapshotID) || (repo != "" && repo != row.RepositoryID) {
			return "", nil, ErrInvalidWorldPolicy
		}
		repo = row.RepositoryID
		if retention {
			ids = append(ids, row.SnapshotID)
		}
	}
	return repo, ids, nil
}

func (r worldBackupStore) finish(run *model.WorldBackupRun, removed []string) (*model.Task, error) {
	now := time.Now().UTC()
	run.FinishedAt = &now
	run.ActiveInstanceID = nil
	var task model.Task
	err := r.db.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&model.WorldBackupRun{}).Where("run_id = ? AND state IN ?", run.RunID, []string{"pending", "running"}).Updates(map[string]any{
			"state": run.State, "active_instance_id": nil, "finished_at": now, "error_code": run.ErrorCode, "repository_id": run.RepositoryID, "snapshot_id": run.SnapshotID,
			"retention": run.Retention, "total_bytes": run.TotalBytes, "added_bytes": run.AddedBytes, "file_count": run.FileCount,
		})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		if err := tx.Where("task_id = ? AND kind = ?", run.TaskID, model.TaskKindWorldBackup).Take(&task).Error; err != nil {
			return err
		}
		task.State, task.Error = model.TaskStateFailed, run.ErrorCode
		if run.State == "succeeded" {
			task.State, task.Progress, task.Error = model.TaskStateSucceeded, 100, ""
			task.Result = fmt.Sprintf(`{"runId":%q,"snapshotId":%q,"retention":%q}`, run.RunID, run.SnapshotID, run.Retention)
			if err := tx.Model(&model.WorldBackupPolicy{}).Where("instance_id = ?", run.InstanceID).Update("last_success_at", now).Error; err != nil {
				return err
			}
			for len(removed) > 0 {
				n := min(len(removed), 500)
				if err := worldHistory(tx, run).Where("repository_id = ? AND snapshot_id IN ? AND id <> ?", run.RepositoryID, removed[:n], run.ID).Update("removed_at", now).Error; err != nil {
					return err
				}
				removed = removed[n:]
			}
		} else if task.CancelRequested {
			task.State = model.TaskStateCanceled
		}
		if err := tx.Model(&task).Select("state", "progress", "error", "result").Updates(&task).Error; err != nil {
			return err
		}
		audit := NewAuditService(tx)
		if err := audit.RecordResult(task.CreatedBy, "world_backup.finish", "instance", fmt.Sprint(run.InstanceID), worldAuditDetail(run), "", run.State == "succeeded", task.Error); err != nil {
			return err
		}
		if run.Retention != "skipped" {
			return audit.RecordResult(task.CreatedBy, "world_backup.retention", "instance", fmt.Sprint(run.InstanceID), worldAuditDetail(run), "", run.Retention == "succeeded", run.ErrorCode)
		}
		return nil
	})
	return &task, err
}
