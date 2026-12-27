package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// seedBurningRule 建一条告警规则供事件挂接。
func seedBurningRule(t *testing.T, svc *AlertService, name, level, targetType string) *model.AlertRule {
	t.Helper()
	rule, err := svc.CreateRule(CreateRuleRequest{
		Name: name, Level: level, TargetType: targetType,
		Metric: "cpu", Operator: ">", Threshold: 90,
	})
	require.NoError(t, err)
	return rule
}

// seedAlertEvent 直接落一条告警事件（fired/resolved 时刻精确可控）。
func seedAlertEvent(t *testing.T, svc *AlertService, ruleID uint, level string, firedAt time.Time, resolvedAt *time.Time) {
	t.Helper()
	ev := model.AlertEvent{
		RuleID:      ruleID,
		Level:       level,
		TriggerType: model.AlertTriggerMetric,
		Message:     "测试告警",
		FiredAt:     firedAt,
		ResolvedAt:  resolvedAt,
		Resolved:    resolvedAt != nil,
	}
	require.NoError(t, svc.db.Create(&ev).Error)
}

// TestAlert_ListBurning_StillOpenAt 未恢复事件（resolved=false）在 fired 之后的任意 at 都在烧。
func TestAlert_ListBurning_StillOpenAt(t *testing.T) {
	db := newAlertTestDB(t)
	svc := NewAlertService(db)
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	rule := seedBurningRule(t, svc, "cpu-high", model.AlertLevelCritical, "node")
	seedAlertEvent(t, svc, rule.ID, model.AlertLevelCritical, base.Add(-time.Hour), nil)

	got, err := svc.ListBurningAlertsAt(base)
	require.NoError(t, err)
	require.Len(t, got, 1, "未恢复事件在 fired 之后的 at 仍在烧")
	require.Equal(t, rule.ID, got[0].RuleID)
	require.Equal(t, "cpu-high", got[0].Rule.Name, "Preload(Rule) 应带回规则名")
}

// TestAlert_ListBurning_ResolvedAfterAt 关键边界：事件「当时烧着、后来才恢复」必须命中——
// 只靠 resolved 标志会把它们漏掉，而它们正是定位历史问题最该看到的。
func TestAlert_ListBurning_ResolvedAfterAt(t *testing.T) {
	db := newAlertTestDB(t)
	svc := NewAlertService(db)
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	rule := seedBurningRule(t, svc, "cpu-high", model.AlertLevelCritical, "node")
	resolvedAt := base.Add(30 * time.Minute) // at 之后才恢复
	seedAlertEvent(t, svc, rule.ID, model.AlertLevelCritical, base.Add(-time.Hour), &resolvedAt)

	got, err := svc.ListBurningAlertsAt(base)
	require.NoError(t, err)
	require.Len(t, got, 1, "at 时刻仍在烧（at 后才恢复）→ 必须命中")

	// 对照：at 拨到恢复之后，同一条事件不再命中。
	got, err = svc.ListBurningAlertsAt(base.Add(time.Hour))
	require.NoError(t, err)
	require.Empty(t, got, "at 晚于 resolved_at → 当时已恢复，不命中")
}

// TestAlert_ListBurning_ResolvedBeforeAt at 之前已恢复的事件不命中。
func TestAlert_ListBurning_ResolvedBeforeAt(t *testing.T) {
	db := newAlertTestDB(t)
	svc := NewAlertService(db)
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	rule := seedBurningRule(t, svc, "cpu-high", model.AlertLevelWarn, "node")
	resolvedAt := base.Add(-time.Minute) // at 之前已恢复
	seedAlertEvent(t, svc, rule.ID, model.AlertLevelWarn, base.Add(-time.Hour), &resolvedAt)

	got, err := svc.ListBurningAlertsAt(base)
	require.NoError(t, err)
	require.Empty(t, got)
}

// TestAlert_ListBurning_FiredAfterAt at 之后才触发的事件不命中（fired_at <= at 边界）。
func TestAlert_ListBurning_FiredAfterAt(t *testing.T) {
	db := newAlertTestDB(t)
	svc := NewAlertService(db)
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	rule := seedBurningRule(t, svc, "cpu-high", model.AlertLevelWarn, "node")
	seedAlertEvent(t, svc, rule.ID, model.AlertLevelWarn, base.Add(time.Minute), nil) // at 后才 fired

	got, err := svc.ListBurningAlertsAt(base)
	require.NoError(t, err)
	require.Empty(t, got, "at 之后才触发的事件不属于「那一刻正在烧」")

	// 边界含等：fired_at == at 恰好命中（<= 语义）。
	seedAlertEvent(t, svc, rule.ID, model.AlertLevelWarn, base, nil)
	got, err = svc.ListBurningAlertsAt(base)
	require.NoError(t, err)
	require.Len(t, got, 1, "fired_at == at 按 <= 语义命中")
}

