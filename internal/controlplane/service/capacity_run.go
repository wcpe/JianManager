package service

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// ErrCapacityRunNotFound 表示容量运行不存在。
var ErrCapacityRunNotFound = errors.New("容量运行不存在")

// ErrCapacityRunTerminal 表示终态运行不能取消。
var ErrCapacityRunTerminal = errors.New("容量运行已结束")

// ErrCapacityRunInvalid 表示容量运行请求无效。
var ErrCapacityRunInvalid = errors.New("容量运行请求无效")

// ErrCapacityBudgetExceeded 表示容量运行超过显式资源预算。
var ErrCapacityBudgetExceeded = errors.New("容量预算超限")

// CapacityDimension 明确报告数据来源维度。
type CapacityDimension string

const (
	CapacityDimensionLogical CapacityDimension = "logical"
	CapacityDimensionReal    CapacityDimension = "real"
)

// CreateCapacityRunRequest 是逻辑容量运行创建请求。
type CreateCapacityRunRequest struct {
	LogicalInstances int            `json:"logicalInstances" binding:"required"`
	Scenario         string         `json:"scenario" binding:"required"`
	Parameters       map[string]any `json:"parameters"`
}

// CapacityBudget 是逻辑容量运行的显式资源上限。0 表示不限制。
type CapacityBudget struct {
	MaxMemoryBytes       uint64 `json:"maxMemoryBytes,omitempty"`
	MaxQueries           int64  `json:"maxQueries,omitempty"`
	MaxTransferBytes     int64  `json:"maxTransferBytes,omitempty"`
	MaxQueueLength       int    `json:"maxQueueLength,omitempty"`
	MaxWorkerConcurrency int    `json:"maxWorkerConcurrency,omitempty"`
}

// CapacityFixtureItem 是可重复的逻辑实例夹具条目，不表示真实游戏进程。
type CapacityFixtureItem struct {
	Index        int    `json:"index"`
	InstanceKey  string `json:"instanceKey"`
	BaselineID   string `json:"baselineId,omitempty"`
	OverlayCount int    `json:"overlayCount"`
	Drift        bool   `json:"drift"`
	ConfigBytes  int64  `json:"configBytes"`
}

// CapacityBatch 是 P6 分批交付的逻辑批次清单。
type CapacityBatch struct {
	BatchNo   int                   `json:"batchNo"`
	Items     []CapacityFixtureItem `json:"items"`
	State     string                `json:"state"`
	Succeeded int                   `json:"succeeded"`
	Failed    int                   `json:"failed"`
	Errors    []CapacityBatchError  `json:"errors,omitempty"`
}

// CapacityBatchError 保留单实例失败边界，失败不会污染同批其他实例。
type CapacityBatchError struct {
	Index  int    `json:"index"`
	Reason string `json:"reason"`
}

// CapacityManifest 是配置预览和 P6 分批交付共用的不可变逻辑清单。
type CapacityManifest struct {
	Revision         string                `json:"revision"`
	Dimension        string                `json:"dimension"`
	LogicalInstances int                   `json:"logicalInstances"`
	Items            []CapacityFixtureItem `json:"items"`
	Batches          []CapacityBatch       `json:"batches"`
	QueryCount       int64                 `json:"queryCount"`
	TransferBytes    int64                 `json:"transferBytes"`
	PeakMemoryBytes  uint64                `json:"peakMemoryBytes"`
	CacheHit         bool                  `json:"cacheHit"`
	CacheReason      string                `json:"cacheReason,omitempty"`
	Budget           CapacityBudget        `json:"budget"`
}

// CapacityRealObservation 只读记录真实 Worker 观测，不创建或伪造游戏进程。
type CapacityRealObservation struct {
	Available   bool      `json:"available"`
	Reason      string    `json:"reason,omitempty"`
	WorkerIDs   []string  `json:"workerIds,omitempty"`
	WorkerCount int       `json:"workerCount"`
	Connected   int       `json:"connected"`
	ObservedAt  time.Time `json:"observedAt"`
	Source      string    `json:"source"`
}

// CapacityRunListQuery 是容量运行列表筛选参数。
type CapacityRunListQuery struct {
	State    string
	Page     int
	PageSize int
}

// CapacityRunListResult 是容量运行列表响应。
type CapacityRunListResult struct {
	Items []model.CapacityRun `json:"items"`
	Total int64               `json:"total"`
}

// CapacityPercentiles 是一组 p50/p95/p99 指标。
type CapacityPercentiles struct {
	P50 float64 `json:"p50"`
	P95 float64 `json:"p95"`
	P99 float64 `json:"p99"`
}

