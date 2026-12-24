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

// CreateCapacityRunRequest 是逻辑容量运行创建请求。
type CreateCapacityRunRequest struct {
	LogicalInstances int            `json:"logicalInstances" binding:"required"`
	Scenario         string         `json:"scenario" binding:"required"`
	Parameters       map[string]any `json:"parameters"`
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
	RunID         string                       `json:"runId"`
	Dimension     string                       `json:"dimension"`
	Preview       CapacityPercentiles          `json:"preview"`
	Throughput    CapacityPercentiles          `json:"throughput"`
	Recovery      CapacityPercentiles          `json:"recovery"`
	PeakMemory    uint64                       `json:"peakMemoryBytes"`
	QueryCount    int64                        `json:"queryCount"`
	TransferBytes int64                        `json:"transferBytes"`
	ErrorCount    int                          `json:"errorCount"`
	Samples       []model.CapacityMetricSample `json:"samples,omitempty"`
}

// CapacityReport 是容量运行报告，明确标注逻辑维度，避免冒充真实 Worker 验收。
type CapacityReport struct {
	Run     model.CapacityRun `json:"run"`
	Metrics CapacityMetrics   `json:"metrics"`
	Notice  string            `json:"notice"`
}

// CapacityService 实现逻辑实例夹具、并发边界、背压和容量报告。
type CapacityService struct {
	db    *gorm.DB
	tasks *TaskService

	mu     sync.Mutex
	active map[string]context.CancelFunc
	idemMu sync.Mutex
}

// NewCapacityService 创建逻辑容量服务。
func NewCapacityService(db *gorm.DB, tasks *TaskService) *CapacityService {
	return &CapacityService{db: db, tasks: tasks, active: make(map[string]context.CancelFunc)}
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
		Parameters: string(parameters), BaselineID: stringParameter(req.Parameters, "baselineId"),
		State: model.CapacityRunPending, Total: req.LogicalInstances,
	}
	if err := s.db.Create(run).Error; err != nil {
		var raced model.CapacityRun
		if s.db.Where("idem_key = ?", idem).First(&raced).Error == nil {
			return &raced, true, nil
		}
		return nil, false, err
	}
	if s.tasks != nil {
		_, _ = s.tasks.CreateTask(run.TaskID, 0, model.TaskKindCapacityRun, "GitOps 逻辑容量基线", fmt.Sprintf("runId=%s instances=%d", run.RunID, run.LogicalInstances), createdBy)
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
	s.active[run.RunID] = cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.active, run.RunID)
		s.mu.Unlock()
	}()
	now := time.Now().UTC()
	s.db.Model(&run).Updates(map[string]any{"state": model.CapacityRunRunning, "started_at": now})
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
	failEvery := intParameter(params, "failEvery", 0)
	memoryPer := uint64(intParameter(params, "memoryBytesPerInstance", 1024*1024))
	if memoryPer == 0 {
		memoryPer = 1
	}
	queryPer := int64(intParameter(params, "queryBytesPerInstance", 128))
	transferPer := int64(intParameter(params, "transferBytesPerInstance", 256))

	jobs := make(chan int, concurrency*2)
	var wg sync.WaitGroup
	var succeeded, failed, errorsCount int32
	var queryBytes, transferBytes int64
	var peakMemory, activeMemory atomic.Uint64
	latencies := make([]float64, 0, run.LogicalInstances)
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
				latencyMu.Lock()
				latencies = append(latencies, float64(time.Since(started).Microseconds())/1000)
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
			s.finishCancelled(&run, int(succeeded), int(failed), int(errorsCount), run.CancelReason)
			return
		case jobs <- i:
		}
	}
	close(jobs)
	wg.Wait()
	select {
	case <-ctx.Done():
		s.persistCapacityResults(&run, completedIndexes)
		s.finishCancelled(&run, int(succeeded), int(failed), int(errorsCount), run.CancelReason)
		return
	default:
	}
	sort.Float64s(latencies)
	metric := model.CapacityMetricSample{CapacityRunID: run.ID, SampledAt: time.Now().UTC(), Dimension: "logical", PeakMemoryBytes: peakMemory.Load(), QueryCount: queryBytes / maxInt64(queryPer, 1), TransferBytes: transferBytes, ErrorCount: int(errorsCount)}
	metric.PreviewP50MS, metric.PreviewP95MS, metric.PreviewP99MS = percentileTriple(latencies)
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
	s.db.Model(&run).Updates(map[string]any{"state": state, "succeeded": succeeded, "failed": failed, "error_count": errorsCount, "finished_at": finished})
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

