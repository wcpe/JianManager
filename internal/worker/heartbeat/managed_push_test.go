package heartbeat

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/wcpe/JianManager/internal/platform/directprobe"
	"github.com/wcpe/JianManager/internal/worker/metrics"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 端到端验证：托管推送帧 -> 存储 -> 心跳采集可用的快照。
//
// 走的是生产完全相同的路径：ws 侧解析出的 Metrics JSON
// → metrics.ProbeSnapshotFromPushed（含秒→毫秒换算）
// → heartbeat.PushedSnapshotStore().Store
// → heartbeat 的采集前提判定（这是真机上“托管实例指标全空”的根因所在）。
func TestManagedPushReachesHeartbeatStore(t *testing.T) {
	const instanceUUID = "170d8d98-c236-420c-a990-f8d572f8ca16"
	// 探针 MetricSnapshotFrame.metrics 的真实投影（单位：mspt 是秒）
	const metricsJSON = `{"tps":19.8,"msptAvg":0.0234,"playersOnline":3,
		"heapUsed":1191000000,"heapMax":4294967296,"threads":212,
		"cpuLoad":0.35,"uptimeSeconds":3600.5,"gcCountTotal":42,"gcTimeMillis":1250}`

	snap, ok := metrics.ProbeSnapshotFromPushed(json.RawMessage(metricsJSON))
	if !ok {
		t.Fatal("推送载荷应能解析")
	}
	PushedSnapshotStore().Store(instanceUUID, snap)
	t.Cleanup(func() { PushedSnapshotStore().Forget(instanceUUID) })

	got, found := PushedSnapshotStore().Load(instanceUUID)
	if !found {
		t.Fatal("心跳存储里应能读到刚写入的快照")
	}
	if got.TPS != 19.8 {
		t.Fatalf("TPS 应为 19.8，实际 %v", got.TPS)
	}
	// 0.0234 秒 = 23.4 毫秒（漏换算会让面板小一千倍）
	if got.MSPTAvgMillis < 23.39 || got.MSPTAvgMillis > 23.41 {
		t.Fatalf("MSPT 应为 23.4 毫秒，实际 %v", got.MSPTAvgMillis)
	}
	if got.PlayersOnline != 3 {
		t.Fatalf("在线人数应为 3，实际 %d", got.PlayersOnline)
	}
}

func TestObservedRegionHeartbeatRoundTrip(t *testing.T) {
	const id = "observed-push"
	// 模拟延迟到达的帧，只有外层 payload.ts 携带秒时间，心跳读取不应刷新它。
	ts := time.Now().Add(-2 * time.Minute).Unix()
	frame := `{"tps":19,"observedRegions":[{"worldName":"w","foliaRegionId":1,"regionSequence":2,"observed":true,"entityCount":0,"msptP95":21.5}],"observedRegionWorlds":[{"worldName":"w","activeRegions":1,"msptAvg":15.5}]}`
	probe, ok := metrics.ProbeSnapshotFromPushedFrame(json.RawMessage(frame), ts)
	require.True(t, ok)
	PushedSnapshotStore().Store(id, probe)
	t.Cleanup(func() { PushedSnapshotStore().Forget(id) })
	states := []process.InstanceSnapshot{{UUID: id, State: "RUNNING"}}
	samples := collectInstanceMetrics(states)
	require.Len(t, samples, 1)
	wire, err := proto.Marshal(samples[0])
	require.NoError(t, err)
	var got workerpb.InstanceMetricSample
	require.NoError(t, proto.Unmarshal(wire, &got))
	assert.False(t, got.ProbeAvailable, "旧区域证据仍可诊断，但过期 TPS 不得重新写成当前值")
	assert.Zero(t, got.Tps)
	assert.Empty(t, got.Worlds, "区域汇总不能污染原有世界时序")
	s := got.ObservedRegionSnapshot
	require.NotNil(t, s)
	assert.Equal(t, "stale", s.Freshness)
	assert.Equal(t, ts*1000, s.CollectedAtMs)
	require.Len(t, s.Regions, 1)
	assert.Nil(t, s.Regions[0].PlayerCount)
	assert.Equal(t, proto.Int32(0), s.Regions[0].EntityCount)
	assert.Equal(t, proto.Float64(21.5), s.Regions[0].MsptP95)
	require.Len(t, s.Worlds, 1)
	assert.Equal(t, proto.Float64(15.5), s.Worlds[0].MsptAvg)
	PushedSnapshotStore().Forget(id)
	assert.Empty(t, collectInstanceMetrics(states), "断开后不得重复发送上次区域数据")
}

