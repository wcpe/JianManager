package service

import (
	"encoding/json"
	"errors"
	"sort"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

const botLoadReportDisclaimer = "默认 verdict 只证明连接、命令发送、调度、已配置屏障与 Worker 健康达到阈值；bot.chat 成功仅表示 Bot Worker 调用 bot.chat 未同步抛错，不证明服务器接受、权限通过或产生预期业务效果；TPS/MSPT 和业务事件仅是附加观测。"

// BotLoadReportService 终态运行报告。
type BotLoadReportService struct {
	db *gorm.DB
}

// NewBotLoadReportService 创建报告服务。
func NewBotLoadReportService(db *gorm.DB) *BotLoadReportService {
	return &BotLoadReportService{db: db}
}

// BotLoadReportRun 是报告内嵌的 BotLoadRunV2 冻结快照。
type BotLoadReportRun struct {
	SchemaVersion        int                         `json:"schemaVersion"`
	ID                   uint                        `json:"id"`
	UUID                 string                      `json:"uuid"`
	InstanceID           uint                        `json:"instanceId"`
	InstanceName         string                      `json:"instanceName,omitempty"`
	Name                 string                      `json:"name"`
	NamePrefix           string                      `json:"namePrefix"`
	Count                int                         `json:"count"`
	Behavior             string                      `json:"behavior"`
	Config               map[string]any              `json:"config"`
	OrchestrationSummary map[string]any              `json:"orchestrationSummary,omitempty"`
	Status               string                      `json:"status"`
	Counts               BotStressSessionCounts      `json:"counts"`
	Allocations          []BotLoadAllocation         `json:"allocations"`
	Batches              []BotLoadBatchSummary       `json:"batches"`
	StartedAt            *time.Time                  `json:"startedAt,omitempty"`
	StoppedAt            *time.Time                  `json:"stoppedAt,omitempty"`
	EndedAt              *time.Time                  `json:"endedAt,omitempty"`
	CreatedAt            time.Time                   `json:"createdAt"`
	UpdatedAt            time.Time                   `json:"updatedAt"`
	TemplateID           *uint                       `json:"templateId,omitempty"`
	TargetBots           int                         `json:"targetBots"`
	RunState             string                      `json:"runState"`
	Verdict              string                      `json:"verdict"`
	VerdictReasons       []BotLoadVerdictReason      `json:"verdictReasons"`
	CurrentStage         int                         `json:"currentStage"`
	LoadProfile          json.RawMessage             `json:"loadProfile"`
	Thresholds           json.RawMessage             `json:"thresholds"`
	LoadCounts           map[string]int64            `json:"loadCounts"`
	CommandCounts        map[string]map[string]int64 `json:"commandCounts"`
	Barrier              map[string]int64            `json:"barrier"`
	MaxStableBots        int                         `json:"maxStableBots"`
	FailureSummary       map[string]int              `json:"failureSummary"`
	CommandSchedule      json.RawMessage             `json:"commandSchedule,omitempty"`
	Scenario             *ScenarioV2                 `json:"scenario,omitempty"`
	OrchestrationYAML    string                      `json:"orchestrationYaml,omitempty"`
}

// BotLoadStageReport 是报告中的阶段摘要。
type BotLoadStageReport struct {
	StageIndex     int                    `json:"stageIndex"`
	TargetBots     int                    `json:"targetBots"`
	State          string                 `json:"state"`
	StartedAt      *time.Time             `json:"startedAt,omitempty"`
	EndedAt        *time.Time             `json:"endedAt,omitempty"`
	Verdict        string                 `json:"verdict"`
	VerdictReasons []BotLoadVerdictReason `json:"verdictReasons"`
}

// BotLoadLatencySummary 是报告和指标共享的三类延迟摘要。
type BotLoadLatencySummary struct {
	ConnectP50Ms           *float64 `json:"connectP50Ms"`
	ConnectP95Ms           *float64 `json:"connectP95Ms"`
	ConnectP99Ms           *float64 `json:"connectP99Ms"`
	ScheduleLagP50Ms       *float64 `json:"scheduleLagP50Ms"`
	ScheduleLagP95Ms       *float64 `json:"scheduleLagP95Ms"`
	ScheduleLagP99Ms       *float64 `json:"scheduleLagP99Ms"`
	BarrierReleaseLagP50Ms *float64 `json:"barrierReleaseLagP50Ms"`
	BarrierReleaseLagP95Ms *float64 `json:"barrierReleaseLagP95Ms"`
	BarrierReleaseLagP99Ms *float64 `json:"barrierReleaseLagP99Ms"`
}

// BotLoadFailureReport 是失败摘要与明细。
type BotLoadFailureReport struct {
	Summary map[string]int       `json:"summary"`
	Items   []BotLoadFailureView `json:"items"`
}

// BotLoadExecutorReport 是执行节点报告项。
type BotLoadExecutorReport struct {
	NodeID             uint     `json:"nodeId"`
	NodeUUID           string   `json:"nodeUuid"`
	Health             string   `json:"health"`
	PeakActiveBots     int      `json:"peakActiveBots"`
	PeakRssBytes       *int64   `json:"peakRssBytes,omitempty"`
	PeakEventLoopP95Ms *float64 `json:"peakEventLoopP95Ms,omitempty"`
}

// BotLoadCommandReport 是单个命令的报告汇总。
type BotLoadCommandReport struct {
	Planned   int      `json:"planned"`
	Sent      int      `json:"sent"`
	Failed    int      `json:"failed"`
	TimedOut  int      `json:"timedOut"`
	Cancelled int      `json:"cancelled"`
	LagP50Ms  *float64 `json:"lagP50Ms"`
	LagP95Ms  *float64 `json:"lagP95Ms"`
	LagP99Ms  *float64 `json:"lagP99Ms"`
}

// BotLoadBarrierReport 是单轮屏障的报告汇总。
type BotLoadBarrierReport struct {
	StageIndex      int      `json:"stageIndex"`
	BarrierKey      string   `json:"barrierKey"`
	Round           int      `json:"round"`
	Expected        int      `json:"expected"`
	Arrived         int      `json:"arrived"`
	Released        int      `json:"released"`
	TimedOut        int      `json:"timedOut"`
	ReleaseLagP50Ms *float64 `json:"releaseLagP50Ms"`
	ReleaseLagP95Ms *float64 `json:"releaseLagP95Ms"`
	ReleaseLagP99Ms *float64 `json:"releaseLagP99Ms"`
}

// BotLoadReportJSON 对齐 BotLoadReport API 契约。
type BotLoadReportJSON struct {
	Run            BotLoadReportRun                `json:"run"`
	Stages         []BotLoadStageReport            `json:"stages"`
	VerdictReasons []BotLoadVerdictReason          `json:"verdictReasons"`
	MaxStableBots  int                             `json:"maxStableBots"`
	Latency        BotLoadLatencySummary           `json:"latency"`
	Failures       BotLoadFailureReport            `json:"failures"`
	Executors      []BotLoadExecutorReport         `json:"executors"`
	Commands       map[string]BotLoadCommandReport `json:"commands"`
	Barriers       map[string]BotLoadBarrierReport `json:"barriers"`
	Legacy         map[string]any                  `json:"legacy,omitempty"`
	Disclaimer     string                          `json:"disclaimer"`
	Capacity       *BotLoadCapacityReport          `json:"capacity,omitempty"`
}

// BuildJSON 构建 schemaVersion=2 的终态冻结报告。
func (s *BotLoadReportService) BuildJSON(sessionID uint) (*BotLoadReportJSON, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("报告服务未初始化")
	}
	var sess model.BotStressSession
	if err := s.db.First(&sess, sessionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrBotStressSessionNotFound
		}
		return nil, err
	}
	if sess.SchemaVersion != 2 || sess.RunState == nil || !IsTerminalRunState(*sess.RunState) {
		return nil, ErrBotLoadReportNotReady
	}
	if sess.Verdict == nil || *sess.Verdict == model.BotLoadVerdictPending {
		return nil, ErrBotLoadReportNotReady
	}
	switch *sess.Verdict {
	case model.BotLoadVerdictPassed, model.BotLoadVerdictFailed, model.BotLoadVerdictAborted:
	default:
		return nil, ErrBotLoadReportNotReady
	}
	return s.buildReport(&sess)
}

// BuildCSV 导出 BotLoadReport CSV（UTF-8 BOM、CRLF、固定 30 列表头）。
func (s *BotLoadReportService) BuildCSV(sessionID uint) ([]byte, error) {
	rep, err := s.BuildJSON(sessionID)
	if err != nil {
		return nil, err
	}
	return BuildBotLoadReportCSV(rep)
}

// BuildBotLoadReportCSV 使用已冻结的报告对象生成确定性 CSV。
func BuildBotLoadReportCSV(rep *BotLoadReportJSON) ([]byte, error) {
	return renderBotLoadReportCSV(rep)
}

// sortedReportReasons 返回按 key 稳定排序的副本。
func sortedReportReasons(source []BotLoadVerdictReason) []BotLoadVerdictReason {
	out := append([]BotLoadVerdictReason(nil), source...)
	sort.SliceStable(out, func(i, j int) bool {
		return string(out[i].Key) < string(out[j].Key)
	})
	return out
}
