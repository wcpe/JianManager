package metrics

import (
	"fmt"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// realProbeMetrics 取自真机：真 Paper 1.21 + ServerProbe 0.1.0 的 /metrics 实际输出片段
// （真机复验时 curl http://127.0.0.1:9940/metrics 抓取）。
const realProbeMetrics = `# TYPE serverprobe_heap_used_bytes gauge
serverprobe_heap_used_bytes{serverId="8e95e963-5eaa-4378-8ff7-67edaad2f0a1",platform="BUKKIT"} 391380736
serverprobe_heap_max_bytes{serverId="8e95e963-5eaa-4378-8ff7-67edaad2f0a1",platform="BUKKIT"} 2147483648
# TYPE serverprobe_gc_count_total counter
serverprobe_gc_count_total{serverId="8e95e963-5eaa-4378-8ff7-67edaad2f0a1",platform="BUKKIT",gc="G1 Young Generation"} 16
serverprobe_threads{serverId="8e95e963-5eaa-4378-8ff7-67edaad2f0a1",platform="BUKKIT"} 59
serverprobe_threads_daemon{serverId="8e95e963-5eaa-4378-8ff7-67edaad2f0a1",platform="BUKKIT"} 34
serverprobe_system_cpu_load{serverId="8e95e963-5eaa-4378-8ff7-67edaad2f0a1",platform="BUKKIT"} 0.0785627748256803
serverprobe_uptime_seconds{serverId="8e95e963-5eaa-4378-8ff7-67edaad2f0a1",platform="BUKKIT"} 112.706
serverprobe_tps{serverId="8e95e963-5eaa-4378-8ff7-67edaad2f0a1",platform="BUKKIT",window="1m"} 20.03641193799071
serverprobe_tps{serverId="8e95e963-5eaa-4378-8ff7-67edaad2f0a1",platform="BUKKIT",window="5m"} 20.00727179639017
serverprobe_tps{serverId="8e95e963-5eaa-4378-8ff7-67edaad2f0a1",platform="BUKKIT",window="15m"} 20.00242334472774
serverprobe_mspt_seconds{serverId="8e95e963-5eaa-4378-8ff7-67edaad2f0a1",platform="BUKKIT",quantile="avg"} 6.011021099999999E-4
serverprobe_mspt_seconds{serverId="8e95e963-5eaa-4378-8ff7-67edaad2f0a1",platform="BUKKIT",quantile="p99"} 0.0011893000000000001
serverprobe_players_online{serverId="8e95e963-5eaa-4378-8ff7-67edaad2f0a1",platform="BUKKIT"} 7
serverprobe_world_loaded_chunks{serverId="8e95e963-5eaa-4378-8ff7-67edaad2f0a1",platform="BUKKIT",world="world"} 49
serverprobe_world_entities{serverId="8e95e963-5eaa-4378-8ff7-67edaad2f0a1",platform="BUKKIT",world="world"} 84
serverprobe_world_tile_entities{serverId="8e95e963-5eaa-4378-8ff7-67edaad2f0a1",platform="BUKKIT",world="world"} 2
serverprobe_world_loaded_chunks{serverId="8e95e963-5eaa-4378-8ff7-67edaad2f0a1",platform="BUKKIT",world="world_nether"} 12
`

// TestParseServerProbeMetrics_RealSample 用真机 /metrics 样本验证解析：TPS 取 1m 窗口、MSPT 取 avg 转毫秒、
// 在线人数、堆内存、线程、CPU、按世界负载等均正确提取。
func TestParseServerProbeMetrics_RealSample(t *testing.T) {
	snap := parseServerProbeMetrics(realProbeMetrics)
	require.NotNil(t, snap)

	assert.InDelta(t, 20.0364, snap.TPS, 0.001, "TPS 取 window=1m")
	assert.InDelta(t, 0.6011, snap.MSPTAvgMillis, 0.001, "MSPT avg 由秒转毫秒")
	assert.Equal(t, int32(7), snap.PlayersOnline)
	assert.Equal(t, int64(391380736), snap.HeapUsedBytes)
	assert.Equal(t, int64(2147483648), snap.HeapMaxBytes)
	assert.Equal(t, int32(59), snap.Threads)
	assert.InDelta(t, 0.07856, snap.SystemCPULoad, 0.0001)
	assert.InDelta(t, 112.706, snap.UptimeSeconds, 0.001)

	require.Contains(t, snap.Worlds, "world")
	assert.Equal(t, int64(49), snap.Worlds["world"].LoadedChunks)
	assert.Equal(t, int64(84), snap.Worlds["world"].Entities)
	assert.Equal(t, int64(2), snap.Worlds["world"].TileEntities)
	assert.Equal(t, int64(12), snap.Worlds["world_nether"].LoadedChunks)

	// GC：真机样本只有 serverprobe_gc_count_total{gc="G1 Young Generation"}=16。
	assert.Equal(t, int64(16), snap.GCCountTotal)
	assert.InDelta(t, 0, snap.GCTimeMillis, 0.0001)
}

// TestParseServerProbeMetrics_GC 覆盖 GC 跨收集器累加与耗时秒→毫秒。
func TestParseServerProbeMetrics_GC(t *testing.T) {
	snap := parseServerProbeMetrics(realProbeMetrics + `# TYPE serverprobe_gc_count_total counter
serverprobe_gc_count_total{gc="G1 Old Generation"} 3
serverprobe_gc_count_total{gc="G1 Young Generation"} 17
serverprobe_gc_time_seconds_total{gc="G1 Young Generation"} 1.5
serverprobe_gc_time_seconds_total{gc="G1 Old Generation"} 0.25
`)
	// 累加：Young(16+17) + Old(3) = 36
	assert.Equal(t, int64(36), snap.GCCountTotal)
	// 秒→毫秒：(1.5 + 0.25) * 1000 = 1750
	assert.InDelta(t, 1750, snap.GCTimeMillis, 0.001)
}

// TestParseServerProbeMetrics_ProxyFallback 代理端无 players_online，用 proxy_players_online 回退。
func TestParseServerProbeMetrics_ProxyFallback(t *testing.T) {
	snap := parseServerProbeMetrics(`serverprobe_proxy_players_online{serverId="p",platform="BUNGEE"} 42` + "\n")
	assert.Equal(t, int32(42), snap.PlayersOnline)
}

// TestParsePromLine 覆盖带 label 与无 label 两种行，以及非法行。
func TestParsePromLine(t *testing.T) {
	s, ok := parsePromLine(`serverprobe_tps{window="1m"} 20.5`)
	require.True(t, ok)
	assert.Equal(t, "serverprobe_tps", s.name)
	assert.Equal(t, "1m", s.labels["window"])
	assert.InDelta(t, 20.5, s.value, 0.0001)

	s2, ok2 := parsePromLine(`serverprobe_uptime_seconds 99`)
	require.True(t, ok2)
	assert.Equal(t, "serverprobe_uptime_seconds", s2.name)
	assert.InDelta(t, 99, s2.value, 0.0001)

	_, ok3 := parsePromLine(`# HELP something`)
	assert.False(t, ok3)
}

// TestParseServerProbeMetrics_GCNoDoubleCount （S2）同名变体多收集器继续累加，
// 但不同命名变体并存时只认首个命中的（避免同一份耗时重复累加、成倍放大 GC 占用）。
func TestParseServerProbeMetrics_GCNoDoubleCount(t *testing.T) {
	// ① 同变体多收集器：仍应累加。
	same := parseServerProbeMetrics(`serverprobe_gc_time_seconds_total{gc="G1 Young Generation"} 1.5
serverprobe_gc_time_seconds_total{gc="G1 Old Generation"} 0.25
`)
	assert.InDelta(t, 1750, same.GCTimeMillis, 0.001, "同变体多收集器需继续累加")

	// ② 秒变体在前、毫秒变体在后：只认秒变体（首条命中）。
	mixed := parseServerProbeMetrics(`serverprobe_gc_time_seconds_total{gc="A"} 2
serverprobe_gc_time_millis_total{gc="A"} 2000
`)
	assert.InDelta(t, 2000, mixed.GCTimeMillis, 0.001, "异变体不得重复累加")

	// ③ 毫秒变体在前、秒变体在后：只认毫秒变体。
	mixed2 := parseServerProbeMetrics(`serverprobe_gc_time_ms_total{gc="A"} 2000
serverprobe_gc_time_seconds_total{gc="A"} 2
`)
	assert.InDelta(t, 2000, mixed2.GCTimeMillis, 0.001, "异变体不得重复累加")
}

func TestInstanceCPURejectsHostAndPreservesZero(t *testing.T) {
	for _, tc := range []struct {
		data string
		want float64
	}{
		{`{"cpuLoad":0.95,"processCpuLoad":0.12}`, -1},
		{`{"cpuLoad":0.95}`, -1},
		{`{"processCpuLoad":0}`, -1},
		{`{"processCpuLoad":-1}`, -1},
		{`{"processCpuLoad":1.5}`, -1},
		{`{"processCpuCores":0,"processCpuLoad":0.99}`, 0},
		{`{"processCpuCores":1,"processCpuLoad":1}`, 1 / float64(runtime.NumCPU())},
		{`{"processCpuCores":-1}`, -1},
	} {
		snap, ok := ProbeSnapshotFromPushed([]byte(tc.data))
		require.True(t, ok)
		assert.Equal(t, tc.want, Orchestrate(&snap, nil, nil).CPULoad, tc.data)
	}
	host := parseServerProbeMetrics("serverprobe_system_cpu_load 0.95")
	assert.Equal(t, -1.0, Orchestrate(host, nil, nil).CPULoad)
	assert.Equal(t, -1.0, host.TPS)
	assert.Equal(t, -1.0, host.MSPTAvgMillis)
}

func TestInstanceCPURejectsQuotaRelativeLoad(t *testing.T) {
	for _, tc := range []struct {
		usage *float64
		want  float64
	}{
		{nil, -1}, {new(-1.0), -1}, {new(0.0), 0}, {new(1.0), 0.125}, {new(2.5), 0.3125}, {new(8.0), 1}, {new(9.0), -1},
	} {
		require.Equal(t, tc.want, cpuFractionFromCores(tc.usage, 8))
	}
	legacy := parseServerProbeMetrics("serverprobe_process_cpu_load 1.0")
	require.Nil(t, Orchestrate(legacy, nil, nil).ProcessCPUFraction())
	current := parseServerProbeMetrics("serverprobe_process_cpu_cores 1.0\nserverprobe_process_cpu_load 1.0")
	require.Equal(t, new(1/float64(runtime.NumCPU())), Orchestrate(current, nil, nil).ProcessCPUFraction())
}

func TestProbeAgeAtConsumption(t *testing.T) {
	now := time.Now().Truncate(time.Millisecond)
	snap, ok := ProbeSnapshotFromPushedFrame([]byte(fmt.Sprintf(`{"timestampMs":%d,"tps":20,"playersOnline":1,"processCpuCores":1}`, now.UnixMilli())), now.Add(time.Minute).Unix())
	require.True(t, ok)
	require.True(t, orchestrateAt(&snap, nil, nil, now.Add(probeMetricTTL-time.Millisecond)).ProbeAvailable)
	for _, age := range []time.Duration{probeMetricTTL, 10 * time.Minute, 11 * time.Minute} {
		tel := orchestrateAt(&snap, &SLPSnapshot{PlayersOnline: 7}, nil, now.Add(age))
		require.False(t, tel.ProbeAvailable)
		require.Nil(t, tel.ProcessCPUFraction())
		require.EqualValues(t, 7, tel.PlayersOnline)
	}
	httpSnap := parseServerProbeMetrics(fmt.Sprintf("serverprobe_snapshot_timestamp_seconds %d\nserverprobe_tps 20", now.Add(-time.Hour).Unix()))
	require.False(t, Orchestrate(httpSnap, nil, nil).ProbeAvailable)
}

func TestProbeMissingCountDoesNotOverrideDirectProbes(t *testing.T) {
	pushed, ok := ProbeSnapshotFromPushed([]byte(`{"tps":20}`))
	require.True(t, ok)
	for _, probe := range []*ProbeSnapshot{&pushed, parseServerProbeMetrics("serverprobe_tps 20"), parseServerProbeMetrics("serverprobe_players_online NaN")} {
		require.False(t, Orchestrate(probe, nil, nil).PlayersOnlineAvailable)
		slp := Orchestrate(probe, &SLPSnapshot{PlayersOnline: 7}, nil)
		require.True(t, slp.PlayersOnlineAvailable)
		require.EqualValues(t, 7, slp.PlayersOnline)
		query := Orchestrate(probe, nil, &QuerySnapshot{PlayersOnline: 6, PlayersOnlineAvailable: true})
		require.EqualValues(t, 6, query.PlayersOnline)
	}
	zero, ok := ProbeSnapshotFromPushed([]byte(`{"playersOnline":0}`))
	require.True(t, ok)
	for _, probe := range []*ProbeSnapshot{&zero, parseServerProbeMetrics("serverprobe_players_online 0\nserverprobe_proxy_players_online 5")} {
		tel := Orchestrate(probe, &SLPSnapshot{PlayersOnline: 7}, nil)
		require.True(t, tel.PlayersOnlineAvailable)
		require.Zero(t, tel.PlayersOnline)
	}
}

func TestProbeAgeHTTPRepeatedBody(t *testing.T) {
	const text = "serverprobe_snapshot_timestamp_seconds 1700000000.125\nserverprobe_process_cpu_cores 1\nserverprobe_players_online 9\nserverprobe_tps 20\n"
	collected := time.UnixMilli(1700000000125)
	for _, elapsed := range []time.Duration{time.Second, 90 * time.Second, 10 * time.Minute} {
		snapshot := parseServerProbeMetrics(text)
		require.Equal(t, collected, snapshot.sampledAt)
		tel := orchestrateAt(snapshot, nil, nil, collected.Add(elapsed))
		if elapsed < 90*time.Second {
			require.True(t, tel.ProbeAvailable)
			require.NotNil(t, tel.ProcessCPUFraction())
			require.True(t, tel.PlayersOnlineAvailable)
			require.Equal(t, 20.0, tel.TPS)
		} else {
			require.False(t, tel.ProbeAvailable)
			require.Nil(t, tel.ProcessCPUFraction())
			require.False(t, tel.PlayersOnlineAvailable)
			require.Zero(t, tel.TPS)
		}
	}
}
