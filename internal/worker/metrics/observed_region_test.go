package metrics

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
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestParseServerProbeMetrics_ObservedRegions(t *testing.T) {
	snap := parseServerProbeMetrics(`
serverprobe_folia_observed_region_players{world="world",folia_region_id="12",region="4",observed="true",chunk_x="10",chunk_z="-4"} 1
serverprobe_folia_observed_region_entities{world="world",folia_region_id="12",region="4",observed="true",chunk_x="10",chunk_z="-4"} 23
serverprobe_folia_observed_region_chunks{world="world",folia_region_id="12",region="4",observed="true",chunk_x="10",chunk_z="-4"} 49
serverprobe_folia_observed_region_samples{world="world",folia_region_id="12",region="4",observed="true",chunk_x="10",chunk_z="-4"} 120
serverprobe_folia_observed_region_tps{world="world",folia_region_id="12",region="4",observed="true",chunk_x="10",chunk_z="-4",quantile="avg"} 19.8
serverprobe_folia_observed_region_tps{world="world",folia_region_id="12",region="4",observed="true",chunk_x="10",chunk_z="-4",quantile="p95"} 18.4
serverprobe_folia_observed_region_tps{world="world",folia_region_id="12",region="4",observed="true",chunk_x="10",chunk_z="-4",quantile="p99"} 17.9
serverprobe_folia_observed_region_mspt_seconds{world="world",folia_region_id="12",region="4",observed="true",chunk_x="10",chunk_z="-4",quantile="avg"} 0.0125
serverprobe_folia_observed_region_mspt_seconds{world="world",folia_region_id="12",region="4",observed="true",chunk_x="10",chunk_z="-4",quantile="p95"} 0.018
serverprobe_folia_observed_region_mspt_seconds{world="world",folia_region_id="12",region="4",observed="true",chunk_x="10",chunk_z="-4",quantile="p99"} 0.022
serverprobe_folia_observed_region_players{world="world_nether",folia_region_id="7",region="9",observed="true",chunk_x="-3",chunk_z="6"} 2
`)

	require.Len(t, snap.ObservedRegions, 2)
	region := snap.ObservedRegions[0]
	assert.Equal(t, "world", region.WorldName)
	assert.Equal(t, int64(12), region.FoliaRegionID)
	assert.Equal(t, int64(4), region.RegionSequence)
	assert.True(t, region.Observed)
	encoded, err := json.Marshal(region)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "centerChunk")
	line, ok := parsePromLine(`serverprobe_folia_observed_region_players{world="w",chunk_x="1",chunk_z="2",region="3"} 2`)
	require.True(t, ok)
	assert.NotContains(t, line.labels, "chunk_x")
	assert.NotContains(t, line.labels, "chunk_z")
	assert.Equal(t, "3", line.labels["region"])
	assert.Equal(t, proto.Int32(1), region.PlayerCount)
	assert.Equal(t, proto.Int32(23), region.EntityCount)
	assert.Equal(t, proto.Int32(49), region.ChunkCount)
	assert.Equal(t, proto.Int64(120), region.SampleCount)
	assert.Nil(t, region.LastSeenMs, "Prometheus 未提供最近 tick 时刻")
	require.NotNil(t, region.TPSAvg)
	require.NotNil(t, region.TPSP95)
	require.NotNil(t, region.TPSP99)
	require.NotNil(t, region.MSPTAvgMillis)
	require.NotNil(t, region.MSPTP95Millis)
	require.NotNil(t, region.MSPTP99Millis)
	assert.InDelta(t, 19.8, *region.TPSAvg, 0.001)
	assert.InDelta(t, 18.4, *region.TPSP95, 0.001)
	assert.InDelta(t, 17.9, *region.TPSP99, 0.001)
	assert.InDelta(t, 12.5, *region.MSPTAvgMillis, 0.001)
	assert.InDelta(t, 18.0, *region.MSPTP95Millis, 0.001)
	assert.InDelta(t, 22.0, *region.MSPTP99Millis, 0.001)

	assert.Equal(t, "world_nether", snap.ObservedRegions[1].WorldName)
	assert.Equal(t, int64(7), snap.ObservedRegions[1].FoliaRegionID)
}