// TestAlert_ListBurning_LevelOrdering 严重度排序：critical 在前，info 在最后。
func TestAlert_ListBurning_LevelOrdering(t *testing.T) {
	db := newAlertTestDB(t)
	svc := NewAlertService(db)
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	infoRule := seedBurningRule(t, svc, "info-rule", model.AlertLevelInfo, "node")
	warnRule := seedBurningRule(t, svc, "warn-rule", model.AlertLevelWarn, "node")
	critRule := seedBurningRule(t, svc, "crit-rule", model.AlertLevelCritical, "node")
	// 故意按 info→warn→critical 顺序 fired，验证输出按严重度而非触发顺序。
	seedAlertEvent(t, svc, infoRule.ID, model.AlertLevelInfo, base.Add(-3*time.Minute), nil)
	seedAlertEvent(t, svc, warnRule.ID, model.AlertLevelWarn, base.Add(-2*time.Minute), nil)
	seedAlertEvent(t, svc, critRule.ID, model.AlertLevelCritical, base.Add(-time.Minute), nil)

	got, err := svc.ListBurningAlertsAt(base)
	require.NoError(t, err)
	require.Len(t, got, 3)
	require.Equal(t, model.AlertLevelCritical, got[0].Level, "critical 排最前")
	require.Equal(t, model.AlertLevelWarn, got[1].Level)
	require.Equal(t, model.AlertLevelInfo, got[2].Level, "info 排最后")
}

// TestAlert_ListBurning_DispatchOffsets 回放分发器使用本地时钟写入的同一段告警。
func TestAlert_ListBurning_DispatchOffsets(t *testing.T) {
	at := time.Date(2026, 6, 1, 12, 5, 0, 0, time.UTC)
	start := at.Add(-5*time.Minute + 500*time.Millisecond + 123*time.Nanosecond)
	end := start.Add(10 * time.Minute)
	for _, zone := range []*time.Location{time.UTC, time.FixedZone("UTC+8", 8*3600), time.FixedZone("UTC-5", -5*3600)} {
		t.Run(zone.String(), func(t *testing.T) {
			db := newAlertTestDB(t)
			svc := NewAlertService(db)
			rule := seedBurningRule(t, svc, "本地时钟", model.AlertLevelCritical, "node")
			d := NewAlertDispatcher(db)
			d.now = func() time.Time { return start.In(zone) }
			d.Fire(AlertTrigger{Rule: rule, TargetID: 9, DedupKey: "cpu", Resolvable: true})
			d.now = func() time.Time { return end.In(zone) }
			d.Resolve(rule, "cpu", "恢复")

			var event model.AlertEvent
			require.NoError(t, db.First(&event).Error)
			require.NotNil(t, event.ResolvedAt)
			require.True(t, event.FiredAt.Equal(start) && event.ResolvedAt.Equal(end))
			check := func(when time.Time, want int) int {
				t.Helper()
				rows, err := svc.ListBurningAlertsAt(when)
				require.NoError(t, err)
				if len(rows) != want {
					t.Errorf("查询 %s，期望 %d 条，得到 %d 条", when.Format(time.RFC3339Nano), want, len(rows))
				}
				return len(rows)
			}
			t.Logf("分发器 %s 触发=%s 恢复=%s 12:05Z=%d 20:05Z=%d 07:05Z=%d", zone,
				event.FiredAt.Format(time.RFC3339Nano), event.ResolvedAt.Format(time.RFC3339Nano),
				check(at, 1), check(at.Add(8*time.Hour), 0), check(at.Add(-5*time.Hour), 0))
			check(at.In(zone), 1)
			check(start.Add(-time.Millisecond), 0)
			check(start.Add(-time.Nanosecond), 0)
			check(start, 1)
			check(end.Add(-time.Nanosecond), 1)
			check(end, 0)
			check(end.Add(time.Millisecond), 0)
		})
	}
}

// TestAlert_ListBurning_MixedOffsetOrder 存量告警跨日且混有多种偏移，同级按真实触发时间倒序。
func TestAlert_ListBurning_MixedOffsetOrder(t *testing.T) {
	svc := NewAlertService(newAlertTestDB(t))
	rule := seedBurningRule(t, svc, "混合时区", model.AlertLevelWarn, "node")
	at := time.Date(2026, 6, 1, 23, 59, 59, 999999999, time.UTC)
	east, west := time.FixedZone("东八区", 8*3600), time.FixedZone("西五区", -5*3600)
	end := at.Add(time.Nanosecond).In(west)
	seedAlertEvent(t, svc, rule.ID, model.AlertLevelWarn, at.Add(-2*time.Nanosecond).In(east), &end)
	seedAlertEvent(t, svc, rule.ID, model.AlertLevelWarn, at.In(west), nil)
	seedAlertEvent(t, svc, rule.ID, model.AlertLevelWarn, at.Add(-time.Nanosecond), nil)
	seedAlertEvent(t, svc, rule.ID, model.AlertLevelCritical, at.Add(-24*time.Hour), nil)
	seedAlertEvent(t, svc, rule.ID, model.AlertLevelCritical, at.Add(time.Nanosecond).In(west), nil)

	rows, err := svc.ListBurningAlertsAt(at)
	require.NoError(t, err)
	want := []time.Time{at.Add(-24 * time.Hour), at, at.Add(-time.Nanosecond), at.Add(-2 * time.Nanosecond)}
	require.Len(t, rows, len(want))
	for i, when := range want {
		require.True(t, rows[i].FiredAt.Equal(when), "第 %d 条期望 %s，得到 %s", i, when, rows[i].FiredAt)
	}
}