func (s *CapacityService) finishCancelled(run *model.CapacityRun, succeeded, failed, errorsCount int, reason string) {
	if strings.TrimSpace(reason) == "" {
		var current model.CapacityRun
		if s.db.Where("run_id = ?", run.RunID).First(&current).Error == nil {
			reason = current.CancelReason
		}
	}
	if strings.TrimSpace(reason) == "" {
		reason = "用户取消"
	}
	finished := time.Now().UTC()
	s.db.Model(run).Updates(map[string]any{"state": model.CapacityRunCancelled, "succeeded": succeeded, "failed": failed, "error_count": errorsCount, "cancel_reason": reason, "finished_at": finished})
	if s.tasks != nil {
		_ = s.tasks.MarkFailed(run.TaskID, reason)
	}
}

func (s *CapacityService) finishFailed(run *model.CapacityRun, reason string, succeeded, failed, errorsCount int) {
	finished := time.Now().UTC()
	s.db.Model(run).Updates(map[string]any{"state": model.CapacityRunFailed, "succeeded": succeeded, "failed": failed, "error_count": errorsCount, "last_error": reason, "finished_at": finished})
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
	if run.State == model.CapacityRunPending {
		finished := time.Now().UTC()
		s.db.Model(run).Updates(map[string]any{"state": model.CapacityRunCancelled, "cancel_reason": reason, "finished_at": finished})
		if s.tasks != nil {
			_ = s.tasks.MarkFailed(run.TaskID, reason)
		}
		return s.Get(runID)
	}
	s.mu.Lock()
	if cancel := s.active[run.RunID]; cancel != nil {
		cancel()
	}
	s.mu.Unlock()
	s.db.Model(run).Updates(map[string]any{"state": model.CapacityRunCancelled, "cancel_reason": reason})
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
	var out CapacityMetrics
	out.RunID, out.Dimension, out.Samples = run.RunID, "logical", samples
	if len(samples) == 0 {
		return out, nil
	}
	last := samples[len(samples)-1]
	out.Preview = CapacityPercentiles{last.PreviewP50MS, last.PreviewP95MS, last.PreviewP99MS}
	out.Throughput = CapacityPercentiles{last.ThroughputP50, last.ThroughputP95, last.ThroughputP99}
	out.Recovery = CapacityPercentiles{last.RecoveryP50MS, last.RecoveryP95MS, last.RecoveryP99MS}
	out.PeakMemory, out.QueryCount, out.TransferBytes, out.ErrorCount = last.PeakMemoryBytes, last.QueryCount, last.TransferBytes, last.ErrorCount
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
	return &CapacityReport{Run: *run, Metrics: metrics, Notice: "本报告仅为逻辑实例容量基线，不代表真实 Worker 或游戏进程验收。"}, nil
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
	_ = w.Write([]string{"runId", "state", "dimension", "logicalInstances", "previewP50Ms", "previewP95Ms", "previewP99Ms", "peakMemoryBytes", "queryCount", "transferBytes", "errorCount"})
	_ = w.Write([]string{rep.Run.RunID, string(rep.Run.State), rep.Metrics.Dimension, strconv.Itoa(rep.Run.LogicalInstances), fmt.Sprintf("%.3f", rep.Metrics.Preview.P50), fmt.Sprintf("%.3f", rep.Metrics.Preview.P95), fmt.Sprintf("%.3f", rep.Metrics.Preview.P99), strconv.FormatUint(rep.Metrics.PeakMemory, 10), strconv.FormatInt(rep.Metrics.QueryCount, 10), strconv.FormatInt(rep.Metrics.TransferBytes, 10), strconv.Itoa(rep.Metrics.ErrorCount)})
	w.Flush()
	return []byte(b.String()), w.Error()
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
