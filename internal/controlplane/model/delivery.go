package model

import "time"

// DeliveryBatchState 交付批次状态。
type DeliveryBatchState string

const (
	DeliveryBatchPending          DeliveryBatchState = "pending"
	DeliveryBatchAwaitingApproval DeliveryBatchState = "awaiting_approval"
	DeliveryBatchApproved         DeliveryBatchState = "approved"
	DeliveryBatchPreparing        DeliveryBatchState = "preparing"
	DeliveryBatchApplying         DeliveryBatchState = "applying"
	DeliveryBatchPaused           DeliveryBatchState = "paused"
	DeliveryBatchSucceeded        DeliveryBatchState = "succeeded"
	DeliveryBatchFailed           DeliveryBatchState = "failed"
	DeliveryBatchCancelled        DeliveryBatchState = "cancelled"
)

// DeliveryTargetState 交付目标状态。
type DeliveryTargetState string

const (
	DeliveryTargetStatePending    DeliveryTargetState = "pending"
	DeliveryTargetStatePrepared   DeliveryTargetState = "prepared"
	DeliveryTargetStateApplied    DeliveryTargetState = "applied"
	DeliveryTargetStateReadbackOK DeliveryTargetState = "readback_ok"
	DeliveryTargetStateActivated  DeliveryTargetState = "activated"
	DeliveryTargetStateFailed     DeliveryTargetState = "failed"
	DeliveryTargetStateSkipped    DeliveryTargetState = "skipped"
)

// DeliveryStepState 目标步骤状态。
type DeliveryStepState string

const (
	DeliveryStepPending   DeliveryStepState = "pending"
	DeliveryStepRunning   DeliveryStepState = "running"
	DeliveryStepSucceeded DeliveryStepState = "succeeded"
	DeliveryStepFailed    DeliveryStepState = "failed"
	DeliveryStepSkipped   DeliveryStepState = "skipped"
)

// DeliveryBatch 记录一次不可变输入绑定的 GitOps 交付批次。
type DeliveryBatch struct {
	Verification   *DeliveryVerification `gorm:"type:text;serializer:json" json:"verification,omitempty"`
	JarLockID      string                `gorm:"size:64" json:"jarLockId,omitempty"`
	JarLockDigest  string                `gorm:"size:64" json:"jarLockDigest,omitempty"`
	JarPlugin      string                `gorm:"size:128" json:"jarPlugin,omitempty"`
	JarVersion     string                `gorm:"size:128" json:"jarVersion,omitempty"`
	JarSHA256      string                `gorm:"size:64" json:"jarSha256,omitempty"`
	JarReceipt     string                `gorm:"type:text" json:"jarReceipt,omitempty"`
	JarBaseline    string                `gorm:"type:text" json:"-"`
	ID             uint                  `gorm:"primaryKey" json:"id"`
	UUID           string                `gorm:"type:char(36);uniqueIndex;not null" json:"uuid"`
	ManifestID     string                `gorm:"type:varchar(128);not null;index" json:"manifestId"`
	ManifestDigest string                `gorm:"type:char(64)" json:"manifestDigest,omitempty"`
	PolicyDigest   string                `gorm:"type:char(64)" json:"policyDigest,omitempty"`
	Mode           string                `gorm:"type:varchar(16);not null" json:"mode"`
	State          DeliveryBatchState    `gorm:"type:varchar(24);not null;index" json:"state"`
	IdempotencyKey string                `gorm:"type:varchar(128);uniqueIndex;not null" json:"idempotencyKey"`
	ApprovalID     *uint                 `gorm:"index" json:"approvalId,omitempty"`
	TaskID         string                `gorm:"type:varchar(64);index" json:"taskId,omitempty"`
	PauseReason    string                `gorm:"type:varchar(512)" json:"pauseReason,omitempty"`
	ResumeMode     string                `gorm:"type:varchar(32)" json:"resumeMode,omitempty"`
	CreatedBy      uint                  `gorm:"index" json:"createdBy"`
	CreatedAt      time.Time             `json:"createdAt"`
	UpdatedAt      time.Time             `json:"updatedAt"`
}

