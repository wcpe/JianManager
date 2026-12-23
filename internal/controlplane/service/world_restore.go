package service

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

var (
	ErrRestoreInvalidPath      = errors.New("恢复目标路径不安全")
	ErrRestoreInvalidRequest   = errors.New("恢复请求无效")
	ErrRestoreSnapshotNotFound = errors.New("恢复快照不存在")
	ErrRestorePreflightExpired = errors.New("恢复预检已过期")
	ErrRestoreRunNotCancelable = errors.New("恢复任务不可取消")
	ErrRestoreRunNotRetryable  = errors.New("恢复任务不可重试")
)

type WorldRestoreService struct {
	db    *gorm.DB
	tasks *TaskService
}

func NewWorldRestoreService(db *gorm.DB, tasks *TaskService) *WorldRestoreService {
	return &WorldRestoreService{db: db, tasks: tasks}
}

type WorldRestoreSnapshot struct {
	SnapshotID     string    `json:"snapshotId"`
	RunID          string    `json:"runId"`
	CreatedAt      time.Time `json:"createdAt"`
	State          string    `json:"state"`
	FileCount      int64     `json:"fileCount"`
	TotalBytes     int64     `json:"totalBytes"`
	IntegrityState string    `json:"integrityState"`
}

type WorldRestoreSnapshotPage struct {
	Items    []WorldRestoreSnapshot `json:"items"`
	Total    int64                  `json:"total"`
	Page     int                    `json:"page"`
	PageSize int                    `json:"pageSize"`
}

type WorldRestorePreflightInput struct {
	SnapshotID string   `json:"snapshotId" binding:"required"`
	WorldDirs  []string `json:"worldDirs"`
	PluginDirs []string `json:"pluginDirs"`
	TargetKind string   `json:"targetKind" binding:"required"`
	// 兼容早期客户端的显式目标字段；新客户端不得传宿主绝对路径。
	TargetID   string `json:"targetId"`
	TargetPath string `json:"targetPath"`
}

type WorldRestoreRequest struct {
	PreflightID    string `json:"preflightId" binding:"required"`
	Confirm        string `json:"confirm" binding:"required"`
	IdempotencyKey string `json:"idempotencyKey" binding:"required"`
}

type WorldRestoreTicket struct {
	RunID          string     `json:"runId"`
	TaskID         string     `json:"taskId"`
	TargetID       string     `json:"targetId"`
	SnapshotID     string     `json:"snapshotId"`
	PreflightID    string     `json:"preflightId"`
	TargetKind     string     `json:"targetKind"`
	State          string     `json:"state"`
	IntegrityState string     `json:"integrityState"`
	TrialState     string     `json:"trialState"`
	ErrorCode      string     `json:"errorCode,omitempty"`
	StartedAt      *time.Time `json:"startedAt,omitempty"`
	FinishedAt     *time.Time `json:"finishedAt,omitempty"`
}

func (s *WorldRestoreService) ListSnapshots(instanceID uint, page, pageSize int) (*WorldRestoreSnapshotPage, error) {
	return s.ListSnapshotsWithRange(instanceID, page, pageSize, nil, nil)
}

func (s *WorldRestoreService) ListSnapshotsWithRange(instanceID uint, page, pageSize int, from, to *time.Time) (*WorldRestoreSnapshotPage, error) {
	if page < 1 || pageSize < 1 || pageSize > 100 {
		return nil, ErrRestoreInvalidRequest
	}
	q := s.db.Model(&model.WorldBackupRun{}).Where("instance_id = ? AND state = ? AND snapshot_id <> '' AND removed_at IS NULL", instanceID, "succeeded")
	if from != nil {
		q = q.Where("created_at >= ?", from.UTC())
	}
	if to != nil {
		q = q.Where("created_at <= ?", to.UTC())
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, err
	}
	var runs []model.WorldBackupRun
	if err := q.Order("created_at DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&runs).Error; err != nil {
		return nil, err
	}
	items := make([]WorldRestoreSnapshot, 0, len(runs))
	for _, run := range runs {
		integrity := "verified"
		if run.FileCount <= 0 || run.TotalBytes < 0 || !validRestoreSnapshotID(run.SnapshotID) {
			integrity = "failed"
		}
		items = append(items, WorldRestoreSnapshot{SnapshotID: run.SnapshotID, RunID: run.RunID, CreatedAt: run.CreatedAt, State: run.State, FileCount: run.FileCount, TotalBytes: run.TotalBytes, IntegrityState: integrity})
	}
	return &WorldRestoreSnapshotPage{Items: items, Total: total, Page: page, PageSize: pageSize}, nil
}