func TestProbeSnapshotFromPushed_ObservedRegionsPreservesMissingValues(t *testing.T) {
	// 坐标不属于本地模型，即便它们的类型变化也不能导致整行被丢弃。
	raw := json.RawMessage(`{"tps":20,"observedRegions":[{"worldName":"world","foliaRegionId":12,"regionSequence":4,"observed":true,"centerChunkX":"ignored","centerChunkZ":{},"playerCount":1,"entityCount":23,"chunkCount":49,"sampleCount":120,"tpsAvg":19.8,"msptAvg":12.5,"lastSeenMs":1766188800000}]}`)

	snap, ok := ProbeSnapshotFromPushed(raw)
	require.True(t, ok)
	require.Len(t, snap.ObservedRegions, 1)
	region := snap.ObservedRegions[0]
	assert.Equal(t, int64(12), region.FoliaRegionID)
	assert.Equal(t, int64(4), region.RegionSequence)
	assert.Equal(t, proto.Int64(1766188800000), region.LastSeenMs)
	assert.Nil(t, region.TPSP95)
	assert.Nil(t, region.MSPTP95Millis)
	require.NotNil(t, region.MSPTAvgMillis)
	assert.Equal(t, 12.5, *region.MSPTAvgMillis, "区域模型已经使用毫秒，不能再乘一千")
}

func TestObservedRegionPrometheusIdentitiesAndWorlds(t *testing.T) {
	probe := parseServerProbeMetrics(`
serverprobe_tps{platform="BUKKIT",source="FOLIA_GLOBAL_REGION",window="1m"} 19
serverprobe_folia_observed_region_samples{world="a,\"b",folia_region_id="0",region="3",observed="true"} 0
serverprobe_folia_observed_region_players{world="a,\"b",folia_region_id="0",region="2",observed="true"} 2
serverprobe_folia_observed_region_players{world="a,\"b",folia_region_id="0",region="2",observed="true"} 2
serverprobe_folia_observed_region_mspt_seconds{world="a,\"b",folia_region_id="0",region="2",observed="true",quantile="p95"} 0.05
serverprobe_folia_observed_region_entities{world="a,\"b",folia_region_id="0",region="2",observed="true"} -1
serverprobe_folia_observed_region_chunks{world="a,\"b",folia_region_id="0",region="2",observed="true"} 1.25
serverprobe_folia_observed_region_tps{world="a,\"b",folia_region_id="0",region="2",observed="true",quantile="p99"} NaN
serverprobe_folia_observed_region_players{world="w",world="dup",folia_region_id="1",region="2",observed="true"} 1
serverprobe_folia_observed_region_players{world="w",folia_region_id="oops",region="2",observed="true"} 1
serverprobe_folia_observed_region_players{world="w",folia_region_id="1",region="-1",observed="true"} 1
serverprobe_folia_observed_region_players{world="w",folia_region_id="1",region="1",observed="false"} 1
serverprobe_folia_observed_region_players{world="w",folia_region_id="1",region="5"} 1
serverprobe_folia_observed_region_mspt_seconds{world="w",folia_region_id="1",region="1",observed="true",quantile="p75"} 1
serverprobe_folia_observed_region_mspt_seconds{world="w",folia_region_id="1",region="1",observed="true",quantile="p99"} 1e308
serverprobe_folia_observed_world_regions{world="a,\"b"} 2
serverprobe_folia_observed_world_players{world="a,\"b"} 3
serverprobe_folia_observed_world_entities{world="a,\"b"} 0
serverprobe_folia_observed_world_chunks{world="a,\"b"} 5
serverprobe_folia_observed_world_samples{world="a,\"b"} 27
serverprobe_folia_observed_world_tps{world="a,\"b",quantile="p99"} 16
serverprobe_folia_observed_world_mspt_seconds{world="a,\"b",quantile="p95"} 0.012
`)
	snap := Orchestrate(probe, nil, nil).ObservedRegionSnapshot()
	require.NotNil(t, snap)
	assert.Equal(t, "fresh", snap.Freshness)
	assert.Positive(t, snap.CollectedAtMs)
	require.Len(t, snap.Regions, 2)
	r := snap.Regions[0]
	assert.Equal(t, `a,"b`, r.WorldName)
	assert.Equal(t, int64(2), r.RegionSequence)
	assert.Equal(t, proto.Int32(2), r.PlayerCount)
	assert.Equal(t, proto.Float64(50), r.MsptP95)
	assert.Nil(t, r.LastSeenMs)
	assert.Nil(t, r.SampleCount)
	assert.Nil(t, r.EntityCount)
	assert.Nil(t, r.ChunkCount)
	assert.Nil(t, r.TpsP99)
	assert.Equal(t, proto.Int64(0), snap.Regions[1].SampleCount)
	require.Len(t, snap.Worlds, 1)
	w := snap.Worlds[0]
	assert.Equal(t, proto.Int32(2), w.ActiveRegions)
	assert.Equal(t, proto.Int32(3), w.PlayerCount)
	assert.Equal(t, proto.Int32(0), w.EntityCount)
	assert.Equal(t, proto.Int32(5), w.ChunkCount)
	assert.Equal(t, proto.Int64(27), w.SampleCount)
	assert.Equal(t, proto.Float64(16), w.TpsP99)
	assert.Equal(t, proto.Float64(12), w.MsptP95)
	assert.Nil(t, w.MsptAvg)
	assert.Empty(t, probe.Worlds, "区域汇总不能混入全世界指标")
}

