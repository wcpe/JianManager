package model

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// BotStatus Bot 运行时状态（runtime 真源由 Worker/Bot Worker 上报）。
type BotStatus string

const (
	BotStatusPending      BotStatus = "pending"
	BotStatusConnecting   BotStatus = "connecting"
	BotStatusConnected    BotStatus = "connected"
	BotStatusDisconnected BotStatus = "disconnected"
	BotStatusError        BotStatus = "error"
	BotStatusStopped      BotStatus = "stopped"
)

// BotDesiredState 是 CP 对 Bot 的期望状态（desired-state 真源）。
type BotDesiredState string

const (
	BotDesiredRunning BotDesiredState = "running"
	BotDesiredStopped BotDesiredState = "stopped"
)

// BotKind 区分 Bot 的生命周期归属：临时 Bot 与持久 Bot。
//
// 压测结束后可能留下大量已停止或出错的 Bot 记录。
// 按归属清理这些记录时，需要保留日常运维使用的常驻 Bot。
type BotKind string

const (
	// BotKindTemporary 临时 Bot：由压测 Fleet（stress_session / load_batch）创建，
	// 使命是跑完一轮场景，属于可批量回收的对象。
	BotKindTemporary BotKind = "temporary"
	// BotKindPersistent 持久 Bot：独立创建、无 Fleet 归属，供日常运维/验证长期使用。
	BotKindPersistent BotKind = "persistent"
)

// DeriveKind 按 Fleet 归属推导 Bot 种类。
//
// 这是**唯一判据**：有 stress_session_id 或 load_batch_id 即临时。
// 采用派生而非手工标记，是因为归属本身就是平台落的账，手工再标一次必然出现
// 「表里写持久、实际挂在压测会话下」这种自相矛盾的行，清理时按哪个都不对。
func (b *Bot) DeriveKind() BotKind {
	if b == nil {
		return BotKindPersistent
	}
	if b.LoadBatchID != nil || b.StressSessionID != nil {
		return BotKindTemporary
	}
	return BotKindPersistent
}

// SyncKind 把派生的种类写回字段，供落库前调用，保证 kind 列始终与归属一致。
func (b *Bot) SyncKind() {
	if b != nil {
		b.Kind = b.DeriveKind()
	}
}