// CapacityMetrics 是逻辑容量指标响应。
type CapacityMetrics struct {
	RunID              string                       `json:"runId"`
	Dimension          string                       `json:"dimension"`
	Preview            CapacityPercentiles          `json:"preview"`
	Batch              CapacityPercentiles          `json:"batch"`
	Throughput         CapacityPercentiles          `json:"throughput"`
	Recovery           CapacityPercentiles          `json:"recovery"`
	PeakMemory         uint64                       `json:"peakMemoryBytes"`
	QueryCount         int64                        `json:"queryCount"`
	TransferBytes      int64                        `json:"transferBytes"`
	WorkerConcurrency  int                          `json:"workerConcurrency"`
	QueueLength        int                          `json:"queueLength"`
	RecoveryDurationMS float64                      `json:"recoveryDurationMs"`
	ErrorCount         int                          `json:"errorCount"`
	BudgetExceeded     bool                         `json:"budgetExceeded"`
	RealObservation    *CapacityRealObservation     `json:"realObservation,omitempty"`
	Samples            []model.CapacityMetricSample `json:"samples,omitempty"`
}

// CapacityReport 是容量运行报告，明确标注逻辑维度，避免冒充真实 Worker 验收。
type CapacityReport struct {
	Run        model.CapacityRun        `json:"run"`
	Metrics    CapacityMetrics          `json:"metrics"`
	Manifest   *CapacityManifest        `json:"manifest,omitempty"`
	Real       *CapacityRealObservation `json:"realObservation,omitempty"`
	Notice     string                   `json:"notice"`
	Boundaries []string                 `json:"boundaries"`
}

// CapacityService 实现逻辑实例夹具、并发边界、背压和容量报告。
type capacityExecution struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type CapacityService struct {
	db    *gorm.DB
	tasks *TaskService

	mu     sync.Mutex
	active map[string]*capacityExecution
	idemMu sync.Mutex

	cacheMu       sync.Mutex
	previewCache  map[string]capacityPreviewCacheEntry
	cacheRevision uint64
}

type capacityPreviewCacheEntry struct {
	manifest  CapacityManifest
	expiresAt time.Time
	revision  uint64
}

// NewCapacityService 创建逻辑容量服务。
func NewCapacityService(db *gorm.DB, tasks *TaskService) *CapacityService {
	svc := &CapacityService{db: db, tasks: tasks, active: make(map[string]*capacityExecution), previewCache: make(map[string]capacityPreviewCacheEntry)}
	if tasks != nil {
		// 任务中心已校验任务归属，仍由容量服务统一终止执行，避免只更改任务外观。
		tasks.cancelCapacity = func(taskID string) error {
			var run model.CapacityRun
			if err := db.Where("task_id=?", taskID).Take(&run).Error; err != nil {
				return ErrTaskNotFound
			}
			_, err := svc.Cancel(run.RunID, "用户取消")
			if errors.Is(err, ErrCapacityRunTerminal) {
				return ErrTaskAlreadyTerminal
			}
			return err
		}
	}
	return svc
}

// Create 创建容量运行；相同参数幂等复用现有运行。
func (s *CapacityService) Create(req CreateCapacityRunRequest, createdBy uint) (*model.CapacityRun, bool, error) {
	if s == nil || s.db == nil || req.LogicalInstances < 1 || req.LogicalInstances > 10000 || strings.TrimSpace(req.Scenario) == "" {
		return nil, false, ErrCapacityRunInvalid
	}
	if req.Parameters == nil {
		req.Parameters = map[string]any{}
	}
	parameters, err := json.Marshal(req.Parameters)
	if err != nil {
		return nil, false, fmt.Errorf("序列化容量参数失败: %w", err)
	}
	idem := capacityIdempotencyKey(req.LogicalInstances, req.Scenario, req.Parameters)
	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	var existing model.CapacityRun
	if err := s.db.Where("idem_key = ?", idem).First(&existing).Error; err == nil {
		return &existing, true, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}
	run := &model.CapacityRun{
		RunID: uuid.New().String(), TaskID: uuid.New().String(), IdemKey: idem,
		Scenario: strings.TrimSpace(req.Scenario), LogicalInstances: req.LogicalInstances,
		Dimension: string(CapacityDimensionLogical), Parameters: string(parameters), BaselineID: stringParameter(req.Parameters, "baselineId"),
		State: model.CapacityRunPending, Total: req.LogicalInstances,
	}
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(run).Error; err != nil {
			return err
		}
		if s.tasks != nil {
			_, err := NewTaskService(tx).CreateTask(run.TaskID, 0, model.TaskKindCapacityRun, "GitOps 逻辑容量基线", fmt.Sprintf("runId=%s instances=%d", run.RunID, run.LogicalInstances), createdBy)
			return err
		}
		return nil
	}); err != nil {
		var raced model.CapacityRun
		if s.db.Where("idem_key = ?", idem).First(&raced).Error == nil {
			return &raced, true, nil
		}
		return nil, false, err
	}
	go s.execute(run.ID)
	return run, false, nil
}

