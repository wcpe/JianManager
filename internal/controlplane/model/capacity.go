package model

import "time"

// CapacityRunState 逻辑容量运行状态。
type CapacityRunState string

const (
	CapacityRunPending   CapacityRunState = "pending"
	CapacityRunRunning   CapacityRunState = "running"
	CapacityRunCompleted CapacityRunState = "completed"
	CapacityRunFailed    CapacityRunState = "failed"
	CapacityRunCancelled CapacityRunState = "cancelled"
)

// IsTerminal 报告容量运行是否已结束。
func (s CapacityRunState) IsTerminal() bool {
	return s == CapacityRunCompleted || s == CapacityRunFailed || s == CapacityRunCancelled
}

// CapacityRun 逻辑实例容量基线运行，不代表真实 Worker 或游戏进程。
type CapacityRun struct {
	ID               uint   `gorm:"primaryKey" json:"-"`
	RunID            string `gorm:"type:char(36);uniqueIndex;not null" json:"id"`
	TaskID           string `gorm:"type:char(36);uniqueIndex;not null" json:"taskId"`
	IdemKey          string `gorm:"type:char(64);uniqueIndex;not null" json:"-"`
	Scenario         string `gorm:"type:varchar(64);not null" json:"scenario"`
	LogicalInstances int    `gorm:"not null" json:"logicalInstances"`
	// Dimension 明确报告是逻辑夹具还是来自真实 Worker 的只读观测。
	Dimension           string           `gorm:"type:varchar(16);not null;default:logical" json:"dimension"`
	Parameters          string           `gorm:"type:longtext;not null" json:"parameters"`
	BaselineID          string           `gorm:"type:varchar(128)" json:"baselineId,omitempty"`
	State               CapacityRunState `gorm:"type:varchar(16);not null;index" json:"state"`
	Total               int              `gorm:"not null;default:0" json:"total"`
	Succeeded           int              `gorm:"not null;default:0" json:"succeeded"`
	Failed              int              `gorm:"not null;default:0" json:"failed"`
	ErrorCount          int              `gorm:"not null;default:0" json:"errorCount"`
	ResultsJSON         string           `gorm:"type:longtext" json:"results,omitempty"`
	RealObservationJSON string           `gorm:"type:longtext" json:"realObservation,omitempty"`
	CancelReason        string           `gorm:"type:varchar(255)" json:"cancelReason,omitempty"`
	LastError           string           `gorm:"type:text" json:"lastError,omitempty"`
	StartedAt           *time.Time       `json:"startedAt,omitempty"`
	FinishedAt          *time.Time       `json:"finishedAt,omitempty"`
	CreatedAt           time.Time        `json:"createdAt"`
	UpdatedAt           time.Time        `json:"updatedAt"`
}

// CapacityMetricSample 是一次逻辑容量运行的聚合指标快照。
type CapacityMetricSample struct {
	ID                 uint      `gorm:"primaryKey" json:"id"`
	CapacityRunID      uint      `gorm:"not null;index" json:"-"`
	SampledAt          time.Time `gorm:"not null;index" json:"sampledAt"`
	Dimension          string    `gorm:"type:varchar(16);not null;index" json:"dimension"`
	PreviewP50MS       float64   `json:"previewP50Ms"`
	PreviewP95MS       float64   `json:"previewP95Ms"`
	PreviewP99MS       float64   `json:"previewP99Ms"`
	ThroughputP50      float64   `json:"throughputP50"`
	ThroughputP95      float64   `json:"throughputP95"`
	ThroughputP99      float64   `json:"throughputP99"`
	RecoveryP50MS      float64   `json:"recoveryP50Ms"`
	RecoveryP95MS      float64   `json:"recoveryP95Ms"`
	RecoveryP99MS      float64   `json:"recoveryP99Ms"`
	PeakMemoryBytes    uint64    `json:"peakMemoryBytes"`
	QueryCount         int64     `json:"queryCount"`
	TransferBytes      int64     `json:"transferBytes"`
	ErrorCount         int       `json:"errorCount"`
	WorkerConcurrency  int       `json:"workerConcurrency"`
	QueueLength        int       `json:"queueLength"`
	RecoveryDurationMS float64   `json:"recoveryDurationMs"`
	BatchP50MS         float64   `json:"batchP50Ms"`
	BatchP95MS         float64   `json:"batchP95Ms"`
	BatchP99MS         float64   `json:"batchP99Ms"`
	BudgetExceeded     bool      `json:"budgetExceeded"`
	CreatedAt          time.Time `json:"createdAt"`
}

// TableName 固定容量运行表名。
func (CapacityRun) TableName() string { return "capacity_runs" }

// TableName 固定容量指标表名。
func (CapacityMetricSample) TableName() string { return "capacity_metric_samples" }