// Bot 保存机器人配置、期望状态与最近一次运行结果。
type Bot struct {
	ID              uint      `gorm:"primaryKey" json:"id"`
	UUID            string    `gorm:"type:char(36);uniqueIndex;not null" json:"uuid"`
	InstanceID      uint      `gorm:"not null;index" json:"instanceId"`
	StressSessionID *uint     `gorm:"index" json:"stressSessionId,omitempty"`
	ExecutorNodeID  *uint     `gorm:"index;index:idx_bots_executor_generation,priority:1" json:"executorNodeId,omitempty"`
	LoadBatchID     *uint     `gorm:"index" json:"loadBatchId,omitempty"`
	Name            string    `gorm:"type:varchar(128);not null" json:"name"`
	Status          BotStatus `gorm:"type:varchar(32);default:pending" json:"status"`
	// DesiredState 是 CP 对 Bot 的期望运行态（running/stopped），与 runtime Status 分离。
	DesiredState           BotDesiredState `gorm:"type:varchar(16);not null;default:stopped;index" json:"desiredState"`
	WorkerEpoch            string          `gorm:"type:varchar(36);not null;default:''" json:"workerEpoch"`
	WorkerEpochGeneration  int64           `gorm:"not null;default:0" json:"workerEpochGeneration"`
	LastEventSeq           int64           `gorm:"not null;default:0" json:"lastEventSeq"`
	LastSeenAt             *time.Time      `json:"lastSeenAt,omitempty"`
	ConnectedAt            *time.Time      `json:"connectedAt,omitempty"`
	DesiredStateGeneration int64           `gorm:"not null;default:1;index:idx_bots_executor_generation,priority:2" json:"desiredStateGeneration"`
	ConfigHash             string          `gorm:"type:char(64);not null;default:''" json:"configHash"`
	// ReconnectCount 累计成功触发的自动重连次数，服务端恢复后不清零。
	ReconnectCount int    `gorm:"not null;default:0" json:"reconnectCount"`
	CohortKey      string `gorm:"type:varchar(64);not null;default:''" json:"cohortKey"`
	// LastError 最近一次委托 Worker 失败的原因（如 mcbot 未部署、节点未连）。
	// 委托成功即清空；status=error 时前端据此显示可操作指引，杜绝「创建 201 但永远 pending 零反馈」。
	LastError string `gorm:"type:text" json:"lastError,omitempty"`
	// StopError 最近一次停止派发失败原因。它必须与 LastError 分列：原连接/join 失败是排障事实，
	// 停止是否送达 Worker 是另一件事，混写会让已接受的停止被旧错误误判为失败。
	StopError string `gorm:"type:text" json:"stopError,omitempty"`
	// ErrorCode 是 Worker 上报的稳定机器码，供 retry-failed 精确筛选；旧 Worker 可为空。
	ErrorCode string `gorm:"type:varchar(64);not null;default:''" json:"errorCode,omitempty"`
	// CurrentStepID 是 Worker 最近上报的场景步骤；retry-failed 未显式指定 fromStepId 时从它恢复，
	// 避免新 assignment 缺省从第一步重放已经完成的命令。
	CurrentStepID string `gorm:"type:varchar(128);not null;default:''" json:"currentStepId,omitempty"`
	Config        string `gorm:"type:text" json:"config"` // JSON: server, port, auth
	Behavior      string `gorm:"type:varchar(64)" json:"behavior"`
	// Target 是行为目标（follow 的玩家名、patrol/guard 的坐标点等），随行为一起落账并下发。
	Target string `gorm:"type:varchar(256);not null;default:''" json:"target,omitempty"`
	// Kind 区分「临时 Bot」与「持久 Bot」，决定它是否属于可批量回收的对象。
	// 该值是**派生字段**（见 DeriveKind）：不手工维护，随 Fleet 归属变化在落库时同步，
	// 避免出现「同一行有两处真源、清理时按一处判定、列表按另一处展示」的分歧。
	Kind      BotKind        `gorm:"type:varchar(16);not null;default:persistent;index" json:"kind"`
	WorkerID  string         `gorm:"type:varchar(128)" json:"workerId"`
	CreatedAt time.Time      `json:"createdAt"`
	UpdatedAt time.Time      `json:"updatedAt"`
	DeletedAt gorm.DeletedAt `gorm:"index" json:"-"`

	// Instance 表示被测目标实例和权限归属，不代表 Bot 实际执行位置。
	Instance Instance `gorm:"foreignKey:InstanceID" json:"-"`
	// ExecutorNode 是实际运行 Bot Worker 的节点；为空时兼容回退 Instance.NodeID。
	ExecutorNode *Node `gorm:"foreignKey:ExecutorNodeID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"executorNode,omitempty"`
	// LoadBatch 是分布式运行所属批次；删除批次时保留 Bot 并清空关联。
	LoadBatch *BotLoadBatch `gorm:"foreignKey:LoadBatchID;constraint:OnUpdate:CASCADE,OnDelete:SET NULL" json:"-"`
	// StressSession 所属压测会话；删除会话时保留 Bot，并清空关联。
	StressSession *BotStressSession `gorm:"foreignKey:StressSessionID;constraint:OnUpdate:CASCADE,OnDelete:SET NULL" json:"-"`
}

// BeforeCreate 创建前自动生成 UUID，并按 Fleet 归属同步 kind 列。
func (b *Bot) BeforeCreate(tx *gorm.DB) error {
	if b.UUID == "" {
		b.UUID = uuid.New().String()
	}
	// 归属在各创建路径里可能先于本钩子赋值，故在此统一派生，避免各处各写一遍。
	b.SyncKind()
	return nil
}

// BeforeSave 落库前同步 kind：压测会话可能在 Bot 已存在之后才挂上归属
// （先建 Bot 再入批次的路径存在），只在创建时同步会留下 kind 与实际归属不一致的行。
func (b *Bot) BeforeSave(tx *gorm.DB) error {
	b.SyncKind()
	return nil
}

// BotStressSessionStatus 压测会话状态（V1 兼容列；V2 与 run_state 同事务映射）。
type BotStressSessionStatus string

const (
	BotStressSessionPending BotStressSessionStatus = "pending"
	BotStressSessionRunning BotStressSessionStatus = "running"
	BotStressSessionStopped BotStressSessionStatus = "stopped"
	BotStressSessionError   BotStressSessionStatus = "error"
)

// BotLoadRunState 是运行状态机枚举。
type BotLoadRunState string

const (
	BotLoadRunPending      BotLoadRunState = "pending"
	BotLoadRunPreflighting BotLoadRunState = "preflighting"
	BotLoadRunReady        BotLoadRunState = "ready"
	BotLoadRunStarting     BotLoadRunState = "starting"
	BotLoadRunRunning      BotLoadRunState = "running"
	BotLoadRunDegraded     BotLoadRunState = "degraded"
	BotLoadRunStopping     BotLoadRunState = "stopping"
	BotLoadRunCancelling   BotLoadRunState = "cancelling"
	BotLoadRunCompleted    BotLoadRunState = "completed"
	BotLoadRunFailed       BotLoadRunState = "failed"
	BotLoadRunCancelled    BotLoadRunState = "cancelled"
)