// Resume 从上次运行的成功实例集合继续逻辑容量夹具。
func (s *CapacityService) Resume(runID string, createdBy uint) (*model.CapacityRun, bool, error) {
	previous, err := s.Get(runID)
	if err != nil {
		return nil, false, err
	}
	if previous.State == model.CapacityRunCancelled {
		s.waitForCapacity(previous.RunID, false)
	}
	if !previous.State.IsTerminal() {
		return previous, true, nil
	}
	var params map[string]any
	if err := json.Unmarshal([]byte(previous.Parameters), &params); err != nil {
		params = map[string]any{}
	}
	params["resumeRunId"] = previous.RunID
	return s.Create(CreateCapacityRunRequest{LogicalInstances: previous.LogicalInstances, Scenario: previous.Scenario, Parameters: params}, createdBy)
}

func capacityIdempotencyKey(instances int, scenario string, params map[string]any) string {
	canonical, _ := json.Marshal(params)
	// encoding/json 对 map 的键排序是确定的，足以作为本地幂等摘要。
	h := fmt.Sprintf("%d|%s|%s", instances, strings.TrimSpace(scenario), canonical)
	return fmt.Sprintf("%x", sha256Bytes(h))
}

func sha256Bytes(value string) []byte {
	sum := sha256.Sum256([]byte(value))
	return sum[:]
}

func stringParameter(params map[string]any, key string) string {
	if value, ok := params[key].(string); ok {
		return strings.TrimSpace(value)
	}
	return ""
}