func (DeliveryBatch) TableName() string { return "delivery_batches" }

// DeliveryTarget 记录一次交付批次中的实例目标。
type DeliveryTarget struct {
	ServingConfirmed bool                `gorm:"-" json:"servingConfirmed,omitempty"`
	ID               uint                `gorm:"primaryKey" json:"id"`
	BatchID          uint                `gorm:"not null;uniqueIndex:ux_delivery_target_batch_target,priority:1;index:idx_delivery_target_batch" json:"batchId"`
	TargetID         uint                `gorm:"not null;uniqueIndex:ux_delivery_target_batch_target,priority:2;index:idx_delivery_target_batch" json:"targetId"`
	State            DeliveryTargetState `gorm:"type:varchar(24);not null;index" json:"state"`
	CurrentStep      string              `gorm:"type:varchar(32)" json:"currentStep,omitempty"`
	RetryCount       int                 `gorm:"not null;default:0" json:"retryCount"`
	LastError        string              `gorm:"type:varchar(512)" json:"lastError,omitempty"`
	ExpectedDigest   string              `gorm:"type:char(64)" json:"expectedDigest,omitempty"`
	AppliedDigest    string              `gorm:"type:char(64)" json:"appliedDigest,omitempty"`
	CreatedAt        time.Time           `json:"createdAt"`
	UpdatedAt        time.Time           `json:"updatedAt"`
}

func (DeliveryTarget) TableName() string { return "delivery_targets" }

// DeliveryStep 记录目标的预备、应用、读回和生效步骤回执。
type DeliveryStep struct {
	ID         uint              `gorm:"primaryKey" json:"id"`
	TargetID   uint              `gorm:"not null;index:idx_delivery_step_target" json:"targetId"`
	Name       string            `gorm:"type:varchar(32);not null;index:idx_delivery_step_target" json:"name"`
	State      DeliveryStepState `gorm:"type:varchar(24);not null" json:"state"`
	Attempt    int               `gorm:"not null;default:0" json:"attempt"`
	ErrorCode  string            `gorm:"type:varchar(64)" json:"errorCode,omitempty"`
	Error      string            `gorm:"type:varchar(512)" json:"error,omitempty"`
	Receipt    string            `gorm:"type:text" json:"receipt,omitempty"`
	StartedAt  *time.Time        `json:"startedAt,omitempty"`
	FinishedAt *time.Time        `json:"finishedAt,omitempty"`
	CreatedAt  time.Time         `json:"createdAt"`
	UpdatedAt  time.Time         `json:"updatedAt"`
}

func (DeliveryStep) TableName() string { return "delivery_steps" }

// DeliveryEvent 是交付过程的追加式事件审计。
type DeliveryEvent struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	BatchID   uint      `gorm:"not null;index" json:"batchId"`
	TargetID  *uint     `gorm:"index" json:"targetId,omitempty"`
	Kind      string    `gorm:"type:varchar(48);not null;index" json:"kind"`
	Payload   string    `gorm:"type:text" json:"payload,omitempty"`
	CreatedBy uint      `gorm:"index" json:"createdBy"`
	CreatedAt time.Time `json:"createdAt"`
}

func (DeliveryEvent) TableName() string { return "delivery_events" }

// DeliveryReclaimPreview 冻结撤管预览，确认时必须匹配摘要和短期有效期。
type DeliveryReclaimPreview struct {
	ID             uint      `gorm:"primaryKey" json:"id"`
	PreviewID      string    `gorm:"type:char(36);uniqueIndex;not null" json:"previewId"`
	BatchID        uint      `gorm:"not null;index" json:"batchId"`
	ManifestID     string    `gorm:"type:varchar(128);not null" json:"manifestId"`
	TargetID       uint      `gorm:"not null;index" json:"targetId"`
	Path           string    `gorm:"type:varchar(1024);not null" json:"path"`
	ExpectedDigest string    `gorm:"type:char(64);not null" json:"expectedDigest"`
	State          string    `gorm:"type:varchar(16);not null;index" json:"state"`
	ExpiresAt      time.Time `gorm:"not null;index" json:"expiresAt"`
	CreatedBy      uint      `gorm:"index" json:"createdBy"`
	CreatedAt      time.Time `json:"createdAt"`
}

