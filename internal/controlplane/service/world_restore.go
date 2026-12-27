package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

var (
	ErrRestoreInvalidPath      = errors.New("恢复目标路径不安全")
	ErrRestoreInvalidRequest   = errors.New("恢复请求无效")
	ErrRestoreSnapshotNotFound = errors.New("恢复快照不存在")
	ErrRestorePreflightExpired = errors.New("恢复预检已过期")
	ErrRestoreRunNotCancelable = errors.New("恢复任务不可取消")
	ErrRestoreRunNotRetryable  = errors.New("恢复任务不可重试")
	ErrRestoreInProgress       = errors.New("恢复任务正在执行")
)

type WorldRestoreService struct {
	db      *gorm.DB
	tasks   *TaskService
	pool    *cpgrpc.ClientPool
	ctx     context.Context
	stop    context.CancelFunc
	mu      sync.Mutex
	wg      sync.WaitGroup
	cancels map[string]context.CancelFunc
}

func NewWorldRestoreService(db *gorm.DB, tasks *TaskService, pools ...*cpgrpc.ClientPool) *WorldRestoreService {
	ctx, stop := context.WithCancel(context.Background())
	var pool *cpgrpc.ClientPool
	if len(pools) > 0 {
		pool = pools[0]
	}
	return &WorldRestoreService{db: db, tasks: tasks, pool: pool, ctx: ctx, stop: stop, cancels: make(map[string]context.CancelFunc)}
}

// Recover 回收上次控制面进程遗留的恢复任务；恢复不会自动重放，避免重复写入隔离目录。
func (s *WorldRestoreService) Recover() error {
	var runs []model.WorldRestoreRun
	if err := s.db.Where("state IN ?", []string{"pending", "validating", "restoring", "trial_starting"}).Find(&runs).Error; err != nil {
		return err
	}
	for i := range runs {
		now := time.Now().UTC()
		if err := s.db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&model.WorldRestoreRun{}).Where("run_id = ?", runs[i].RunID).Updates(map[string]any{"state": "failed", "error_code": "INTERRUPTED", "finished_at": &now}).Error; err != nil {
				return err
			}
			return tx.Model(&model.Task{}).Where("task_id = ?", runs[i].TaskID).Updates(map[string]any{"state": model.TaskStateFailed, "error": "INTERRUPTED"}).Error
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *WorldRestoreService) Stop() {
	s.stop()
	s.mu.Lock()
	for _, cancel := range s.cancels {
		cancel()
	}
	s.mu.Unlock()
	s.wg.Wait()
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
		return nil, ErrRestoreInProgress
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
	s.runAsync(run.RunID)
	return restoreTicket(run), nil
}

func (s *WorldRestoreService) runAsync(runID string) {
	ctx, cancel := context.WithCancel(s.ctx)
	s.mu.Lock()
	s.cancels[runID] = cancel
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		defer func() { s.mu.Lock(); delete(s.cancels, runID); s.mu.Unlock(); cancel() }()
		s.execute(ctx, runID)
	}()
}

func (s *WorldRestoreService) execute(ctx context.Context, runID string) {
	var run model.WorldRestoreRun
	if err := s.db.Where("run_id = ?", runID).First(&run).Error; err != nil {
		return
	}
	if err := s.db.Model(&model.WorldRestoreRun{}).Where("run_id = ? AND state = ?", runID, "pending").Update("state", "validating").Error; err != nil {
		return
	}
	_ = s.tasks.MarkRunning(run.TaskID)
	s.tasks.SetStage(run.TaskID, 10, "校验快照、路径与恢复渠道")
	count, bytes, code := s.dispatch(ctx, &run)
	if ctx.Err() != nil {
		var current model.WorldRestoreRun
		if s.db.Where("run_id = ?", runID).First(&current).Error == nil && current.State == "cancelled" {
			return
		}
		code = "INTERRUPTED"
	}
	now := time.Now().UTC()
	state := "succeeded"
	if code != "" {
		state = "failed"
	}
	updates := map[string]any{"state": state, "integrity_state": map[bool]string{true: "verified", false: "failed"}[code == ""], "finished_at": &now}
	if code != "" {
		updates["error_code"] = code
	}
	updates["started_at"] = &now
	if count > 0 {
		updates["file_count"] = count
	}
	if bytes > 0 {
		updates["total_bytes"] = bytes
	}
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		return tx.Model(&model.WorldRestoreRun{}).Where("run_id = ? AND state <> ?", runID, "cancelled").Updates(updates).Error
	}); err != nil {
		slog.Warn("世界恢复结果写入失败", "runId", runID, "error", err)
		return
	}
	if state == "succeeded" {
		_ = s.tasks.MarkSucceeded(run.TaskID, fmt.Sprintf(`{"runId":%q}`, run.RunID))
	} else {
		_ = s.tasks.MarkFailed(run.TaskID, code)
	}
}

