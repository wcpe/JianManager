package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestEvaluator_HeartbeatPercentThresholds(t *testing.T) {
	db := newAlertTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Node{}, &model.MetricSeries{}, &model.MetricSampleRaw{}))
	beat := time.Now()
	node := model.Node{Name: "示例节点", UUID: "sample-node", Status: model.NodeStatusOnline, LastHeartbeat: &beat}
	require.NoError(t, db.Create(&node).Error)
	want := map[uint]float64{}
	for key, val := range map[string]float64{model.MetricNodeMemPct: 93.75, model.MetricNodeDiskPct: 96.875, model.MetricLogVLDiskPct: 95} {
		rule := model.AlertRule{Name: key, UUID: "sample-" + key, TriggerType: model.AlertTriggerMetric, TargetType: "node", Metric: key, Operator: ">=", Threshold: 90, Enabled: true}
		require.NoError(t, db.Create(&rule).Error)
		pct, ok := saturationPercent(key, &val, nil)
		require.True(t, ok)
		require.Equal(t, val, pct)
		want[rule.ID] = val
	}
	metrics := NewMetricService(db)
	eval := NewAlertEvaluator(db, NewAlertDispatcher(db))
	eval.SetMetrics(metrics)
	now := time.Now().UTC()
	high := &workerpb.HeartbeatRequest{NodeUuid: node.UUID, MemoryUsage: .9375, DiskUsage: .96875, LogVlDiskUsedBytes: 95, LogVlDiskLimitBytes: 100}
	require.NoError(t, metrics.ingestHeartbeatAt(high, now.Add(-6*time.Minute)))
	eval.evaluate()
	var events []model.AlertEvent
	require.NoError(t, db.Find(&events).Error)
	require.Empty(t, events)
	require.NoError(t, metrics.ingestHeartbeatAt(high, now.Add(-time.Minute)))
	eval.evaluate()
	require.NoError(t, db.Find(&events).Error)
	require.Len(t, events, len(want))
	for _, ev := range events {
		require.Equal(t, node.ID, ev.TargetID)
		require.Equal(t, want[ev.RuleID], ev.Value)
		require.False(t, ev.Resolved)
	}
	require.NoError(t, db.Model(&model.MetricSampleRaw{}).Where("value IS NOT NULL").Update("ts", now.Add(-6*time.Minute)).Error)
	eval.evaluate()
	var active int64
	require.NoError(t, db.Model(&model.AlertEvent{}).Where("resolved = ?", false).Count(&active).Error)
	require.EqualValues(t, 3, active)
	require.NoError(t, metrics.ingestHeartbeatAt(&workerpb.HeartbeatRequest{NodeUuid: node.UUID, MemoryUsage: .25, DiskUsage: .5, LogVlDiskUsedBytes: 65, LogVlDiskLimitBytes: 100}, now))
	eval.evaluate()
	require.NoError(t, db.Model(&model.AlertEvent{}).Where("resolved = ?", false).Count(&active).Error)
	require.Zero(t, active)
}

func TestTriggers_ConsoleChunksStayScoped(t *testing.T) {
	db := newTriggersTestDB(t)
	tr := NewAlertEventTriggers(db, NewAlertDispatcher(db), nil, nil)
	for _, uuid := range []string{"example-a", "example-b"} {
		require.NoError(t, db.Create(&model.Instance{UUID: uuid, Name: uuid}).Error)
	}
	require.NoError(t, db.Create(&model.AlertRule{Name: "关键字", TriggerType: model.AlertTriggerLogKeyword, TargetType: "instance", Enabled: true, Keyword: "任务失败"}).Error)
	ch := make(chan InstanceEvent, 16)
	emit := func(id, kind, body string) { ch <- InstanceEvent{InstanceUUID: id, Type: kind, Data: body} }
	emit("example-a", "stderr", "任务")
	emit("example-a", "stdout", "失败")
	emit("example-b", "stderr", "失败")
	emit("example-a", "state_change", "RUNNING→STOPPING")
	emit("example-a", "stderr", "失败")
	emit("example-a", "stdout", "任务\n")
	emit("example-a", "stdout", "失败")
	ch <- InstanceEvent{InstanceUUID: "example-a", Type: "stderr", Data: "任务", streamID: 1}
	ch <- InstanceEvent{InstanceUUID: "example-a", Type: "stderr", Data: "失败", streamID: 2}
	emit("example-a", "stderr", "任")
	emit("example-a", "stderr", "务失")
	emit("example-a", "stderr", "败")
	emit("example-a", "stderr", "完成")
	close(ch)
	tr.consumeInstanceEvents(ch)
	var got []model.AlertEvent
	require.NoError(t, db.Find(&got).Error)
	require.Len(t, got, 1)
	require.Equal(t, fmt.Sprintf("实例 #%d 日志命中告警规则 #%d", got[0].TargetID, got[0].RuleID), got[0].Message)
	require.NotContains(t, got[0].DedupKey, "任务失败")
	require.True(t, got[0].Resolved)
}

type exampleEventWorker struct {
	workerpb.WorkerServiceClient
	open func(context.Context) (workerpb.WorkerService_StreamInstanceEventsClient, error)
}

func (w exampleEventWorker) StreamInstanceEvents(ctx context.Context, _ *workerpb.StreamInstanceEventsRequest, _ ...grpc.CallOption) (workerpb.WorkerService_StreamInstanceEventsClient, error) {
	return w.open(ctx)
}