func TestObservedRegionStatusAndPushedUseSameModel(t *testing.T) {
	now := time.Now().UnixMilli()
	fields := fmt.Sprintf(`"observedRegions":[{"worldName":"w","foliaRegionId":0,"regionSequence":2,"observed":true,"sampleCount":0,"playerCount":1,"entityCount":null,"chunkCount":0,"lastSeenMs":%d,"tpsAvg":null,"msptAvg":10.5,"msptP95":12,"msptP99":14},{"worldName":"w","regionSequence":1,"observed":true},{"worldName":"w","foliaRegionId":1,"observed":true},{"worldName":"w","foliaRegionId":2,"regionSequence":1,"observed":false}],"observedRegionWorlds":[{"worldName":"w","activeRegions":1,"entityCount":0,"sampleCount":1,"msptP95":17.2,"tpsAvg":0}]`, now-3000)
	fromStatus := ObservedRegionSnapshotFromStatus(json.RawMessage(fmt.Sprintf(`{"latestMetricSnapshot":{"timestampMs":%d,"platform":"BUKKIT","server":{"tick":{"source":"FOLIA_GLOBAL_REGION"},%s}}}`, now, fields)))
	pushed, ok := ProbeSnapshotFromPushed(json.RawMessage(fmt.Sprintf(`{"timestampMs":%d,"msptAvg":0.02,%s}`, now, fields)))
	require.True(t, ok)
	assert.Equal(t, 20.0, pushed.MSPTAvgMillis)
	fromPush := Orchestrate(&pushed, nil, nil).ObservedRegionSnapshot()
	require.True(t, proto.Equal(fromStatus, fromPush))
	require.NotNil(t, fromStatus)
	assert.Equal(t, "fresh", fromStatus.Freshness)
	assert.Equal(t, now, fromStatus.CollectedAtMs)
	require.Len(t, fromStatus.Regions, 1)
	r := fromStatus.Regions[0]
	assert.Equal(t, proto.Int64(now-3000), r.LastSeenMs)
	assert.Equal(t, proto.Int64(0), r.SampleCount)
	assert.Nil(t, r.EntityCount)
	assert.Equal(t, proto.Int32(0), r.ChunkCount)
	assert.Nil(t, r.TpsAvg)
	assert.Equal(t, proto.Float64(10.5), r.MsptAvg)
	assert.Equal(t, proto.Float64(12), r.MsptP95)
	assert.Equal(t, proto.Float64(14), r.MsptP99)
	require.Len(t, fromStatus.Worlds, 1)
	assert.Equal(t, proto.Int32(1), fromStatus.Worlds[0].ActiveRegions)
	assert.Equal(t, proto.Float64(17.2), fromStatus.Worlds[0].MsptP95)
	assert.Equal(t, proto.Float64(0), fromStatus.Worlds[0].TpsAvg)
	assert.Nil(t, fromStatus.Worlds[0].PlayerCount)
	wire, err := proto.Marshal(&workerpb.GetInstanceMetricsResponse{ObservedRegionSnapshot: fromStatus})
	require.NoError(t, err)
	var response workerpb.GetInstanceMetricsResponse
	require.NoError(t, proto.Unmarshal(wire, &response))
	assert.True(t, proto.Equal(fromStatus, response.ObservedRegionSnapshot))
	assert.Nil(t, r.ProtoReflect().Descriptor().Fields().ByName("center_chunk_x"))
	assert.Nil(t, r.ProtoReflect().Descriptor().Fields().ByName("center_chunk_z"))
}