func (s *WorldRestoreService) dispatch(ctx context.Context, run *model.WorldRestoreRun) (int64, int64, string) {
	if s.pool == nil {
		return 0, 0, "WORKER_UNAVAILABLE"
	}
	var inst model.Instance
	if err := s.db.Where("id = ?", run.InstanceID).First(&inst).Error; err != nil {
		return 0, 0, "NOT_FOUND"
	}
	var node model.Node
	if err := s.db.Select("uuid").Where("id = ?", inst.NodeID).First(&node).Error; err != nil {
		return 0, 0, "WORKER_UNAVAILABLE"
	}
	client, ok := s.pool.Get(node.UUID)
	if !ok || client == nil || client.Worker == nil {
		return 0, 0, "WORKER_UNAVAILABLE"
	}
	var policy model.WorldBackupPolicy
	if err := s.db.Where("instance_id = ?", run.InstanceID).First(&policy).Error; err != nil {
		return 0, 0, "INVALID_POLICY"
	}
	var backup model.WorldBackupRun
	if err := s.db.Where("instance_id = ? AND snapshot_id = ? AND state = ? AND removed_at IS NULL", run.InstanceID, run.SnapshotID, "succeeded").Order("created_at DESC").First(&backup).Error; err != nil {
		return 0, 0, "SNAPSHOT_NOT_FOUND"
	}
	storage, location, err := (worldBackupStore{db: s.db}).worldStorage(&policy, inst.UUID)
	if err != nil || location != backup.Location {
		return 0, 0, "REPOSITORY_MISMATCH"
	}
	spec, err := resolveBackupStorageSpec(storage)
	if err != nil {
		return 0, 0, "AUTH_FAILED"
	}
	password, err := resolveEnvRef("${" + policy.PasswordEnv + "}")
	if err != nil || strings.TrimSpace(password) == "" {
		return 0, 0, "AUTH_FAILED"
	}
	var pf model.WorldRestorePreflight
	if err := s.db.Where("preflight_id = ?", run.PreflightID).First(&pf).Error; err != nil {
		return 0, 0, "INVALID_REQUEST"
	}
	_ = s.db.Model(&model.WorldRestoreRun{}).Where("run_id = ? AND state = ?", run.RunID, "validating").Update("state", "restoring").Error
	s.tasks.SetStage(run.TaskID, 40, "Worker 正在恢复到隔离目录并校验完整性")
	resp, err := client.Worker.CreateWorldBackup(ctx, &workerpb.CreateWorldBackupRequest{InstanceUuid: inst.UUID, RunId: "restore-" + run.TargetID, WorldDirs: pf.WorldDirs, PluginDirs: pf.PluginDirs, Storage: spec, Password: password, ExpectedRepositoryId: backup.RepositoryID, KnownSnapshotIds: []string{run.SnapshotID}, KeepLast: 0})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return 0, 0, "INTERRUPTED"
		}
		return 0, 0, "WORKER_UNAVAILABLE"
	}
	if resp == nil || !resp.Success {
		if resp == nil {
			return 0, 0, "INTEGRITY_FAILED"
		}
		return 0, 0, resp.ErrorCode
	}
	if resp.RepositoryId != backup.RepositoryID || resp.SnapshotId != run.SnapshotID || resp.FileCount <= 0 || resp.TotalBytes < 0 {
		return 0, 0, "INTEGRITY_FAILED"
	}
	return resp.FileCount, resp.TotalBytes, ""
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
	if run.State != "pending" && run.State != "validating" && run.State != "restoring" && run.State != "trial_starting" {
		return ErrRestoreRunNotCancelable
	}
	now := time.Now().UTC()
	s.mu.Lock()
	cancel := s.cancels[runID]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&run).Where("state IN ?", []string{"pending", "validating", "restoring", "trial_starting"}).Updates(map[string]any{"state": "cancelled", "error_code": "CANCELLED", "finished_at": &now}).Error; err != nil {
			return err
		}
		return tx.Model(&model.Task{}).Where("task_id = ?", run.TaskID).Updates(map[string]any{"state": model.TaskStateCanceled, "error": "CANCELLED"}).Error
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