type exampleEventStream struct {
	workerpb.WorkerService_StreamInstanceEventsClient
	recv func() (*workerpb.InstanceEvent, error)
}

func (s exampleEventStream) Recv() (*workerpb.InstanceEvent, error) { return s.recv() }

func TestEventService_UsesReplacementWorkerAfterDisconnect(t *testing.T) {
	pool := cpgrpc.NewClientPool()
	svc := NewEventService(pool)
	defer svc.Stop()
	sub, unsub := svc.Subscribe()
	defer unsub()
	const node = "sample-node"
	current := exampleEventWorker{open: func(ctx context.Context) (workerpb.WorkerService_StreamInstanceEventsClient, error) {
		sent := false
		return exampleEventStream{recv: func() (*workerpb.InstanceEvent, error) {
			if sent {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			sent = true
			return &workerpb.InstanceEvent{InstanceUuid: "sample-server", Type: "stderr", Data: "示例告警"}, nil
		}}, nil
	}}
	pool.SetWorkerClientForTest(node, exampleEventWorker{open: func(context.Context) (workerpb.WorkerService_StreamInstanceEventsClient, error) {
		pool.SetWorkerClientForTest(node, current)
		return nil, io.EOF
	}})
	svc.StartWorkerStream(node)
	select {
	case evt := <-sub:
		require.Equal(t, "示例告警", evt.Data)
		require.Equal(t, "stderr", evt.Type)
	case <-time.After(3 * time.Second):
		t.Fatal("重连后未收到实例输出")
	}
}

func TestTriggers_KeywordAlertOmitsRawOutput(t *testing.T) {
	db := newTriggersTestDB(t)
	inst := &model.Instance{Name: "测试实例", UUID: "sample-console"}
	require.NoError(t, db.Create(inst).Error)
	t.Setenv("JM_TEST_CONSOLE_SINK", "https://example.invalid")
	rule := &model.AlertRule{Name: "检查异常标记", TriggerType: model.AlertTriggerLogKeyword, TargetType: "instance", Enabled: true, Keyword: "异常标记", NotifyType: model.ChannelTypeWebhook, NotifyTarget: "${JM_TEST_CONSOLE_SINK}"}
	require.NoError(t, db.Create(rule).Error)
	var journal, wire bytes.Buffer
	prior := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&journal, nil)))
	t.Cleanup(func() { slog.SetDefault(prior) })
	dispatcher := NewAlertDispatcher(db)
	dispatcher.notifier.client.Transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		_, err := io.Copy(&wire, req.Body)
		return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, err
	})
	tr := NewAlertEventTriggers(db, dispatcher, nil, nil)
	// 相邻行可能在同一次进程回调中到达。长中文正文的第 200 字节落在多字节字符内。
	for _, text := range []string{"前行私密示例\n异常", "标记" + strings.Repeat("界", 100) + "\n后行私密示例"} {
		tr.handleLogLine(InstanceEvent{InstanceUUID: inst.UUID, Type: "stdout", Data: text})
	}
	var got []model.AlertEvent
	require.NoError(t, db.Find(&got).Error)
	require.Len(t, got, 1)
	msg := fmt.Sprintf("实例 #%d 日志命中告警规则 #%d", inst.ID, rule.ID)
	require.Equal(t, msg, got[0].Message)
	require.Equal(t, fmt.Sprintf("log_keyword:%d:%d", rule.ID, inst.ID), got[0].DedupKey)
	for _, output := range []string{got[0].Message, journal.String(), wire.String()} {
		require.True(t, utf8.ValidString(output))
		require.Contains(t, output, msg)
		require.NotContains(t, output, rule.Keyword)
		require.NotContains(t, output, "私密示例")
		require.NotContains(t, output, "界")
		require.NotContains(t, output, "\uFFFD")
	}
}

func TestTriggers_DroppedConsoleChunkClearsPartialKeyword(t *testing.T) {
	db := newTriggersTestDB(t)
	tr := NewAlertEventTriggers(db, NewAlertDispatcher(db), nil, nil)
	inst := &model.Instance{Name: "测试实例", UUID: "example"}
	require.NoError(t, db.Create(inst).Error)
	require.NoError(t, db.Create(&model.AlertRule{Name: "检查日志", TriggerType: model.AlertTriggerLogKeyword, TargetType: "instance", Enabled: true, Keyword: "任务失败"}).Error)
	events := NewEventService(nil)
	defer events.Stop()
	slow, unsub := events.Subscribe()
	defer unsub()
	publish := func(data string) {
		events.broadcast(InstanceEvent{InstanceUUID: inst.UUID, Type: "stdout", Data: data})
	}
	for range cap(slow) - 1 {
		events.refreshInstance(inst.UUID)
	}
	publish("任务")
	publish("已结束")
	// 第一块尚在队列尾部，不能在发送方提前清空状态。
	<-slow
	publish("失败")
	unsub()
	tr.consumeInstanceEvents(slow)
	var count int64
	require.NoError(t, db.Model(&model.AlertEvent{}).Count(&count).Error)
	require.Zero(t, count)
	// 仍应接收后续连续的分块。
	fast, cancel := events.Subscribe()
	publish("任务")
	publish("失败")
	cancel()
	tr.consumeInstanceEvents(fast)
	require.NoError(t, db.Model(&model.AlertEvent{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}