func TestObservedRegionPushNeedsCapabilityEvidence(t *testing.T) {
	now := time.Now().UnixMilli()
	for _, test := range []struct{ title, fields, want string }{
		{"无来源的空数组", `"observedRegions":[],"observedRegionWorlds":[]`, ""},
		{"未知来源的空数组", `"tick":{"source":"UNAVAILABLE"},"observedRegions":[]`, ""},
		{"只有全局区域采样", `"tick":{"source":"FOLIA_GLOBAL_REGION"}`, ""},
		{"区域字段为空值", `"tick":{"source":"FOLIA_GLOBAL_REGION"},"observedRegions":null,"observedRegionWorlds":null`, ""},
		{"明确的空快照", `"tick":{"source":"FOLIA_GLOBAL_REGION"},"observedRegions":[]`, "fresh"},
		{"非区域服", `"tick":{"source":"PAPER_API"},"observedRegions":null`, "not_folia"},
	} {
		t.Run(test.title, func(t *testing.T) {
			pushed, ok := ProbeSnapshotFromPushed(json.RawMessage(fmt.Sprintf(`{"timestampMs":%d,"platform":"BUKKIT",%s}`, now, test.fields)))
			require.True(t, ok)
			snap := Orchestrate(&pushed, nil, nil).ObservedRegionSnapshot()
			status := ObservedRegionSnapshotFromStatus(json.RawMessage(fmt.Sprintf(`{"latestMetricSnapshot":{"timestampMs":%d,"platform":"BUKKIT","server":{%s}}}`, now, test.fields)))
			if test.want == "" {
				assert.Nil(t, snap, "没有区域证据的推送必须允许按需补查")
				assert.Equal(t, "unavailable", status.GetFreshness())
				return
			}
			assert.Equal(t, test.want, snap.GetFreshness())
			assert.True(t, proto.Equal(snap, status))
		})
	}
}

func TestObservedRegionAvailabilityAndExpiration(t *testing.T) {
	assert.Nil(t, Orchestrate(nil, &SLPSnapshot{}, &QuerySnapshot{}).ObservedRegionSnapshot())
	old, ok := ProbeSnapshotFromPushed(json.RawMessage(`{"tps":20}`))
	require.True(t, ok)
	assert.Nil(t, Orchestrate(&old, nil, nil).ObservedRegionSnapshot(), "旧推送无区域字段，按需补查")
	for _, test := range []struct{ text, want string }{
		{`serverprobe_tps{source="PAPER_API",platform="BUKKIT"} 20`, "not_folia"},
		{`serverprobe_proxy_players_online{platform="VELOCITY"} 1`, "not_folia"},
		{`serverprobe_heap_used_bytes{platform="BUNGEE"} 128`, "not_folia"},
		{`serverprobe_tps{source="FOLIA_GLOBAL_REGION",platform="BUKKIT"} 20`, "fresh"},
	} {
		s := Orchestrate(parseServerProbeMetrics(test.text), nil, nil).ObservedRegionSnapshot()
		assert.Equal(t, test.want, s.GetFreshness())
		assert.Empty(t, s.GetRegions())
	}
	now := time.Now().UnixMilli()
	for _, test := range []struct{ body, want string }{
		{`{}`, "unavailable"},
		{`{bad`, "unavailable"},
		{`{"latestMetricSnapshot":null}`, "unavailable"},
		{`{"latestMetricSnapshot":{"platform":"BUNGEE"}}`, "not_folia"},
		{`{"latestMetricSnapshot":{"platform":"BUKKIT","server":{"tick":{"source":"PAPER_API"},"observedRegions":null,"observedRegionWorlds":null}}}`, "not_folia"},
		{`{"latestMetricSnapshot":{"platform":"BUKKIT","server":{"tick":{"source":"PAPER_API"},"observedRegions":[],"observedRegionWorlds":[]}}}`, "not_folia"},
		{fmt.Sprintf(`{"latestMetricSnapshot":{"timestampMs":%d,"platform":"BUKKIT","server":{"tick":{"source":"FOLIA_GLOBAL_REGION"},"observedRegions":[],"observedRegionWorlds":[]}}}`, now), "fresh"},
		{fmt.Sprintf(`{"latestMetricSnapshot":{"timestampMs":%d,"platform":"BUKKIT","server":{"observedRegions":[],"observedRegionWorlds":[]}}}`, now), "unavailable"},
		{fmt.Sprintf(`{"latestMetricSnapshot":{"timestampMs":%d,"platform":"BUKKIT","server":{"tick":{"source":"FOLIA_GLOBAL_REGION"}}}}`, now), "unavailable"},
		{fmt.Sprintf(`{"latestMetricSnapshot":{"timestampMs":%d,"server":{"tick":{"source":"FOLIA_GLOBAL_REGION"},"observedRegions":[]}}}`, now-61000), "stale"},
		{`{"latestMetricSnapshot":{"server":{"tick":{"source":"FOLIA_GLOBAL_REGION"},"observedRegions":[]}}}`, "unavailable"},
	} {
		s := ObservedRegionSnapshotFromStatus(json.RawMessage(test.body))
		assert.Equal(t, test.want, s.GetFreshness(), test.body)
		assert.Empty(t, s.GetRegions())
	}
	pushed, ok := ProbeSnapshotFromPushed(json.RawMessage(fmt.Sprintf(`{"timestampMs":%d,"observedRegions":[{"worldName":"w","foliaRegionId":1,"regionSequence":1,"observed":true,"playerCount":1}]}`, now-61000)))
	require.True(t, ok)
	tel := Orchestrate(&pushed, nil, nil)
	assert.Equal(t, "stale", tel.ObservedRegionSnapshot().GetFreshness())
	assert.Equal(t, now-61000, tel.ObservedRegionSnapshot().GetCollectedAtMs())
}