func (s *CapacityService) execute(id uint) {
	var run model.CapacityRun
	if err := s.db.First(&run, id).Error; err != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var current model.CapacityRun
	if s.db.First(&current, id).Error == nil {
		run = current
	}
	if run.State == model.CapacityRunCancelled {
		return
	}
	s.mu.Lock()
	if s.active[run.RunID] != nil {
		s.mu.Unlock()
		return
	}
	active := &capacityExecution{cancel: cancel, done: make(chan struct{})}
	s.active[run.RunID] = active
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.active, run.RunID)
		close(active.done)
		s.mu.Unlock()
	}()
	now := time.Now().UTC()
	// 没有取得执行权时不能覆盖先到的取消。
	claim := s.db.Model(&run).Where("state=?", model.CapacityRunPending).Updates(map[string]any{"state": model.CapacityRunRunning, "started_at": now})
	if claim.Error != nil || claim.RowsAffected != 1 {
		return
	}
	if s.tasks != nil {
		_ = s.tasks.MarkRunning(run.TaskID)
	}

	var params map[string]any
	_ = json.Unmarshal([]byte(run.Parameters), &params)
	resumeSuccess := make(map[int]bool)
	if resumeID := stringParameter(params, "resumeRunId"); resumeID != "" {
		var previous model.CapacityRun
		if s.db.Where("run_id = ?", resumeID).First(&previous).Error == nil {
			var indexes []int
			if json.Unmarshal([]byte(previous.ResultsJSON), &indexes) == nil {
				for _, index := range indexes {
					resumeSuccess[index] = true
				}
			}
		}
	}
	concurrency := intParameter(params, "concurrency", 8)
	if concurrency < 1 {
		concurrency = 1
	}
	if concurrency > 64 {
		concurrency = 64
	}
	delay := time.Duration(intParameter(params, "delayMs", 0)) * time.Millisecond
	recoveryDelay := time.Duration(intParameter(params, "recoveryDelayMs", 0)) * time.Millisecond
	failEvery := intParameter(params, "failEvery", 0)
	memoryPer := uint64(intParameter(params, "memoryBytesPerInstance", 1024*1024))
	if memoryPer == 0 {
		memoryPer = 1
	}
	queryPer := int64(intParameter(params, "queryBytesPerInstance", 128))
	transferPer := int64(intParameter(params, "transferBytesPerInstance", 256))
	budget := capacityBudgetFromParams(params)
	if budget.MaxWorkerConcurrency > 0 && concurrency > budget.MaxWorkerConcurrency {
		s.recordCapacityBudgetExceeded(&run, concurrency)
		s.finishFailed(&run, fmt.Sprintf("%v: Worker 并发 %d 超过预算 %d", ErrCapacityBudgetExceeded, concurrency, budget.MaxWorkerConcurrency), 0, 0, 1)
		return
	}
	estimatedMemory := uint64(minInt(concurrency, run.LogicalInstances)) * memoryPer
	if (budget.MaxMemoryBytes > 0 && estimatedMemory > budget.MaxMemoryBytes) ||
		(budget.MaxQueries > 0 && int64(run.LogicalInstances) > budget.MaxQueries) ||
		(budget.MaxTransferBytes > 0 && int64(run.LogicalInstances)*transferPer > budget.MaxTransferBytes) {
		s.recordCapacityBudgetExceeded(&run, concurrency)
		s.finishFailed(&run, fmt.Sprintf("%v: 资源预算不足", ErrCapacityBudgetExceeded), 0, 0, 1)
		return
	}

	jobs := make(chan int, capacityMaxInt(concurrency*2, 1))
	var wg sync.WaitGroup
	var succeeded, failed, errorsCount int32
	var queryBytes, transferBytes int64
	var peakMemory, activeMemory atomic.Uint64
	var peakQueue atomic.Int64
	latencies := make([]float64, 0, run.LogicalInstances)
	batchLatencies := make([]float64, 0, run.LogicalInstances)
	recoveryLatencies := make([]float64, 0, run.LogicalInstances)
	completedIndexes := make([]int, 0, run.LogicalInstances)
	var latencyMu sync.Mutex
	var resultMu sync.Mutex
	for worker := 0; worker < concurrency; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range jobs {
				select {
				case <-ctx.Done():
					return
				default:
				}
				started := time.Now()
				current := activeMemory.Add(memoryPer)
				for {
					old := peakMemory.Load()
					if current <= old || peakMemory.CompareAndSwap(old, current) {
						break
					}
				}
				if delay > 0 {
					select {
					case <-ctx.Done():
						activeMemory.Add(^uint64(memoryPer - 1))
						return
					case <-time.After(delay):
					}
				}
				activeMemory.Add(^uint64(memoryPer - 1))
				elapsedMS := float64(time.Since(started).Microseconds()) / 1000
				latencyMu.Lock()
				latencies = append(latencies, elapsedMS)
				batchLatencies = append(batchLatencies, elapsedMS)
				if recoveryDelay > 0 {
					recoveryLatencies = append(recoveryLatencies, float64(recoveryDelay.Microseconds())/1000)
				}
				latencyMu.Unlock()
				atomic.AddInt64(&queryBytes, queryPer)
				atomic.AddInt64(&transferBytes, transferPer)
				if failEvery > 0 && (index+1)%failEvery == 0 {
					atomic.AddInt32(&failed, 1)
					atomic.AddInt32(&errorsCount, 1)
				} else {
					atomic.AddInt32(&succeeded, 1)
					resultMu.Lock()
					completedIndexes = append(completedIndexes, index)
					resultMu.Unlock()
				}
			}
		}()
	}
	for i := 0; i < run.LogicalInstances; i++ {
		if resumeSuccess[i] {
			atomic.AddInt32(&succeeded, 1)
			resultMu.Lock()
			completedIndexes = append(completedIndexes, i)
			resultMu.Unlock()
			continue
		}
		select {
		case <-ctx.Done():
			close(jobs)
			wg.Wait()
			s.persistCapacityResults(&run, completedIndexes)
			s.finishCancelled(&run, int(succeeded), int(failed), int(errorsCount))
			return
		case jobs <- i:
			queued := int64(len(jobs))
			for {
				old := peakQueue.Load()
				if queued <= old || peakQueue.CompareAndSwap(old, queued) {
					break
				}
			}
		}
	}
	close(jobs)
	wg.Wait()
	select {
	case <-ctx.Done():
		s.persistCapacityResults(&run, completedIndexes)
		s.finishCancelled(&run, int(succeeded), int(failed), int(errorsCount))
		return
	default:
	}
	sort.Float64s(latencies)
	sort.Float64s(batchLatencies)
	sort.Float64s(recoveryLatencies)
	metric := model.CapacityMetricSample{CapacityRunID: run.ID, SampledAt: time.Now().UTC(), Dimension: string(CapacityDimensionLogical), PeakMemoryBytes: peakMemory.Load(), QueryCount: queryBytes / maxInt64(queryPer, 1), TransferBytes: transferBytes, ErrorCount: int(errorsCount), WorkerConcurrency: concurrency, QueueLength: int(peakQueue.Load()), BudgetExceeded: false}
	metric.PreviewP50MS, metric.PreviewP95MS, metric.PreviewP99MS = percentileTriple(latencies)
	metric.BatchP50MS, metric.BatchP95MS, metric.BatchP99MS = percentileTriple(batchLatencies)
	metric.RecoveryP50MS, metric.RecoveryP95MS, metric.RecoveryP99MS = percentileTriple(recoveryLatencies)
	if len(recoveryLatencies) > 0 {
		metric.RecoveryDurationMS = recoveryLatencies[len(recoveryLatencies)-1]
	}
	if run.LogicalInstances > 0 {
		throughput := float64(run.LogicalInstances) / math.Max(time.Since(now).Seconds(), 0.001)
		metric.ThroughputP50, metric.ThroughputP95, metric.ThroughputP99 = throughput, throughput, throughput
	}
	if err := s.db.Create(&metric).Error; err != nil {
		s.finishFailed(&run, err.Error(), int(succeeded), int(failed), int(errorsCount))
		return
	}
	s.persistCapacityResults(&run, completedIndexes)
	finished := time.Now().UTC()
	state := model.CapacityRunCompleted
	if failed > 0 {
		state = model.CapacityRunFailed
	}
	result := s.db.Model(&run).Where("state=?", model.CapacityRunRunning).Updates(map[string]any{"state": state, "succeeded": succeeded, "failed": failed, "error_count": errorsCount, "finished_at": finished})
	if result.Error != nil || result.RowsAffected != 1 {
		if result.Error == nil {
			s.finishCancelled(&run, int(succeeded), int(failed), int(errorsCount))
		}
		return
	}
	if s.tasks != nil {
		result, _ := json.Marshal(metric)
		if state == model.CapacityRunCompleted {
			_ = s.tasks.MarkSucceeded(run.TaskID, string(result))
		} else {
			_ = s.tasks.MarkFailed(run.TaskID, fmt.Sprintf("逻辑实例失败: %d", failed))
		}
	}
}