func (s *WorldRestoreService) Preflight(instanceID uint, in WorldRestorePreflightInput) (*model.WorldRestorePreflight, error) {
	if in.TargetKind != "isolated_dir" || !validRestoreSnapshotID(in.SnapshotID) {
		return nil, ErrRestoreInvalidRequest
	}
	var run model.WorldBackupRun
	if err := s.db.Where("instance_id = ? AND snapshot_id = ? AND state = ? AND removed_at IS NULL", instanceID, in.SnapshotID, "succeeded").Order("created_at DESC").First(&run).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrRestoreSnapshotNotFound
		}
		return nil, err
	}
	if run.FileCount <= 0 || run.TotalBytes < 0 {
		return nil, ErrRestoreInvalidRequest
	}
	var policy model.WorldBackupPolicy
	_ = s.db.Where("instance_id = ?", instanceID).First(&policy).Error
	worldDirs, pluginDirs := in.WorldDirs, in.PluginDirs
	if len(worldDirs) == 0 && len(pluginDirs) == 0 {
		worldDirs, pluginDirs = policy.WorldDirs, policy.PluginDirs
	}
	if err := validateRestoreDirs(worldDirs, false); err != nil {
		return nil, err
	}
	if err := validateRestoreDirs(pluginDirs, true); err != nil {
		return nil, err
	}
	if len(worldDirs)+len(pluginDirs) == 0 {
		return nil, ErrRestoreInvalidRequest
	}
	targetID := uuid.NewString()
	path, err := safeIsolatedPath(instanceID, targetID)
	if err != nil {
		return nil, err
	}
	p := &model.WorldRestorePreflight{PreflightID: uuid.NewString(), InstanceID: instanceID, SnapshotID: in.SnapshotID, TargetKind: in.TargetKind, TargetID: targetID, TargetPath: path, TargetPathMasked: "isolated_dir/" + targetID, WorldDirs: worldDirs, PluginDirs: pluginDirs, Items: int(run.FileCount), EstimatedBytes: run.TotalBytes, IntegrityState: "verified", ExpiresAt: time.Now().UTC().Add(15 * time.Minute)}
	if err := s.db.Create(p).Error; err != nil {
		return nil, err
	}
	return p, nil
}

func (s *WorldRestoreService) Start(instanceID, actor uint, in WorldRestoreRequest) (*WorldRestoreTicket, error) {
	if strings.TrimSpace(in.IdempotencyKey) == "" || strings.TrimSpace(in.PreflightID) == "" || in.Confirm != in.PreflightID {
		return nil, ErrRestoreInvalidRequest
	}
	var existing model.WorldRestoreRun
	if err := s.db.Where("instance_id = ? AND idempotency_key = ?", instanceID, in.IdempotencyKey).First(&existing).Error; err == nil {
		return restoreTicket(&existing), nil
	}
	var p model.WorldRestorePreflight
	if err := s.db.Where("instance_id = ? AND preflight_id = ?", instanceID, in.PreflightID).First(&p).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrRestoreInvalidRequest
		}
		return nil, err
	}
	if time.Now().UTC().After(p.ExpiresAt) || p.UsedAt != nil {
		return nil, ErrRestorePreflightExpired
	}
	var active int64
	if err := s.db.Model(&model.WorldRestoreRun{}).Where("instance_id = ? AND state IN ?", instanceID, []string{"pending", "validating", "restoring", "trial_starting"}).Count(&active).Error; err != nil {
		return nil, err
	}
	if active > 0 {
		return nil, ErrRestoreRunNotRetryable
	}
	taskID := uuid.NewString()
	runID := uuid.NewString()
	task := &model.Task{TaskID: taskID, InstanceID: instanceID, Kind: model.TaskKindWorldRestore, State: model.TaskStatePending, Title: "世界恢复", Detail: "隔离目录恢复任务", CreatedBy: actor}
	run := &model.WorldRestoreRun{RunID: runID, TaskID: taskID, InstanceID: instanceID, PreflightID: p.PreflightID, SnapshotID: p.SnapshotID, IdempotencyKey: in.IdempotencyKey, TargetKind: p.TargetKind, TargetID: p.TargetID, TargetPath: p.TargetPath, State: "pending", IntegrityState: p.IntegrityState, TrialState: "not_started"}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(task).Error; err != nil {
			return err
		}
		if err := tx.Create(run).Error; err != nil {
			return err
		}
		now := time.Now().UTC()
		return tx.Model(&model.WorldRestorePreflight{}).Where("id = ?", p.ID).Updates(map[string]any{"used_at": &now}).Error
	})
	if err != nil {
		return nil, err
	}
	return restoreTicket(run), nil
}