// BotLoadVerdict 是运行判定结果。
type BotLoadVerdict string

const (
	BotLoadVerdictPending BotLoadVerdict = "pending"
	BotLoadVerdictPassed  BotLoadVerdict = "passed"
	BotLoadVerdictFailed  BotLoadVerdict = "failed"
	BotLoadVerdictAborted BotLoadVerdict = "aborted"
)

// BotStressSession Bot 压测会话。
type BotStressSession struct {
	ID                   uint                   `gorm:"primaryKey" json:"id"`
	UUID                 string                 `gorm:"type:char(36);uniqueIndex;not null" json:"uuid"`
	InstanceID           uint                   `gorm:"not null;index" json:"instanceId"`
	Name                 string                 `gorm:"type:varchar(128);not null" json:"name"`
	NamePrefix           string                 `gorm:"type:varchar(64);not null" json:"namePrefix"`
	Status               BotStressSessionStatus `gorm:"type:varchar(32);default:pending;index" json:"status"`
	BotCount             int                    `gorm:"not null" json:"botCount"`
	Behavior             string                 `gorm:"type:varchar(64)" json:"behavior"`
	Target               string                 `gorm:"type:varchar(128)" json:"target,omitempty"`
	Config               string                 `gorm:"type:text" json:"config"`
	OrchestrationYAML    string                 `gorm:"type:text" json:"orchestrationYaml,omitempty"`
	OrchestrationSummary string                 `gorm:"type:text" json:"orchestrationSummary,omitempty"`
	ScenarioSnapshot     string                 `gorm:"type:longtext" json:"scenarioSnapshot,omitempty"`
	CommandScheduleSnap  string                 `gorm:"type:longtext" json:"commandScheduleSnapshot,omitempty"`
	AllocationPlan       string                 `gorm:"type:text" json:"allocationPlan,omitempty"`
	SchemaVersion        int                    `gorm:"type:smallint;not null;default:1;index" json:"schemaVersion"`
	// V2 专属列：schemaVersion=1 历史行允许 null，schemaVersion=2 由 service 强制完整。
	TemplateID   *uint            `gorm:"index" json:"templateId,omitempty"`
	LoadProfile  string           `gorm:"type:longtext" json:"loadProfile,omitempty"`
	Thresholds   string           `gorm:"type:longtext" json:"thresholds,omitempty"`
	RunState     *BotLoadRunState `gorm:"type:varchar(32);index" json:"runState,omitempty"`
	CurrentStage *int             `json:"currentStage,omitempty"`
	Verdict      *BotLoadVerdict  `gorm:"type:varchar(16);index" json:"verdict,omitempty"`
	// VerdictReasons 保存最近一次判定的稳定理由列表（JSON 数组），与 verdict 同事务写入。
	VerdictReasons string         `gorm:"type:longtext" json:"verdictReasons,omitempty"`
	MaxStableBots  *int           `json:"maxStableBots,omitempty"`
	FailureSummary string         `gorm:"type:longtext" json:"failureSummary,omitempty"`
	ReportSummary  string         `gorm:"type:longtext" json:"reportSummary,omitempty"`
	Succeeded      int            `gorm:"default:0" json:"succeeded"`
	Failed         int            `gorm:"default:0" json:"failed"`
	LastError      string         `gorm:"type:text" json:"lastError,omitempty"`
	StartedAt      *time.Time     `json:"startedAt,omitempty"`
	EndedAt        *time.Time     `json:"endedAt,omitempty"`
	CreatedAt      time.Time      `json:"createdAt"`
	UpdatedAt      time.Time      `json:"updatedAt"`
	DeletedAt      gorm.DeletedAt `gorm:"index" json:"-"`

	Instance Instance         `gorm:"foreignKey:InstanceID" json:"instance,omitempty"`
	Template *BotLoadTemplate `gorm:"foreignKey:TemplateID;constraint:OnUpdate:CASCADE,OnDelete:SET NULL" json:"-"`
}

// BeforeCreate 创建前自动生成 UUID。
func (s *BotStressSession) BeforeCreate(tx *gorm.DB) error {
	if s.UUID == "" {
		s.UUID = uuid.New().String()
	}
	return nil
}

// BotLoadBatchState 分布式 Bot 批次状态。
type BotLoadBatchState string

