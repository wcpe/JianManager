package service

import "strings"

// BotLoadFailureCategory 固定五类失败分类。
type BotLoadFailureCategory string

const (
	BotLoadFailureTarget   BotLoadFailureCategory = "target"
	BotLoadFailureExecutor BotLoadFailureCategory = "executor"
	BotLoadFailureNetwork  BotLoadFailureCategory = "network"
	BotLoadFailureScenario BotLoadFailureCategory = "scenario"
	BotLoadFailureInternal BotLoadFailureCategory = "internal"
)

// AllBotLoadFailureCategories 固定顺序，供 CSV/报告使用。
var AllBotLoadFailureCategories = []BotLoadFailureCategory{
	BotLoadFailureTarget,
	BotLoadFailureExecutor,
	BotLoadFailureNetwork,
	BotLoadFailureScenario,
	BotLoadFailureInternal,
}

// ClassifyBotLoadError 将错误码映射到失败分类；未知归 internal。
// 历史 probe 归一为 scenario，调用方可从第二个返回值得知 legacyCategory。
func ClassifyBotLoadError(errorCode string) (category BotLoadFailureCategory, legacyCategory string) {
	code := strings.ToUpper(strings.TrimSpace(errorCode))
	if code == "" {
		return BotLoadFailureInternal, ""
	}
	// 历史 probe 分类归一（PROBE_EVENT_TIMEOUT 是显式 Probe 步骤超时，仍归 scenario，
	// 但不带 legacyCategory=probe）。
	if code == "PROBE" || code == "BOT_LOAD_PROBE_REQUIRED" ||
		(strings.HasPrefix(code, "PROBE_") && !strings.HasPrefix(code, "PROBE_EVENT_")) {
		legacyCategory = "probe"
	}
	switch {
	// scenario 优先：动作与场景错误码里也含 TARGET/ATTACK/PATH 等词，
	// 不能因为 TARGET_NOT_FOUND、ATTACK_* 被误判成目标服崩溃。
	case code == "TARGET_NOT_FOUND" || legacyCategory == "probe" ||
		strings.HasPrefix(code, "ACTION_") || strings.HasPrefix(code, "ATTACK_") ||
		strings.HasPrefix(code, "PATHFINDER_") || strings.HasPrefix(code, "PATH_") ||
		strings.HasPrefix(code, "MOVE_") || strings.HasPrefix(code, "RESPAWN_") ||
		strings.HasPrefix(code, "PROBE_EVENT_") || strings.HasPrefix(code, "CHAT_") ||
		strings.HasPrefix(code, "BARRIER_") || strings.HasPrefix(code, "SCENARIO_") ||
		strings.HasPrefix(code, "COMMAND_") || strings.HasPrefix(code, "STEP_") ||
		strings.HasPrefix(code, "COMMAND_SCHEDULE_") || strings.Contains(code, "SCHEDULE") ||
		strings.Contains(code, "BARRIER") || strings.Contains(code, "SCENARIO"):
		return BotLoadFailureScenario, legacyCategory
	case code == "INSTANCE_CRASH" || code == "SERVER_CRASH" || code == "TARGET_CRASH" ||
		strings.HasPrefix(code, "TARGET_CRASH") || strings.HasPrefix(code, "TARGET_SERVER") ||
		strings.HasPrefix(code, "TARGET_INSTANCE") || strings.Contains(code, "TARGET_PROCESS_CRASH"):
		return BotLoadFailureTarget, ""
	case strings.Contains(code, "WORKER") || strings.Contains(code, "EXECUTOR") ||
		strings.Contains(code, "EVENT_LOOP") || strings.Contains(code, "RSS") ||
		strings.Contains(code, "ADMISSION") || code == "NODE_OFFLINE" ||
		code == "CAPACITY_RPC_FAILED" || code == "CAPACITY_RPC_TIMEOUT" ||
		code == "FLEET_FEATURE_MISSING" || code == "LEGACY_WORKER" ||
		code == "BOT_WORKER_NOT_READY" || strings.Contains(code, "SUBPROCESS"):
		return BotLoadFailureExecutor, ""
	case strings.Contains(code, "ECONN") || strings.Contains(code, "KICKED") ||
		strings.Contains(code, "NETWORK") || strings.Contains(code, "CONNECTION") ||
		strings.HasPrefix(code, "CONNECT_") || strings.HasPrefix(code, "LOGIN_") ||
		strings.HasPrefix(code, "JOIN_"):
		return BotLoadFailureNetwork, ""
	default:
		return BotLoadFailureInternal, ""
	}
}

// EmptyFailureSummary 返回五类计数均为 0 的 map。
func EmptyFailureSummary() map[string]int {
	out := make(map[string]int, len(AllBotLoadFailureCategories))
	for _, c := range AllBotLoadFailureCategories {
		out[string(c)] = 0
	}
	return out
}