func (s *CapacityService) persistCapacityResults(run *model.CapacityRun, indexes []int) {
	if len(indexes) == 0 {
		return
	}
	sort.Ints(indexes)
	payload, err := json.Marshal(indexes)
	if err != nil {
		return
	}
	_ = s.db.Model(run).Update("results_json", string(payload)).Error
}

// 取消由请求方提交，执行方只能补齐完成数量，不能覆盖原始原因或再次发送终态通知。
func (s *CapacityService) finishCancelled(run *model.CapacityRun, succeeded, failed, errorsCount int) {
	s.db.Model(run).Where("state=?", model.CapacityRunCancelled).Updates(map[string]any{"succeeded": succeeded, "failed": failed, "error_count": errorsCount})
}

func (s *CapacityService) recordCapacityBudgetExceeded(run *model.CapacityRun, concurrency int) {
	if run == nil || s.db == nil {
		return
	}
	_ = s.db.Create(&model.CapacityMetricSample{
		CapacityRunID:     run.ID,
		SampledAt:         time.Now().UTC(),
		Dimension:         string(CapacityDimensionLogical),
		ErrorCount:        1,
		WorkerConcurrency: concurrency,
		BudgetExceeded:    true,
	}).Error
}

func (s *CapacityService) finishFailed(run *model.CapacityRun, reason string, succeeded, failed, errorsCount int) {
	finished := time.Now().UTC()
	res := s.db.Model(run).Where("state=?", model.CapacityRunRunning).Updates(map[string]any{"state": model.CapacityRunFailed, "succeeded": succeeded, "failed": failed, "error_count": errorsCount, "last_error": reason, "finished_at": finished})
	if res.Error != nil || res.RowsAffected != 1 {
		if res.Error == nil {
			s.finishCancelled(run, succeeded, failed, errorsCount)
		}
		return
	}
	if s.tasks != nil {
		_ = s.tasks.MarkFailed(run.TaskID, reason)
	}
}

func (s *CapacityService) Get(runID string) (*model.CapacityRun, error) {
	var run model.CapacityRun
	if err := s.db.Where("run_id = ?", strings.TrimSpace(runID)).First(&run).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCapacityRunNotFound
		}
		return nil, err
	}
	return &run, nil
}

func (s *CapacityService) List(q CapacityRunListQuery) (CapacityRunListResult, error) {
	query := s.db.Model(&model.CapacityRun{})
	if strings.TrimSpace(q.State) != "" {
		query = query.Where("state = ?", q.State)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return CapacityRunListResult{}, err
	}
	page, size := q.Page, q.PageSize
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = 20
	}
	if size > 100 {
		size = 100
	}
	var items []model.CapacityRun
	if err := query.Order("created_at DESC").Offset((page - 1) * size).Limit(size).Find(&items).Error; err != nil {
		return CapacityRunListResult{}, err
	}
	return CapacityRunListResult{Items: items, Total: total}, nil
}

// 取消后续跑必须等执行协程保存已完成索引，不能持有活动表锁或数据库事务等待。
func (s *CapacityService) waitForCapacity(id string, stop bool) {
	s.mu.Lock()
	active := s.active[id]
	s.mu.Unlock()
	if active == nil {
		return
	}
	if stop {
		active.cancel()
	}
	<-active.done
}