func TestObservedRegionHeartbeatNodeBudget(t *testing.T) {
	var rows []string
	world := strings.Repeat("w", directprobe.MaxRegionWorldBytes)
	for i := range directprobe.MaxObservedRegions {
		rows = append(rows, fmt.Sprintf(`{"worldName":%q,"foliaRegionId":%d,"regionSequence":1,"observed":true,"sampleCount":5}`, world, i))
	}
	probe, ok := metrics.ProbeSnapshotFromPushedFrame(json.RawMessage(`{"tps":18,"observedRegions":[`+strings.Join(rows, ",")+`]}`), time.Now().Unix())
	require.True(t, ok)
	var states []process.InstanceSnapshot
	for i := range 80 {
		id := fmt.Sprintf("observed-batch-%d", i)
		states = append(states, process.InstanceSnapshot{UUID: id, State: "RUNNING"})
		PushedSnapshotStore().Store(id, probe)
		t.Cleanup(func() { PushedSnapshotStore().Forget(id) })
	}
	req := &workerpb.HeartbeatRequest{InstanceMetrics: collectInstanceMetrics(states)}
	require.Len(t, req.InstanceMetrics, len(states))
	withRegions := proto.Size(req)
	var full, trimmed int
	for _, sm := range req.InstanceMetrics {
		assert.Equal(t, 18.0, sm.Tps, "节点总预算只能裁剪区域明细")
		if sm.ObservedRegionSnapshot.GetTruncated() {
			trimmed++
		} else if len(sm.ObservedRegionSnapshot.GetRegions()) > 0 {
			full++
		}
		sm.ObservedRegionSnapshot = nil
	}
	assert.Positive(t, full)
	assert.Positive(t, trimmed)
	assert.LessOrEqual(t, withRegions-proto.Size(req), 256<<10)
}

func TestManagedPushNoRejuvenation(t *testing.T) {
	const id = "expired-metrics"
	store := PushedSnapshotStore()
	defer store.Forget(id)
	inst := []process.InstanceSnapshot{{UUID: id, State: "RUNNING"}}
	raw := []byte(fmt.Sprintf(`{"timestampMs":%d,"tps":20,"playersOnline":9,"processCpuCores":1}`, time.Now().Add(-10*time.Minute).UnixMilli()))
	snap, ok := metrics.ProbeSnapshotFromPushedFrame(raw, time.Now().Unix())
	require.True(t, ok)
	for range 2 {
		store.Store(id, snap)
		samples := collectInstanceMetrics(inst)
		require.Len(t, samples, 1)
		require.False(t, samples[0].ProbeAvailable)
		require.False(t, samples[0].PlayersOnlineAvailable)
		require.Nil(t, samples[0].ProcessCpuFraction)
		require.Zero(t, samples[0].Tps)
	}
	fresh, ok := metrics.ProbeSnapshotFromPushedFrame([]byte(`{"tps":19}`), time.Now().Unix())
	require.True(t, ok)
	store.Store(id, fresh)
	store.Store(id, snap)
	samples := collectInstanceMetrics(inst)
	require.Len(t, samples, 1)
	require.Equal(t, 19.0, samples[0].Tps)
	require.False(t, samples[0].PlayersOnlineAvailable)
	require.Zero(t, samples[0].PlayersOnline)
}