func restoreTicket(run *model.WorldRestoreRun) *WorldRestoreTicket {
	return &WorldRestoreTicket{RunID: run.RunID, TaskID: run.TaskID, TargetID: run.TargetID, SnapshotID: run.SnapshotID, PreflightID: run.PreflightID, TargetKind: run.TargetKind, State: run.State, IntegrityState: run.IntegrityState, TrialState: run.TrialState, ErrorCode: run.ErrorCode, StartedAt: run.StartedAt, FinishedAt: run.FinishedAt}
}

func (s *WorldRestoreService) ListRuns(instanceID uint, page, pageSize int, state string) (map[string]any, error) {
	if page < 1 || pageSize < 1 || pageSize > 100 {
		return nil, ErrRestoreInvalidRequest
	}
	q := s.db.Model(&model.WorldRestoreRun{}).Where("instance_id = ?", instanceID)
	if state != "" {
		q = q.Where("state = ?", state)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, err
	}
	var runs []model.WorldRestoreRun
	if err := q.Order("created_at DESC, id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&runs).Error; err != nil {
		return nil, err
	}
	for i := range runs {
		runs[i].TargetPath = ""
	}
	return map[string]any{"items": runs, "total": total, "page": page, "pageSize": pageSize}, nil
}

func (s *WorldRestoreService) GetRun(instanceID uint, runID string) (*model.WorldRestoreRun, error) {
	var run model.WorldRestoreRun
	if err := s.db.Where("instance_id = ? AND run_id = ?", instanceID, runID).First(&run).Error; err != nil {
		return nil, err
	}
	run.TargetPath = ""
	return &run, nil
}

func (s *WorldRestoreService) Cancel(instanceID uint, runID string) error {
	var run model.WorldRestoreRun
	if err := s.db.Where("instance_id = ? AND run_id = ?", instanceID, runID).First(&run).Error; err != nil {
		return err
	}
	if run.State != "pending" && run.State != "running" {
		return ErrRestoreRunNotCancelable
	}
	now := time.Now().UTC()
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&run).Updates(map[string]any{"state": "cancelled", "error_code": "CANCELLED", "finished_at": &now}).Error; err != nil {
			return err
		}
		return tx.Model(&model.Task{}).Where("task_id = ?", run.TaskID).Updates(map[string]any{"state": model.TaskStateCanceled}).Error
	})
}

func (s *WorldRestoreService) Retry(instanceID, actor uint, runID, idempotencyKey string) (*WorldRestoreTicket, error) {
	var old model.WorldRestoreRun
	if err := s.db.Where("instance_id = ? AND run_id = ?", instanceID, runID).First(&old).Error; err != nil {
		return nil, err
	}
	if old.State != "failed" && old.State != "canceled" && old.State != "cancelled" {
		return nil, ErrRestoreRunNotRetryable
	}
	var p model.WorldRestorePreflight
	if err := s.db.Where("instance_id = ? AND preflight_id = ?", instanceID, old.PreflightID).First(&p).Error; err != nil {
		return nil, err
	}
	p.ID = 0
	p.PreflightID = uuid.NewString()
	p.TargetID = uuid.NewString()
	p.TargetPath, _ = safeIsolatedPath(instanceID, p.TargetID)
	p.TargetPathMasked = "isolated_dir/" + p.TargetID
	p.ExpiresAt = time.Now().UTC().Add(15 * time.Minute)
	p.UsedAt = nil
	if err := s.db.Create(&p).Error; err != nil {
		return nil, err
	}
	return s.Start(instanceID, actor, WorldRestoreRequest{PreflightID: p.PreflightID, Confirm: p.PreflightID, IdempotencyKey: idempotencyKey})
}

func safeIsolatedPath(instanceID uint, targetID string) (string, error) {
	if strings.TrimSpace(targetID) == "" || !validUUID(targetID) {
		return "", ErrRestoreInvalidPath
	}
	return filepath.Join("isolated_dir", fmt.Sprint(instanceID), targetID), nil
}

func validateRestoreDirs(dirs []string, plugin bool) error {
	seen := make(map[string]struct{}, len(dirs))
	for _, raw := range dirs {
		v := strings.TrimSpace(raw)
		if v == "" || strings.ContainsAny(v, "\\\x00\r\n") || path.IsAbs(v) || path.Clean(v) != v || v == "." || v == ".." || strings.HasPrefix(v, "../") || strings.Contains(v, "/../") || strings.Contains(v, ":") {
			return ErrRestoreInvalidPath
		}
		if plugin && !strings.HasPrefix(v, "plugins/") || !plugin && strings.HasPrefix(v, "plugins/") {
			return ErrRestoreInvalidPath
		}
		if _, ok := seen[v]; ok {
			return ErrRestoreInvalidPath
		}
		seen[v] = struct{}{}
	}
	return nil
}

func validUUID(v string) bool { _, err := uuid.Parse(v); return err == nil }

func validRestoreSnapshotID(v string) bool {
	if len(v) != 64 {
		return false
	}
	for _, r := range v {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}