const (
	BotLoadBatchPlanned     BotLoadBatchState = "planned"
	BotLoadBatchDispatching BotLoadBatchState = "dispatching"
	BotLoadBatchRunning     BotLoadBatchState = "running"
	BotLoadBatchStopped     BotLoadBatchState = "stopped"
	BotLoadBatchFailed      BotLoadBatchState = "failed"
)

// BotLoadBatch 记录一次压测运行在单个执行节点上的确定性分片。
type BotLoadBatch struct {
	ID                uint              `gorm:"primaryKey" json:"id"`
	UUID              string            `gorm:"type:char(36);uniqueIndex;not null" json:"uuid"`
	StressSessionID   uint              `gorm:"not null;index;uniqueIndex:uniq_bot_load_batch_ordinal" json:"stressSessionId"`
	ExecutorNodeID    uint              `gorm:"not null;index" json:"executorNodeId"`
	Ordinal           int               `gorm:"not null;uniqueIndex:uniq_bot_load_batch_ordinal" json:"ordinal"`
	PlannedCount      int               `gorm:"not null" json:"plannedCount"`
	AcceptedCount     int               `gorm:"default:0" json:"acceptedCount"`
	ConnectedCount    int               `gorm:"default:0" json:"connectedCount"`
	FailedCount       int               `gorm:"default:0" json:"failedCount"`
	State             BotLoadBatchState `gorm:"type:varchar(16);default:planned;index" json:"state"`
	IdempotencyKey    string            `gorm:"type:varchar(128);uniqueIndex;not null" json:"idempotencyKey"`
	ConnectStartAt    time.Time         `json:"connectStartAt"`
	ConnectIntervalMS int               `gorm:"not null" json:"connectIntervalMs"`
	LastError         string            `gorm:"type:text" json:"lastError,omitempty"`
	StartedAt         *time.Time        `json:"startedAt,omitempty"`
	EndedAt           *time.Time        `json:"endedAt,omitempty"`
	CreatedAt         time.Time         `json:"createdAt"`
	UpdatedAt         time.Time         `json:"updatedAt"`

	StressSession BotStressSession `gorm:"foreignKey:StressSessionID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"-"`
	ExecutorNode  Node             `gorm:"foreignKey:ExecutorNodeID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"executorNode,omitempty"`
}

// BeforeCreate 创建前自动生成批次 UUID。
func (b *BotLoadBatch) BeforeCreate(tx *gorm.DB) error {
	if b.UUID == "" {
		b.UUID = uuid.New().String()
	}
	return nil
}

// BotLoadActionResultStatus 是场景动作结果状态。
type BotLoadActionResultStatus string

const (
	BotLoadActionRunning   BotLoadActionResultStatus = "running"
	BotLoadActionSucceeded BotLoadActionResultStatus = "succeeded"
	BotLoadActionFailed    BotLoadActionResultStatus = "failed"
	BotLoadActionTimedOut  BotLoadActionResultStatus = "timed_out"
	BotLoadActionCancelled BotLoadActionResultStatus = "cancelled"
)

// BotLoadActionResult 持久化场景动作开始与首个终态。
type BotLoadActionResult struct {
	ID               uint                      `gorm:"primaryKey" json:"id"`
	StressSessionID  uint                      `gorm:"not null;index" json:"stressSessionId"`
	BotID            uint                      `gorm:"not null;index" json:"botId"`
	CohortKey        string                    `gorm:"type:varchar(64);not null" json:"cohortKey"`
	StepID           string                    `gorm:"type:varchar(64);not null" json:"stepId"`
	ActionRunID      string                    `gorm:"type:char(36);not null;uniqueIndex" json:"actionRunId"`
	Attempt          int                       `gorm:"not null" json:"attempt"`
	Status           BotLoadActionResultStatus `gorm:"type:varchar(16);not null;index" json:"status"`
	ErrorCode        string                    `gorm:"type:varchar(64)" json:"errorCode,omitempty"`
	Message          string                    `gorm:"type:text" json:"message,omitempty"`
	DurationMS       int64                     `gorm:"not null;default:0" json:"durationMs"`
	CorrelationToken string                    `gorm:"type:varchar(128);index" json:"correlationToken,omitempty"`
	StartedAt        time.Time                 `gorm:"not null" json:"startedAt"`
	EndedAt          *time.Time                `json:"endedAt,omitempty"`
	ResultJSON       string                    `gorm:"type:longtext" json:"resultJson,omitempty"`
	CreatedAt        time.Time                 `json:"createdAt"`
	UpdatedAt        time.Time                 `json:"updatedAt"`

	StressSession BotStressSession `gorm:"foreignKey:StressSessionID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"-"`
	Bot           Bot              `gorm:"foreignKey:BotID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"-"`
}