func (s *CapacityService) Cancel(runID, reason string) (*model.CapacityRun, error) {
	run, err := s.Get(runID)
	if err != nil {
		return nil, err
	}
	if run.State.IsTerminal() {
		return nil, ErrCapacityRunTerminal
	}
	if strings.TrimSpace(reason) == "" {
		reason = "用户取消"
	}
	// 先持久化取消状态和原因，再通知执行协程。完成和取消只能有一方拿到终态。
	s.mu.Lock()
	idle := s.active[run.RunID] == nil
	s.mu.Unlock()
	var job model.Task
	notify := false
	err = s.db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(run).Where("state IN ?", []model.CapacityRunState{model.CapacityRunPending, model.CapacityRunRunning}).
			Updates(map[string]any{"state": model.CapacityRunCancelled, "cancel_reason": reason, "finished_at": time.Now().UTC()})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrCapacityRunTerminal
		}
		if s.tasks == nil {
			return nil
		}
		if e := tx.Where("task_id=?", run.TaskID).Take(&job).Error; e != nil {
			if idle && errors.Is(e, gorm.ErrRecordNotFound) {
				return nil
			}
			return e
		}
		if job.Kind != model.TaskKindCapacityRun {
			return ErrTaskNotFound
		}
		if idle && job.State == model.TaskStateCanceled {
			return nil
		}
		changed := tx.Model(&job).Where("state IN ?", []model.TaskState{model.TaskStatePending, model.TaskStateRunning}).Updates(map[string]any{"state": model.TaskStateCanceled, "cancel_requested": true})
		if changed.Error != nil {
			return changed.Error
		}
		if changed.RowsAffected != 1 {
			return ErrTaskAlreadyTerminal
		}
		notify = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.waitForCapacity(run.RunID, true)
	if notify {
		s.tasks.finalizeTerminal(&job)
	}
	return s.Get(runID)
}

// Metrics 返回逻辑维度聚合指标。
func (s *CapacityService) Metrics(runID string) (CapacityMetrics, error) {
	run, err := s.Get(runID)
	if err != nil {
		return CapacityMetrics{}, err
	}
	var samples []model.CapacityMetricSample
	if err := s.db.Where("capacity_run_id = ?", run.ID).Order("sampled_at ASC").Find(&samples).Error; err != nil {
		return CapacityMetrics{}, err
	}
	dimension := CapacityDimension(run.Dimension)
	if dimension == "" {
		dimension = CapacityDimensionLogical
	}
	var out CapacityMetrics
	out.RunID, out.Dimension, out.Samples = run.RunID, string(dimension), samples
	if run.RealObservationJSON != "" {
		var observation CapacityRealObservation
		if json.Unmarshal([]byte(run.RealObservationJSON), &observation) == nil {
			out.RealObservation = &observation
		}
	}
	if len(samples) == 0 {
		return out, nil
	}
	last := samples[len(samples)-1]
	out.Preview = CapacityPercentiles{last.PreviewP50MS, last.PreviewP95MS, last.PreviewP99MS}
	out.Batch = CapacityPercentiles{last.BatchP50MS, last.BatchP95MS, last.BatchP99MS}
	out.Throughput = CapacityPercentiles{last.ThroughputP50, last.ThroughputP95, last.ThroughputP99}
	out.Recovery = CapacityPercentiles{last.RecoveryP50MS, last.RecoveryP95MS, last.RecoveryP99MS}
	out.PeakMemory, out.QueryCount, out.TransferBytes, out.ErrorCount = last.PeakMemoryBytes, last.QueryCount, last.TransferBytes, last.ErrorCount
	out.WorkerConcurrency, out.QueueLength, out.RecoveryDurationMS, out.BudgetExceeded = last.WorkerConcurrency, last.QueueLength, last.RecoveryDurationMS, last.BudgetExceeded
	return out, nil
}

// Report 返回逻辑容量报告。
func (s *CapacityService) Report(runID string) (*CapacityReport, error) {
	run, err := s.Get(runID)
	if err != nil {
		return nil, err
	}
	metrics, err := s.Metrics(runID)
	if err != nil {
		return nil, err
	}
	var manifest *CapacityManifest
	if m, manifestErr := s.ManifestFromRun(run); manifestErr == nil {
		manifest = m
	}
	var real *CapacityRealObservation
	if run.RealObservationJSON != "" {
		var observation CapacityRealObservation
		if json.Unmarshal([]byte(run.RealObservationJSON), &observation) == nil {
			real = &observation
		}
	}
	boundaries := []string{"logical 维度仅表示控制面夹具，不代表真实 Worker 或游戏进程"}
	if real == nil {
		boundaries = append(boundaries, "real 维度未提供只读观测，不能推导真实容量")
	} else {
		boundaries = append(boundaries, "real 维度仅来自外部只读观测，容量服务不会创建或模拟游戏进程")
	}
	return &CapacityReport{Run: *run, Metrics: metrics, Manifest: manifest, Real: real, Notice: "本报告明确区分 logical 与 real；逻辑实例容量基线不代表真实 Worker 或游戏进程验收。", Boundaries: boundaries}, nil
}