func (DeliveryReclaimPreview) TableName() string { return "delivery_reclaim_previews" }

// DeliveryReclaimRun 记录一次撤管执行及其可逆结果。
type DeliveryReclaimRun struct {
	ID             uint      `gorm:"primaryKey" json:"id"`
	UUID           string    `gorm:"type:char(36);uniqueIndex;not null" json:"uuid"`
	PreviewID      string    `gorm:"type:char(36);index;not null" json:"previewId"`
	IdempotencyKey string    `gorm:"type:varchar(128);uniqueIndex;not null" json:"idempotencyKey"`
	State          string    `gorm:"type:varchar(24);not null;index" json:"state"`
	Error          string    `gorm:"type:varchar(512)" json:"error,omitempty"`
	CreatedBy      uint      `gorm:"index" json:"createdBy"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

func (DeliveryReclaimRun) TableName() string { return "delivery_reclaim_runs" }

// JarReceipt binds the activated process and configuration to the approved artifact.
type JarReceipt struct {
	Runtime       *JarRuntimeEvidence `json:"runtime,omitempty"`
	TargetID      uint                `json:"targetId"`
	Plugin        string              `json:"plugin"`
	Version       string              `json:"version"`
	SHA256        string              `json:"sha256"`
	ConfigDigest  string              `json:"configDigest"`
	Generation    string              `json:"generation"`
	State         string              `json:"state"`
	JarLockID     string              `json:"jarLockId"`
	JarLockDigest string              `json:"jarLockDigest"`
}

// DeliveryVerification 区分历史同内容读回、运行观测和被新版替代。只保存核对事实，不保存配置正文或节点路径。
type DeliveryVerification struct {
	Platform           string     `json:"platform,omitempty"`
	MOTDVerified       bool       `json:"motdVerified,omitempty"`
	EvidenceRestricted bool       `json:"evidenceRestricted,omitempty"`
	Kind               string     `json:"kind"`
	CheckedAt          time.Time  `json:"checkedAt"`
	ManifestDigest     string     `json:"manifestDigest"`
	TargetCount        int        `json:"targetCount"`
	FileCount          int        `json:"fileCount"`
	EvidenceBatches    []uint     `json:"evidenceBatches,omitempty"`
	Generation         string     `json:"generation,omitempty"`
	ProcessStartedAt   *time.Time `json:"processStartedAt,omitempty"`
	ObservedMax        int        `json:"observedMax,omitempty"`
}

// JarRuntimeEvidence 只保存本次探针实测的启用版本。磁盘 SHA 不代表类加载器内存摘要。
type JarRuntimeEvidence struct {
	Platform         string     `json:"platform"`
	Plugin           string     `json:"plugin"`
	Version          string     `json:"version"`
	Enabled          bool       `json:"enabled"`
	CheckedAt        time.Time  `json:"checkedAt"`
	ProcessStartedAt *time.Time `json:"processStartedAt,omitempty"`
	ObservedMax      int32      `json:"observedMax,omitempty"`
	MOTDVerified     bool       `json:"motdVerified,omitempty"`
}

func (e *JarRuntimeEvidence) Matches(plugin, version string) bool {
	if e == nil || !e.Enabled || e.Plugin != plugin || e.Version != version || e.CheckedAt.IsZero() {
		return false
	}
	if e.Platform == "velocity" {
		return e.ProcessStartedAt == nil && e.ObservedMax == 0 && !e.MOTDVerified
	}
	return (e.Platform == "paper" || e.Platform == "folia") && e.ObservedMax > 0 && e.ProcessStartedAt != nil && !e.ProcessStartedAt.IsZero() && e.ProcessStartedAt.Before(e.CheckedAt)
}
