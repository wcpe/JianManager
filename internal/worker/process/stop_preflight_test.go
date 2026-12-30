package process

import "testing"

func TestEvaluateStopPreflightBlocksUnknownAndUnsafeTasks(t *testing.T) {
	result := EvaluateStopPreflight(StopPreflightEvidence{
		LoadKnown:       true,
		LoadFresh:       true,
		Tasks:           []StopTaskEvidence{{ID: "restore-1", Kind: StopTaskRestore, Stage: "写入归档", Active: true}},
		TakeoverPending: true,
	})
	if result.Allowed {
		t.Fatal("活动恢复和接管未完成时不应允许停机")
	}
	if len(result.Blockers) != 2 {
		t.Fatalf("阻断原因数量=%d，期望 2", len(result.Blockers))
	}
}

func TestEvaluateStopPreflightMarksInterruptibleTargets(t *testing.T) {
	result := EvaluateStopPreflight(StopPreflightEvidence{
		LoadKnown: true,
		LoadFresh: true,
		Targets: []StopTargetEvidence{
			{ID: "direct-1", Active: true, ProcessType: ProcessTypeDirect},
			{ID: "docker-1", Active: true, ProcessType: ProcessTypeDocker, ContainerID: "container-1"},
			{ID: "bot-1", Active: true, BotShards: 1, BotConnections: 1},
		},
	})
	if !result.Allowed || !result.RequiresConfirmation {
		t.Fatalf("可确认的中断目标不应被误判为阻断: %+v", result)
	}
	if len(result.Warnings) != 1 {
		t.Fatalf("Docker 应有 1 条复核警告，实际 %d", len(result.Warnings))
	}
}

func TestManagedStopIdleBotShardStillRequiresExitEvidence(t *testing.T) {
	bot := StopTargetEvidence{ID: "bot-idle", Active: true, BotShards: 1}
	result := EvaluateStopPreflight(StopPreflightEvidence{LoadKnown: true, LoadFresh: true, Targets: []StopTargetEvidence{bot}})
	if !result.Allowed || result.RequiresConfirmation {
		t.Fatalf("空闲分片无需确认中断: %+v", result)
	}
	if ClassifyStopResults([]StopTargetEvidence{bot}).RestartAllowed {
		t.Fatal("空闲分片未退出也不能自动重启")
	}
	bot.BotStopped = true
	if !ClassifyStopResults([]StopTargetEvidence{bot}).RestartAllowed {
		t.Fatal("空闲分片已退出应可重启")
	}
}

func TestClassifyStopResultsBlocksRestartOnUnknownAndResiduals(t *testing.T) {
	result := ClassifyStopResults([]StopTargetEvidence{
		{ID: "direct-1", Active: true, ProcessType: ProcessTypeDirect, ExitVerified: true},
		{ID: "docker-1", Active: true, ProcessType: ProcessTypeDocker, ContainerID: "container-1", ContainerStopped: false},
		{ID: "bot-1", Active: true, BotShards: 2, BotStopped: false},
	})
	if result.Outcome != StopOutcomePartial {
		t.Fatalf("有 Docker/Bot 残留时 outcome=%s，期望 partial", result.Outcome)
	}
	if result.RestartAllowed {
		t.Fatal("有残留目标时不应允许自动重启")
	}
	if len(result.UnresolvedTargets) != 2 {
		t.Fatalf("未解决目标数量=%d，期望 2", len(result.UnresolvedTargets))
	}
}

func TestClassifyStopResultsAllowsVerifiedDaemonPreservation(t *testing.T) {
	result := ClassifyStopResults([]StopTargetEvidence{
		{ID: "daemon-1", Active: true, ProcessType: ProcessTypeDaemon, DaemonPreserved: true},
	})
	if result.Outcome != StopOutcomeVerified || !result.RestartAllowed {
		t.Fatalf("daemon 已核实保活时应通过: %+v", result)
	}
}
func TestManagedStopUnknownSourcesAndResults(t *testing.T) {
	result := EvaluateStopPreflight(StopPreflightEvidence{LoadKnown: true,
		Tasks:   []StopTaskEvidence{{Kind: StopTaskMigration, Active: true, Recovery: "等待复制结束"}},
		Targets: []StopTargetEvidence{{ProcessType: ProcessTypeDaemon, Active: true}},
	})
	if result.Allowed || len(result.Blockers) != 3 {
		t.Fatalf("未拒绝陈旧或未知证据: %+v", result)
	}
	for _, kind := range []ProcessType{ProcessTypeDirect, ProcessTypeDaemon, ProcessTypeRCON} {
		summary := ClassifyStopResults([]StopTargetEvidence{{Name: "unverified", ProcessType: kind}})
		if summary.RestartAllowed || summary.Outcome != StopOutcomeUnknown {
			t.Fatalf("未核实的目标不得重启: %+v", summary)
		}
	}
	if !ClassifyStopResults(nil).RestartAllowed {
		t.Fatal("确认空载应可重启")
	}
}
