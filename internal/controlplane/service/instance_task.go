package service

import (
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// 这些任务的执行体只存在于控制面进程。世界备份另有运行记录，须由专属事务配对回收。
var localInstanceTaskKinds = []string{
	model.TaskKindBackupCreate, model.TaskKindBackupRestore, model.TaskKindSnapshotCreate,
	model.TaskKindSnapshotRollback, model.TaskKindBinaryUpgrade,
}

// RecoverInterruptedInstanceTasks 只在单控制面独占启动、各入口尚未接收请求时调用。
// 旧进程的执行体已不存在，无法确认远端结果，保留历史且不自动重放覆盖操作。
func RecoverInterruptedInstanceTasks(db *gorm.DB) error {
	return db.Model(&model.Task{}).
		Where("instance_id <> 0 AND kind IN ? AND state IN ?", localInstanceTaskKinds, []model.TaskState{model.TaskStatePending, model.TaskStateRunning}).
		Updates(map[string]any{"state": model.TaskStateFailed, "error": "INTERRUPTED"}).Error
}

// withInstanceAdmission 先锁实例行，再复核冲突并登记。锁仅覆盖一次准入事务内的定点查询、
// 业务记录与任务写入，提交后由在途任务占位。留底、停服、节点调用和等待均在事务外。
func withInstanceAdmission(db *gorm.DB, id uint, apply func(*gorm.DB, *model.Instance) error) error {
	return db.Transaction(func(tx *gorm.DB) error {
		// SQLite 不支持行锁。首条语句取得写资格，避免读事务升级时与另一连接互相等待。
		if tx.Dialector.Name() == "sqlite" {
			if err := tx.Model(&model.Instance{}).Where("id = ?", id).UpdateColumn("id", gorm.Expr("id")).Error; err != nil {
				return err
			}
		}
		var inst model.Instance
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "uuid", "status", "node_id").Where("id = ?", id).Take(&inst).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrInstanceNotFound
		}
		if err != nil {
			return err
		}
		return apply(tx, &inst)
	})
}

// 通用归档和世界备份可并行读取，恢复、版本替换和回滚会改写目录，必须与读取互斥。
// 这里只把世界备份原本要规避的搭建、迁移与克隆保留在其自身的准入检查内。
func ensureInstanceTaskAllowed(db *gorm.DB, id uint, kind string) error {
	conflicts := []string{model.TaskKindBackupRestore, model.TaskKindSnapshotRollback, model.TaskKindBinaryUpgrade}
	busy := ErrBackupInFlight
	switch kind {
	case model.TaskKindWorldBackup:
		conflicts = append(conflicts, model.TaskKindWorldBackup, model.TaskKindSnapshotCreate,
			model.TaskKindProvision, model.TaskKindBinaryProvision, model.TaskKindImport, model.TaskKindClone)
	case model.TaskKindBackupCreate:
		conflicts = append(conflicts, model.TaskKindBackupCreate)
	case model.TaskKindSnapshotCreate:
		busy = ErrSnapshotOperationInFlight
		conflicts = append(conflicts, model.TaskKindWorldBackup, model.TaskKindSnapshotCreate)
	case model.TaskKindSnapshotRollback, model.TaskKindBinaryUpgrade, model.TaskKindBackupRestore:
		if kind == model.TaskKindSnapshotRollback {
			busy = ErrSnapshotOperationInFlight
		} else if kind == model.TaskKindBinaryUpgrade {
			busy = ErrBinaryVersionOperationInFlight
		}
		conflicts = append(conflicts, model.TaskKindWorldBackup, model.TaskKindSnapshotCreate, model.TaskKindBackupCreate)
	default:
		return errors.New("不支持的实例操作")
	}
	var count int64
	if err := db.Model(&model.Task{}).Where("instance_id = ? AND kind IN ? AND state IN ?", id, conflicts,
		[]model.TaskState{model.TaskStatePending, model.TaskStateRunning}).Count(&count).Error; err != nil {
		return fmt.Errorf("查询实例在途操作失败: %w", err)
	}
	if count != 0 {
		return busy
	}
	return nil
}

// reserveInstanceTask 将业务登记与任务占位一起提交，任一失败不遗留假在途记录。
func (s *TaskService) reserveInstanceTask(spec RunSpec, register func(*gorm.DB) error) (string, error) {
	if !slices.Contains(localInstanceTaskKinds, spec.Kind) {
		return "", errors.New("实例任务类型无效")
	}
	taskID := uuid.NewString()
	err := withInstanceAdmission(s.db, spec.InstanceID, func(tx *gorm.DB, inst *model.Instance) error {
		if err := ensureInstanceTaskAllowed(tx, inst.ID, spec.Kind); err != nil {
			return err
		}
		if spec.NodeID != 0 && spec.NodeID != inst.NodeID {
			return errors.New("实例归属节点已变化，请重新提交")
		}
		if spec.Kind == model.TaskKindBackupRestore || spec.Kind == model.TaskKindBinaryUpgrade {
			switch inst.Status {
			case model.InstanceStatusStarting, model.InstanceStatusRunning, model.InstanceStatusStopping:
				if spec.Kind == model.TaskKindBinaryUpgrade {
					return ErrBinaryUpgradeInstanceRunning
				}
				return ErrInstanceNotStopped
			}
		}
		if register != nil {
			if err := register(tx); err != nil {
				return err
			}
		}
		_, err := NewTaskService(tx).createTask(taskID, inst.NodeID, inst.ID, spec.Kind, spec.Title, "排队中", spec.CreatedBy)
		return err
	})
	if err != nil {
		return "", err
	}
	return taskID, nil
}
