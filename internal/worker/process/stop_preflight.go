package process

import "strings"

// StopTaskKind 表示 Worker 停止前需要处理的长任务类别。
type StopTaskKind string

const (
	StopTaskBackup         StopTaskKind = "backup"
	StopTaskRestore        StopTaskKind = "restore"
	StopTaskMigration      StopTaskKind = "migration"
	StopTaskFileDeployment StopTaskKind = "file_deployment"
	StopTaskArtifactSwitch StopTaskKind = "artifact_switch"
	StopTaskStartup        StopTaskKind = "startup"
	StopTaskShutdown       StopTaskKind = "shutdown"
	StopTaskTakeover       StopTaskKind = "takeover"
	StopTaskOperation      StopTaskKind = "operation"
)

// StopTaskEvidence 是停机预检时对一个进行中任务的快照。
type StopTaskEvidence struct {
	ID          string
	Kind        StopTaskKind
	Stage       string
	Active      bool
	Cancellable bool
	Recovery    string
}

// StopTargetEvidence 是单个实例或机器人运行时的停止结果证据。
type StopTargetEvidence struct {
	Active                 bool
	PID                    int
	Generation             string
	ChildPIDs              []int
	BlockReason            string
	ID                     string
	Name                   string
	ProcessType            ProcessType
	GracefulStopRequested  bool
	ExitVerified           bool
	ContainerID            string
	ContainerStopped       bool
	BotShards              int
	BotConnections         int
	BotSessions            []string
	BotStopped             bool
	DaemonPreserved        bool
	DaemonTakeoverVerified bool
}

// StopPreflightEvidence 是 Worker 停止前的只读现场快照。
type StopPreflightEvidence struct {
	LoadKnown       bool
	LoadFresh       bool
	Tasks           []StopTaskEvidence
	Targets         []StopTargetEvidence
	TakeoverPending bool
}

// StopBlocker 描述阻止停机的具体原因。
type StopBlocker struct {
	Code    string
	Target  string
	TaskID  string
	Message string
}

// StopPreflightResult 是停机预检的可序列化结果。
type StopPreflightResult struct {
	Allowed              bool
	RequiresConfirmation bool
	Blockers             []StopBlocker
	Warnings             []string
}

// EvaluateStopPreflight 只根据现场快照判断是否可以进入用户确认和停机提交。
// 负载未知、快照陈旧、不可安全取消的长任务和接管未完成都必须阻止提交。
// 运行中的 direct、Docker 和在线 Bot 会话需要确认。空闲分片仍须在收尾时核实退出。
func EvaluateStopPreflight(evidence StopPreflightEvidence) StopPreflightResult {
	result := StopPreflightResult{Allowed: true}
	if !evidence.LoadKnown {
		result.addBlocker(StopBlocker{Code: "load_unknown", Message: "无法确认 Worker 当前负载"})
	} else if !evidence.LoadFresh {
		result.addBlocker(StopBlocker{Code: "load_stale", Message: "Worker 负载快照已过期"})
	}
	if evidence.TakeoverPending {
		result.addBlocker(StopBlocker{Code: "takeover_pending", Message: "实例接管尚未完成"})
	}
	for _, task := range evidence.Tasks {
		if !task.Active {
			continue
		}
		// 可以取消不等于已经取消，必须等到任务实际结束。
		msg := stopTaskMessage(task)
		if task.Recovery != "" {
			msg += "，" + task.Recovery
		} else if task.Cancellable {
			msg += "，请先安全取消或完成"
		}
		result.addBlocker(StopBlocker{Code: "active_task", TaskID: task.ID, Message: msg})
	}
	for _, target := range evidence.Targets {
		if target.BlockReason != "" {
			result.addBlocker(StopBlocker{Code: "target_unknown", Target: target.ID, Message: target.ID + " " + target.BlockReason})
			continue
		}
		if !target.Active {
			continue
		}
		if target.ProcessType == ProcessTypeDocker && target.ContainerID != "" && !target.ContainerStopped {
			result.Warnings = append(result.Warnings, "Docker 容器 "+target.ContainerID+" 停止结果需按容器 ID 复核")
		}
		if target.ProcessType == ProcessTypeDaemon && !target.DaemonTakeoverVerified && !target.DaemonPreserved {
			result.addBlocker(StopBlocker{Code: "daemon_unknown", Target: target.ID, Message: "daemon 实例的保活或接管状态无法核实"})
		}
		if target.ProcessType == ProcessTypeDirect || target.ProcessType == ProcessTypeDocker || target.BotConnections > 0 {
			result.RequiresConfirmation = true
		}
	}
	return result
}