// ReportCSV 导出有界摘要 CSV。
func (s *CapacityService) ReportCSV(runID string) ([]byte, error) {
	rep, err := s.Report(runID)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	b.WriteString("\ufeff")
	w := csv.NewWriter(&b)
	_ = w.Write([]string{"runId", "state", "dimension", "logicalInstances", "previewP50Ms", "previewP95Ms", "previewP99Ms", "batchP50Ms", "batchP95Ms", "batchP99Ms", "throughputP50", "throughputP95", "throughputP99", "recoveryP50Ms", "recoveryP95Ms", "recoveryP99Ms", "peakMemoryBytes", "queryCount", "workerConcurrency", "queueLength", "transferBytes", "recoveryDurationMs", "errorCount", "budgetExceeded"})
	_ = w.Write([]string{rep.Run.RunID, string(rep.Run.State), string(rep.Metrics.Dimension), strconv.Itoa(rep.Run.LogicalInstances), fmt.Sprintf("%.3f", rep.Metrics.Preview.P50), fmt.Sprintf("%.3f", rep.Metrics.Preview.P95), fmt.Sprintf("%.3f", rep.Metrics.Preview.P99), fmt.Sprintf("%.3f", rep.Metrics.Batch.P50), fmt.Sprintf("%.3f", rep.Metrics.Batch.P95), fmt.Sprintf("%.3f", rep.Metrics.Batch.P99), fmt.Sprintf("%.3f", rep.Metrics.Throughput.P50), fmt.Sprintf("%.3f", rep.Metrics.Throughput.P95), fmt.Sprintf("%.3f", rep.Metrics.Throughput.P99), fmt.Sprintf("%.3f", rep.Metrics.Recovery.P50), fmt.Sprintf("%.3f", rep.Metrics.Recovery.P95), fmt.Sprintf("%.3f", rep.Metrics.Recovery.P99), strconv.FormatUint(rep.Metrics.PeakMemory, 10), strconv.FormatInt(rep.Metrics.QueryCount, 10), strconv.Itoa(rep.Metrics.WorkerConcurrency), strconv.Itoa(rep.Metrics.QueueLength), strconv.FormatInt(rep.Metrics.TransferBytes, 10), fmt.Sprintf("%.3f", rep.Metrics.RecoveryDurationMS), strconv.Itoa(rep.Metrics.ErrorCount), strconv.FormatBool(rep.Metrics.BudgetExceeded)})
	w.Flush()
	return []byte(b.String()), w.Error()
}

// Preview 生成可重复的 120 实例以内逻辑配置预览，并使用带修订的有界缓存。
func (s *CapacityService) Preview(req CreateCapacityRunRequest) (*CapacityManifest, error) {
	if s == nil || req.LogicalInstances < 1 || req.LogicalInstances > 10000 || strings.TrimSpace(req.Scenario) == "" {
		return nil, ErrCapacityRunInvalid
	}
	if req.Parameters == nil {
		req.Parameters = map[string]any{}
	}
	keyBytes, _ := json.Marshal(req.Parameters)
	key := fmt.Sprintf("%d|%s|%s", req.LogicalInstances, strings.TrimSpace(req.Scenario), keyBytes)
	now := time.Now().UTC()
	s.cacheMu.Lock()
	if entry, ok := s.previewCache[key]; ok && entry.revision == s.cacheRevision && now.Before(entry.expiresAt) && !boolParameter(req.Parameters, "forceCacheMiss", false) {
		copy := entry.manifest
		copy.CacheHit = true
		copy.CacheReason = "revision_match"
		s.cacheMu.Unlock()
		return &copy, nil
	}
	revision := s.cacheRevision
	s.cacheMu.Unlock()

	manifest := buildCapacityManifest(req, revision)
	manifest.CacheHit = false
	manifest.CacheReason = "miss"
	ttl := time.Duration(intParameter(req.Parameters, "cacheTTLSeconds", 60)) * time.Second
	if ttl <= 0 {
		ttl = time.Minute
	}
	s.cacheMu.Lock()
	s.previewCache[key] = capacityPreviewCacheEntry{manifest: manifest, expiresAt: now.Add(ttl), revision: revision}
	s.cacheMu.Unlock()
	return &manifest, nil
}

// GenerateManifest 是 Preview 的语义别名，供批量清单调用方复用。
func (s *CapacityService) GenerateManifest(req CreateCapacityRunRequest) (*CapacityManifest, error) {
	return s.Preview(req)
}

// ManifestFromRun 返回运行参数对应的冻结逻辑清单。
func (s *CapacityService) ManifestFromRun(run *model.CapacityRun) (*CapacityManifest, error) {
	if run == nil {
		return nil, ErrCapacityRunNotFound
	}
	var params map[string]any
	if err := json.Unmarshal([]byte(run.Parameters), &params); err != nil {
		params = map[string]any{}
	}
	manifest, err := s.Preview(CreateCapacityRunRequest{LogicalInstances: run.LogicalInstances, Scenario: run.Scenario, Parameters: params})
	if err != nil {
		return nil, err
	}
	manifest.Dimension = run.Dimension
	if manifest.Dimension == "" {
		manifest.Dimension = string(CapacityDimensionLogical)
	}
	return manifest, nil
}