func TestObservedRegionPushFrameTime(t *testing.T) {
	now := time.Now()
	old := now.Add(-2 * time.Minute).Unix()
	for _, test := range []struct {
		title   string
		inner   string
		seconds int64
		want    string
		wantAt  int64
	}{
		{"延迟两分钟的托管帧", "", old, "stale", old * 1000},
		{"内层时间优先", fmt.Sprintf(`"timestampMs":%d,`, now.UnixMilli()), old, "fresh", now.UnixMilli()},
		{"缺失时间不冒充新鲜", "", 0, "unavailable", 0},
		{"秒转毫秒溢出", "", 1<<63 - 1, "unavailable", 0},
		{"帧时间不是秒", "", now.UnixMilli(), "unavailable", 0},
	} {
		t.Run(test.title, func(t *testing.T) {
			raw := json.RawMessage(`{` + test.inner + `"tps":19,"observedRegions":[{"worldName":"w","foliaRegionId":1,"regionSequence":2,"observed":true,"sampleCount":5}]}`)
			probe, ok := ProbeSnapshotFromPushedFrame(raw, test.seconds)
			require.True(t, ok)
			assert.Equal(t, 19.0, probe.TPS)
			s := Orchestrate(&probe, nil, nil).ObservedRegionSnapshot()
			require.NotNil(t, s)
			assert.Equal(t, test.want, s.Freshness)
			assert.Equal(t, test.wantAt, s.CollectedAtMs)
		})
	}
}