// StopOutcome 表示一次停止请求完成后的最低可信结果。
type StopOutcome string

const (
	StopOutcomeVerified StopOutcome = "verified"
	StopOutcomePartial  StopOutcome = "partial"
	StopOutcomeUnknown  StopOutcome = "unknown"
	StopOutcomeFailed   StopOutcome = "failed"
)

// StopResultSummary 是所有目标停止结果的汇总。
type StopResultSummary struct {
	Outcome           StopOutcome
	RestartAllowed    bool
	UnresolvedTargets []string
	Reasons           []string
}

// ClassifyStopResults 汇总实例、容器、daemon 和 Bot 的停止证据。
// 只要有一个目标未核实退出或残留，就禁止自动重启和卸载。
func ClassifyStopResults(results []StopTargetEvidence) StopResultSummary {
	if len(results) == 0 {
		return StopResultSummary{Outcome: StopOutcomeVerified, RestartAllowed: true}
	}
	summary := StopResultSummary{Outcome: StopOutcomeVerified, RestartAllowed: true}
	for _, target := range results {
		id := strings.TrimSpace(target.ID)
		if id == "" {
			id = target.Name
		}
		failed := false
		unknown := false
		switch target.ProcessType {
		case ProcessTypeDocker:
			if target.ContainerID == "" || !target.ContainerStopped {
				failed = true
				summary.Reasons = append(summary.Reasons, id+" 的 Docker 容器停止结果未核实")
			}
		case ProcessTypeDaemon:
			if !target.DaemonPreserved && !target.DaemonTakeoverVerified {
				unknown = true
				summary.Reasons = append(summary.Reasons, id+" 的 daemon 保活或接管结果未知")
			}
		case ProcessTypeDirect:
			if !target.ExitVerified {
				unknown = true
				summary.Reasons = append(summary.Reasons, id+" 的进程退出未核实")
			}
		default:
			if target.BotShards == 0 && target.BotConnections == 0 {
				unknown = true
				summary.Reasons = append(summary.Reasons, id+" 的运行类型未知")
			}
		}
		if target.BotShards > 0 || target.BotConnections > 0 {
			if !target.BotStopped {
				failed = true
				summary.Reasons = append(summary.Reasons, id+" 的 Bot 分片或连接仍存在")
			}
		}
		if failed || unknown {
			summary.UnresolvedTargets = append(summary.UnresolvedTargets, id)
			summary.RestartAllowed = false
			if failed {
				summary.Outcome = StopOutcomePartial
			} else if summary.Outcome == StopOutcomeVerified {
				summary.Outcome = StopOutcomeUnknown
			}
		}
	}
	return summary
}

func (result *StopPreflightResult) addBlocker(blocker StopBlocker) {
	result.Allowed = false
	result.Blockers = append(result.Blockers, blocker)
}

func stopTaskMessage(task StopTaskEvidence) string {
	id := strings.TrimSpace(task.ID)
	if id == "" {
		id = "未命名任务"
	}
	if strings.TrimSpace(task.Stage) == "" {
		return "任务 " + id + "（" + string(task.Kind) + "）正在进行"
	}
	return "任务 " + id + "（" + string(task.Kind) + "）处于 " + task.Stage
}