// InvalidateCache 使所有预览缓存失效，revision 递增并返回可审计原因。
func (s *CapacityService) InvalidateCache(reason string) map[string]any {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	s.cacheRevision++
	s.previewCache = make(map[string]capacityPreviewCacheEntry)
	if strings.TrimSpace(reason) == "" {
		reason = "manual"
	}
	return map[string]any{"revision": s.cacheRevision, "invalidated": true, "reason": reason, "dimension": string(CapacityDimensionLogical)}
}

// RecordRealObservation 仅记录外部真实 Worker 的只读观测，不创建进程、不写入游戏状态。
func (s *CapacityService) RecordRealObservation(runID string, observation CapacityRealObservation) (*model.CapacityRun, error) {
	run, err := s.Get(runID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(observation.Source) == "" {
		return nil, ErrCapacityRunInvalid
	}
	if observation.ObservedAt.IsZero() {
		observation.ObservedAt = time.Now().UTC()
	}
	payload, err := json.Marshal(observation)
	if err != nil {
		return nil, err
	}
	if err := s.db.Model(run).Updates(map[string]any{"real_observation_json": string(payload), "dimension": string(CapacityDimensionReal)}).Error; err != nil {
		return nil, err
	}
	return s.Get(runID)
}

func capacityBudgetFromParams(params map[string]any) CapacityBudget {
	return CapacityBudget{MaxMemoryBytes: uint64(capacityMaxInt(intParameter(params, "maxMemoryBytes", 0), 0)), MaxQueries: int64(capacityMaxInt(intParameter(params, "maxQueries", 0), 0)), MaxTransferBytes: int64(capacityMaxInt(intParameter(params, "maxTransferBytes", 0), 0)), MaxQueueLength: capacityMaxInt(intParameter(params, "maxQueueLength", 0), 0), MaxWorkerConcurrency: capacityMaxInt(intParameter(params, "maxWorkerConcurrency", 0), 0)}
}

func buildCapacityManifest(req CreateCapacityRunRequest, revision uint64) CapacityManifest {
	params := req.Parameters
	batchSize := intParameter(params, "batchSize", 20)
	if batchSize < 1 {
		batchSize = 1
	}
	if batchSize > req.LogicalInstances {
		batchSize = req.LogicalInstances
	}
	configBytes := intParameter(params, "configBytesPerInstance", 1024)
	if configBytes < 1 {
		configBytes = 1
	}
	queryPer := intParameter(params, "queryBytesPerInstance", 128)
	transferPer := intParameter(params, "transferBytesPerInstance", 256)
	items := make([]CapacityFixtureItem, 0, req.LogicalInstances)
	batches := make([]CapacityBatch, 0, (req.LogicalInstances+batchSize-1)/batchSize)
	for i := 0; i < req.LogicalInstances; i++ {
		item := CapacityFixtureItem{Index: i, InstanceKey: fmt.Sprintf("logical-%03d", i+1), BaselineID: stringParameter(params, "baselineId"), OverlayCount: i % 3, Drift: i%11 == 0, ConfigBytes: int64(configBytes + (i%5)*64)}
		items = append(items, item)
	}
	for start, no := 0, 1; start < len(items); start, no = start+batchSize, no+1 {
		end := start + batchSize
		if end > len(items) {
			end = len(items)
		}
		batches = append(batches, CapacityBatch{BatchNo: no, Items: append([]CapacityFixtureItem(nil), items[start:end]...), State: "planned"})
	}
	var sum int64
	for _, item := range items {
		sum += item.ConfigBytes
	}
	return CapacityManifest{Revision: fmt.Sprintf("logical-%d", revision), Dimension: string(CapacityDimensionLogical), LogicalInstances: req.LogicalInstances, Items: items, Batches: batches, QueryCount: int64(req.LogicalInstances * queryPer), TransferBytes: int64(req.LogicalInstances * transferPer), PeakMemoryBytes: uint64(req.LogicalInstances * capacityMaxInt(configBytes, 1)), Budget: capacityBudgetFromParams(params), CacheReason: "generated"}
}

func boolParameter(params map[string]any, key string, fallback bool) bool {
	v, ok := params[key]
	if !ok {
		return fallback
	}
	b, ok := v.(bool)
	if !ok {
		return fallback
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
func capacityMaxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func intParameter(params map[string]any, key string, fallback int) int {
	v, ok := params[key]
	if !ok {
		return fallback
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	}
	return fallback
}

func percentileTriple(values []float64) (float64, float64, float64) {
	if len(values) == 0 {
		return 0, 0, 0
	}
	pick := func(p float64) float64 {
		idx := int(math.Ceil(p*float64(len(values)))) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(values) {
			idx = len(values) - 1
		}
		return values[idx]
	}
	return pick(.50), pick(.95), pick(.99)
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