func TestObservedRegionStatusByteBudgetAndReadingAge(t *testing.T) {
	now := time.Now()
	stamp := now.UnixMilli()
	// 超大的无关字段不能占用区域预算；区域数组自身越界时只保留可完整解码的前缀。
	padding := strings.Repeat("x", directprobe.MaxRegionPayloadBytes)
	status := fmt.Sprintf(`{"jvm":{"detail":%q},"latestMetricSnapshot":{"timestampMs":%d,"server":{"tick":{"source":"FOLIA_GLOBAL_REGION"},"observedRegions":[{"worldName":"w","foliaRegionId":12,"regionSequence":1,"observed":true,"sampleCount":0},{"worldName":"w","foliaRegionId":13,"regionSequence":2,"observed":true,"detail":%q}],"observedRegionWorlds":[{"worldName":"w","activeRegions":2}]}}}`, padding, stamp, padding)
	s := ObservedRegionSnapshotFromStatus(json.RawMessage(status))
	require.NotNil(t, s)
	assert.True(t, s.Truncated)
	assert.Equal(t, "fresh", s.Freshness)
	require.Len(t, s.Regions, 1)
	assert.Equal(t, int64(12), s.Regions[0].FoliaRegionId)
	assert.Nil(t, s.Regions[0].LastSeenMs)
	require.Len(t, s.Worlds, 1)
	assert.Equal(t, proto.Int32(2), s.Worlds[0].ActiveRegions)
	// 读同一份缓存，过了保鲜窗口必须变陈旧，不能重置时间或反向污染此前响应。
	d := observedRegionData{freshness: "fresh", collectedAtMs: stamp}
	assert.Equal(t, "fresh", d.snapshot(now.Add(directprobe.ObservedRegionTTL)).Freshness)
	assert.Equal(t, "stale", d.snapshot(now.Add(directprobe.ObservedRegionTTL+time.Millisecond)).Freshness)
	assert.Equal(t, "fresh", d.freshness)
}

func TestObservedRegionBounds(t *testing.T) {
	var text strings.Builder
	var rows, worlds []string
	for i := range directprobe.MaxObservedRegions + 10 {
		fmt.Fprintf(&text, "serverprobe_folia_observed_region_players{world=\"w\",folia_region_id=\"%d\",region=\"1\",observed=\"true\"} 1\n", i)
		fmt.Fprintf(&text, "serverprobe_folia_observed_world_regions{world=\"w%d\"} 2\n", i)
		rows = append(rows, fmt.Sprintf(`{"worldName":"w","foliaRegionId":%d,"regionSequence":1,"observed":true,"playerCount":1}`, i))
		worlds = append(worlds, fmt.Sprintf(`{"worldName":"w%d","activeRegions":2}`, i))
	}
	text.WriteString(`serverprobe_folia_observed_region_samples{world="w",folia_region_id="0",region="1",observed="true"} 40`)
	prom := Orchestrate(parseServerProbeMetrics(text.String()), nil, nil).ObservedRegionSnapshot()
	pushed, ok := ProbeSnapshotFromPushedFrame(json.RawMessage(`{"observedRegions":[`+strings.Join(rows, ",")+`],"observedRegionWorlds":[`+strings.Join(worlds, ",")+`]}`), time.Now().Unix())
	require.True(t, ok)
	for _, snap := range []*workerpb.ObservedRegionSnapshot{prom, Orchestrate(&pushed, nil, nil).ObservedRegionSnapshot()} {
		require.NotNil(t, snap)
		assert.True(t, snap.Truncated)
		assert.Len(t, snap.Regions, directprobe.MaxObservedRegions)
		assert.Len(t, snap.Worlds, directprobe.MaxObservedRegions)
		assert.LessOrEqual(t, proto.Size(snap), directprobe.MaxRegionPayloadBytes)
	}
	assert.Equal(t, proto.Int64(40), prom.Regions[0].SampleCount, "达到上限后仍要补齐已接纳的序列")
	long := strings.Repeat("界", 43)
	bounded := strings.Repeat("w", directprobe.MaxRegionWorldBytes)
	for _, name := range []string{long, strings.Repeat("x", 8192), bounded} {
		snap := parseServerProbeMetrics(fmt.Sprintf(`serverprobe_folia_observed_region_players{world=%q,folia_region_id="0",region="1",observed="true"} 1`, name))
		pushed, ok := ProbeSnapshotFromPushedFrame(json.RawMessage(fmt.Sprintf(`{"observedRegions":[{"worldName":%q,"foliaRegionId":0,"regionSequence":1,"observed":true,"playerCount":1}]}`, name)), time.Now().Unix())
		require.True(t, ok)
		for _, probe := range []*ProbeSnapshot{snap, &pushed} {
			s := Orchestrate(probe, nil, nil).ObservedRegionSnapshot()
			require.NotNil(t, s)
			if len(name) > directprobe.MaxRegionWorldBytes {
				assert.True(t, s.Truncated)
				assert.Empty(t, s.Regions)
			} else {
				assert.False(t, s.Truncated)
				assert.Len(t, s.Regions, 1)
			}
		}
	}
}