// TestAlert_ListBurning_SQLiteLegacyText 驱动也能解码带时区缩写的旧式 Go 时间文本。
func TestAlert_ListBurning_SQLiteLegacyText(t *testing.T) {
	db := newAlertTestDB(t)
	svc := NewAlertService(db)
	rule := seedBurningRule(t, svc, "旧式时间", model.AlertLevelWarn, "node")
	require.NoError(t, db.Model(&model.AlertEvent{}).Create(map[string]any{
		"rule_id": rule.ID, "resolved": true,
		"fired_at":    "2026-06-01 20:00:00.500000123 +0800 CST",
		"resolved_at": "2026-06-01 07:10:00.500000123 -0500 EST",
	}).Error)
	var event model.AlertEvent
	require.NoError(t, db.First(&event).Error)
	at := time.Date(2026, 6, 1, 12, 0, 0, 500000123, time.UTC)
	require.True(t, event.FiredAt.Equal(at))
	require.NotNil(t, event.ResolvedAt)
	require.True(t, event.ResolvedAt.Equal(at.Add(10*time.Minute)))
	rows, err := svc.ListBurningAlertsAt(at)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	rows, err = svc.ListBurningAlertsAt(*event.ResolvedAt)
	require.NoError(t, err)
	require.Empty(t, rows)
}

// TestAlert_ListBurning_InstanceNameBackfill instance 维度事件回填实例名；
// 已删除/不存在的实例留空（前端回退 #id）。
func TestAlert_ListBurning_InstanceNameBackfill(t *testing.T) {
	db := newAlertTestDB(t)
	svc := NewAlertService(db)
	require.NoError(t, db.AutoMigrate(&model.Instance{}))
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	inst := &model.Instance{
		Name: "example-hub", Type: model.InstanceTypeMinecraftJava,
		ProcessType: model.ProcessTypeDaemon, StartCommand: "java -jar s.jar",
	}
	require.NoError(t, db.Create(inst).Error)

	rule, err := svc.CreateRule(CreateRuleRequest{
		Name: "inst-cpu", Level: model.AlertLevelCritical, TargetType: "instance",
		Metric: "cpu", Operator: ">", Threshold: 90, TargetID: &inst.ID,
	})
	require.NoError(t, err)
	ev := model.AlertEvent{
		RuleID: rule.ID, TargetID: inst.ID, Level: model.AlertLevelCritical,
		TriggerType: model.AlertTriggerMetric, Message: "实例 CPU 高",
		FiredAt: base.Add(-time.Hour),
	}
	require.NoError(t, db.Create(&ev).Error)

	got, err := svc.ListBurningAlertsAt(base)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, "example-hub", got[0].InstanceName, "instance 维度事件应回填实例名")
}

// TestAlert_ListBurning_NodeTargetNoInstanceName node 维度事件的 TargetID 是节点 id，
// 不得被当成实例 id 去查名（AlertEventView 注释里的既有陷阱）。
func TestAlert_ListBurning_NodeTargetNoInstanceName(t *testing.T) {
	db := newAlertTestDB(t)
	svc := NewAlertService(db)
	require.NoError(t, db.AutoMigrate(&model.Instance{}))
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	// 造一个实例，其 id 与告警事件的 TargetID 相同——若误把 node 维度 TargetID 当实例 id 查，
	// 就会错配出这个名字。
	inst := &model.Instance{
		Name: "should-not-appear", Type: model.InstanceTypeMinecraftJava,
		ProcessType: model.ProcessTypeDaemon, StartCommand: "java -jar s.jar",
	}
	require.NoError(t, db.Create(inst).Error)

	rule := seedBurningRule(t, svc, "node-cpu", model.AlertLevelWarn, "node")
	ev := model.AlertEvent{
		RuleID: rule.ID, TargetID: inst.ID, Level: model.AlertLevelWarn,
		TriggerType: model.AlertTriggerMetric, Message: "节点 CPU 高",
		FiredAt: base.Add(-time.Hour),
	}
	require.NoError(t, db.Create(&ev).Error)

	got, err := svc.ListBurningAlertsAt(base)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Empty(t, got[0].InstanceName, "node 维度事件的 TargetID 是节点 id，不得回填实例名")
}
