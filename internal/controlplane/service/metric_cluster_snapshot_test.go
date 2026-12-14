package service

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// seedNodeMetric 经真实写入路径（Ingest）追加一条节点级样本。
func seedNodeMetric(t *testing.T, svc *MetricService, node, key, unit string, ts time.Time, v *float64) {
	t.Helper()
	require.NoError(t, svc.Ingest([]Sample{{
		NodeUUID: node, Scope: model.MetricScopeNode,
		MetricKey: key, Unit: unit, TS: ts, Value: v,
	}}))
}

// newClusterSnapshotSvc 建带 nodes 表的测试服务（快照需按 uuid 补节点名）。
func newClusterSnapshotSvc(t *testing.T) *MetricService {
	t.Helper()
	svc := newMetricSvc(t)
	require.NoError(t, svc.db.AutoMigrate(&model.Node{}))
	return svc
}

// seedSnapshotNode 写入一个测试节点（只需 uuid+name 供快照补名）。
func seedSnapshotNode(t *testing.T, svc *MetricService, uuid, name string) {
	t.Helper()
	require.NoError(t, svc.db.Create(&model.Node{
		UUID: uuid, Name: name, Host: "127.0.0.1", GRPCPort: 9100, WSPort: 9101, Secret: "s-" + uuid,
	}).Error)
}

// TestMetric_ClusterSnapshot_TakesLatestSampleBeforeAt 核心语义：
// 每条序列取 `ts <= at` 的最近一拍，at 之后的样本不得混入。
func TestMetric_ClusterSnapshot_TakesLatestSampleBeforeAt(t *testing.T) {
	svc := newClusterSnapshotSvc(t)
	base := metricBase()
	now := base.Add(time.Hour) // 原始样本仍在保留期内

	// n1：at 前两拍（10 → 20），at 后一拍（99 不得取）。
	seedNodeMetric(t, svc, "n1", model.MetricNodeCPUPct, "pct", base.Add(-30*time.Minute), fp(10))
	seedNodeMetric(t, svc, "n1", model.MetricNodeCPUPct, "pct", base.Add(-10*time.Minute), fp(20))
	seedNodeMetric(t, svc, "n1", model.MetricNodeCPUPct, "pct", base.Add(10*time.Minute), fp(99))
	seedSnapshotNode(t, svc, "n1", "节点一")

	at := base
	snaps, err := svc.clusterSnapshotAt(now, at)
	require.NoError(t, err)
	require.Len(t, snaps, 1)
	require.Equal(t, "n1", snaps[0].NodeUUID)
	require.Equal(t, "节点一", snaps[0].NodeName)
	require.NotNil(t, snaps[0].CPUPct)
	require.Equal(t, 20.0, *snaps[0].CPUPct, "取 at 前最近一拍（20），不是最早的 10、也不是 at 后的 99")
	require.NotNil(t, snaps[0].SampledAt)
	require.True(t, snaps[0].SampledAt.Equal(base.Add(-10*time.Minute)), "sampledAt 应是被取中那拍的样本时刻")
}

// TestMetric_ClusterSnapshot_PerNodeBreakdown 多节点×多指标一次拆齐：
// 四指标按节点聚合到一行，缺测指标为 nil 而非 0。
func TestMetric_ClusterSnapshot_PerNodeBreakdown(t *testing.T) {
	svc := newClusterSnapshotSvc(t)
	base := metricBase()
	now := base.Add(time.Hour)

	// n1 四指标齐全；n2 只有 cpu（load/mem 缺测 → nil）。
	for _, seed := range []struct {
		key  string
		unit string
		v    float64
	}{
		{model.MetricNodeCPUPct, "pct", 55},
		{model.MetricNodeLoad, "load", 2.5},
		{model.MetricNodeMemUsed, "bytes", 8 << 20},
		{model.MetricNodeMemTotal, "bytes", 16 << 20},
	} {
		seedNodeMetric(t, svc, "n1", seed.key, seed.unit, base.Add(-time.Minute), fp(seed.v))
	}
	seedNodeMetric(t, svc, "n2", model.MetricNodeCPUPct, "pct", base.Add(-time.Minute), fp(30))
	seedSnapshotNode(t, svc, "n1", "节点一")
	seedSnapshotNode(t, svc, "n2", "节点二")

	snaps, err := svc.clusterSnapshotAt(now, base)
	require.NoError(t, err)
	require.Len(t, snaps, 2)
	// 按 node_uuid 稳定排序。
	require.Equal(t, "n1", snaps[0].NodeUUID)
	require.Equal(t, "n2", snaps[1].NodeUUID)

	n1 := snaps[0]
	require.Equal(t, 55.0, *n1.CPUPct)
	require.Equal(t, 2.5, *n1.LoadPct)
	require.Equal(t, float64(8<<20), *n1.MemUsedBytes)
	require.Equal(t, float64(16<<20), *n1.MemTotalBytes)

	n2 := snaps[1]
	require.Equal(t, 30.0, *n2.CPUPct)
	require.Nil(t, n2.LoadPct, "n2 未上报 load → nil（缺测），不是 0")
	require.Nil(t, n2.MemUsedBytes)
	require.Nil(t, n2.MemTotalBytes)
}

// TestMetric_ClusterSnapshot_SkipsNullSamples NULL 缺测拍不得作为「最近一拍」，
// 应跨过它取更早的非空拍（与 latestSum 的缺测语义一致）。
func TestMetric_ClusterSnapshot_SkipsNullSamples(t *testing.T) {
	svc := newClusterSnapshotSvc(t)
	base := metricBase()
	now := base.Add(time.Hour)

	seedNodeMetric(t, svc, "n1", model.MetricNodeCPUPct, "pct", base.Add(-20*time.Minute), fp(42))
	seedNodeMetric(t, svc, "n1", model.MetricNodeCPUPct, "pct", base.Add(-5*time.Minute), nil) // 缺测拍更晚
	seedSnapshotNode(t, svc, "n1", "节点一")

	snaps, err := svc.clusterSnapshotAt(now, base)
	require.NoError(t, err)
	require.Len(t, snaps, 1)
	require.Equal(t, 42.0, *snaps[0].CPUPct, "跨过 NULL 缺测拍取更早的非空拍")
}

// TestMetric_ClusterSnapshot_ReplayedSameTSPicksLastWrite 同 (series, ts) 多行（心跳重放）
// 取最后写入者——与 latestSum 的 B-1 修复同口径。
func TestMetric_ClusterSnapshot_ReplayedSameTSPicksLastWrite(t *testing.T) {
	svc := newClusterSnapshotSvc(t)
	base := metricBase()
	now := base.Add(time.Hour)

	seedNodeMetric(t, svc, "n1", model.MetricNodeCPUPct, "pct", base.Add(-time.Minute), fp(10))
	seedNodeMetric(t, svc, "n1", model.MetricNodeCPUPct, "pct", base.Add(-time.Minute), fp(20)) // 同刻重放修正值
	seedSnapshotNode(t, svc, "n1", "节点一")

	snaps, err := svc.clusterSnapshotAt(now, base)
	require.NoError(t, err)
	require.Len(t, snaps, 1)
	require.Equal(t, 20.0, *snaps[0].CPUPct, "同刻重放取最后写入的 20，不是 10，也不是两行重复计入")
}

// TestMetric_ClusterSnapshot_TierSelection 保留期内优先取原始读数，过期后只取已结束桶的末值。
func TestMetric_ClusterSnapshot_TierSelection(t *testing.T) {
	svc := newClusterSnapshotSvc(t)
	base := metricBase()
	seedSnapshotNode(t, svc, "n1", "节点一")

	// 造一条序列：base 时 10、base+1m 时 20、base+6m 时 40。
	seedNodeMetric(t, svc, "n1", model.MetricNodeCPUPct, "pct", base, fp(10))
	seedNodeMetric(t, svc, "n1", model.MetricNodeCPUPct, "pct", base.Add(time.Minute), fp(20))
	seedNodeMetric(t, svc, "n1", model.MetricNodeCPUPct, "pct", base.Add(6*time.Minute), fp(40))
	// 卷积：now=base+70min → [base,+5m)、[+5m,+10m) 两桶完结进 5m 档，[base,+1h) 进 1h 档。
	require.NoError(t, svc.RollupAndPurge(base.Add(70*time.Minute)))

	for _, tc := range []struct {
		age, offset time.Duration
		res         string
		want        float64
	}{
		{48 * time.Hour, time.Minute, "raw", 20},
		{60 * time.Hour, 5 * time.Minute, "5m", 20}, // 第一桶的均值为 15
		{40 * 24 * time.Hour, time.Hour, "1h", 40},
	} {
		at := base.Add(tc.offset)
		now := at.Add(tc.age)
		require.NoError(t, svc.RollupAndPurge(now))
		snaps, err := svc.clusterSnapshotAt(now, at)
		require.NoError(t, err)
		require.Len(t, snaps, 1)
		require.Equal(t, tc.want, *snaps[0].CPUPct)
		require.Equal(t, tc.res, snapshotFields(t, snaps[0])["resolution"])
		require.Equal(t, at, *snaps[0].SampledAt)
	}
	for _, c := range []struct {
		age time.Duration
		res string
	}{
		{48 * time.Hour, "raw"}, {48*time.Hour + time.Nanosecond, "5m"},
		{30 * 24 * time.Hour, "5m"}, {30*24*time.Hour + time.Nanosecond, "1h"},
	} {
		require.Equal(t, c.res, snapshotResolutionAt(base.Add(c.age), base))
	}
}

// TestMetric_ClusterSnapshot_NoSeriesBeforeAt at 之前完全没有样本的节点不出现在结果里——
// 不能用「回退到最新」兜底，那会把「当时还没接入」误报成「当时在跑」。
func TestMetric_ClusterSnapshot_NoSeriesBeforeAt(t *testing.T) {
	svc := newClusterSnapshotSvc(t)
	base := metricBase()
	now := base.Add(time.Hour)

	// n1 的所有样本都在 at 之后。
	seedNodeMetric(t, svc, "n1", model.MetricNodeCPUPct, "pct", base.Add(10*time.Minute), fp(50))
	seedSnapshotNode(t, svc, "n1", "节点一")

	snaps, err := svc.clusterSnapshotAt(now, base)
	require.NoError(t, err)
	require.Empty(t, snaps, "at 前无样本的节点不出现（当时还没接入，不能误报）")
}

// TestMetric_ClusterSnapshot_UnknownNodeNameEmpty 序列存在但 nodes 表查不到（节点已归档删除）
// 时名留空但条目保留——历史快照场景「节点当时存在、现已下线」是常态。
func TestMetric_ClusterSnapshot_UnknownNodeNameEmpty(t *testing.T) {
	svc := newClusterSnapshotSvc(t)
	base := metricBase()
	now := base.Add(time.Hour)

	seedNodeMetric(t, svc, "ghost", model.MetricNodeCPUPct, "pct", base.Add(-time.Minute), fp(33))
	// 故意不 seedSnapshotNode：模拟节点已不在 nodes 表。

	snaps, err := svc.clusterSnapshotAt(now, base)
	require.NoError(t, err)
	require.Len(t, snaps, 1)
	require.Equal(t, "ghost", snaps[0].NodeUUID)
	require.Empty(t, snaps[0].NodeName, "节点名查不到时留空（前端回退显示 uuid），条目仍保留")
	require.Equal(t, 33.0, *snaps[0].CPUPct)
}

// seedSnapshotInstance 写入一个测试实例（快照玩家分布需按 uuid 补名与数值 ID）。
func seedSnapshotInstance(t *testing.T, svc *MetricService, uuid, name string) model.Instance {
	t.Helper()
	require.NoError(t, svc.db.AutoMigrate(&model.Instance{}))
	inst := model.Instance{
		UUID: uuid, NodeID: 1, Name: name,
		Type: "minecraft_java", ProcessType: "direct",
		StartCommand: "java -jar server.jar", Status: model.InstanceStatusRunning,
	}
	require.NoError(t, svc.db.Create(&inst).Error)
	return inst
}

// playerSampleAt 实例级 players_online 样本（count 单位）。
func playerSampleAt(nodeUUID, instUUID string, ts time.Time, v float64) Sample {
	return Sample{
		NodeUUID: nodeUUID, InstanceID: instUUID, Scope: model.MetricScopeInstance,
		MetricKey: model.MetricInstPlayersOnline, Unit: "count", TS: ts, Value: fp(v),
	}
}

// TestMetric_ClusterSnapshotPlayers_TakesLatestBeforeAt 核心语义：
// 每实例取 `ts <= at` 的最近一拍玩家数，at 之后的不混入；按人数降序。
func TestMetric_ClusterSnapshotPlayers_TakesLatestBeforeAt(t *testing.T) {
	svc := newMetricSvc(t)
	base := metricBase()
	now := base.Add(time.Hour) // raw 档

	instA := seedSnapshotInstance(t, svc, "uuid-a", "alpha")
	instB := seedSnapshotInstance(t, svc, "uuid-b", "bravo")

	require.NoError(t, svc.Ingest([]Sample{
		playerSampleAt("node-1", "uuid-a", base.Add(-20*time.Minute), 30),
		playerSampleAt("node-1", "uuid-a", base.Add(-5*time.Minute), 62), // at 前最近一拍
		playerSampleAt("node-1", "uuid-a", base.Add(10*time.Minute), 99), // at 之后，不得取
		playerSampleAt("node-1", "uuid-b", base.Add(-5*time.Minute), 18),
	}))

	players, err := svc.clusterSnapshotPlayersAt(now, base)
	require.NoError(t, err)
	require.Len(t, players, 2)
	// 降序：62 人的 alpha 在前。
	require.Equal(t, instA.ID, players[0].InstanceID)
	require.Equal(t, "alpha", players[0].Name)
	require.Equal(t, 62.0, players[0].Players, "取 at 前最近一拍（62），不是最早的 30、也不是 at 后的 99")
	require.True(t, players[0].SampledAt.Equal(base.Add(-5*time.Minute)))
	require.Equal(t, instB.ID, players[1].InstanceID)
	require.Equal(t, 18.0, players[1].Players)
}

// TestMetric_ClusterSnapshotPlayers_OneRowPerInstance 实例换节点残留双序列时只占一行，
// 取样本时刻最新的那段（同一测量的先后两段，不求和不求均值）。
func TestMetric_ClusterSnapshotPlayers_OneRowPerInstance(t *testing.T) {
	svc := newMetricSvc(t)
	base := metricBase()
	now := base.Add(time.Hour)

	instA := seedSnapshotInstance(t, svc, "uuid-a", "alpha")

	require.NoError(t, svc.Ingest([]Sample{
		// 旧节点序列：最后一拍停在 base-30m（迁移前）。
		playerSampleAt("node-old", "uuid-a", base.Add(-30*time.Minute), 50),
		// 新节点序列：base-5m 有更新的一拍。
		playerSampleAt("node-new", "uuid-a", base.Add(-5*time.Minute), 62),
	}))

	players, err := svc.clusterSnapshotPlayersAt(now, base)
	require.NoError(t, err)
	require.Len(t, players, 1, "同一实例的多条序列必须归并为一行")
	require.Equal(t, instA.ID, players[0].InstanceID)
	require.Equal(t, 62.0, players[0].Players, "取样本时刻最新的那段（新节点），不是旧段的 50、也不是相加/平均")
}

// TestMetric_ClusterSnapshotPlayers_ReverseMigrationOrder 反向验证：
// 旧序列反而有更新拍时（迁移回滚/时钟差），同样取最新拍者，与节点新旧无关。
func TestMetric_ClusterSnapshotPlayers_ReverseMigrationOrder(t *testing.T) {
	svc := newMetricSvc(t)
	base := metricBase()
	now := base.Add(time.Hour)

	seedSnapshotInstance(t, svc, "uuid-a", "alpha")

	require.NoError(t, svc.Ingest([]Sample{
		playerSampleAt("node-new", "uuid-a", base.Add(-30*time.Minute), 62),
		playerSampleAt("node-old", "uuid-a", base.Add(-5*time.Minute), 41),
	}))

	players, err := svc.clusterSnapshotPlayersAt(now, base)
	require.NoError(t, err)
	require.Len(t, players, 1)
	require.Equal(t, 41.0, players[0].Players, "只认样本时刻新旧，不认节点名字新旧")
}

// TestMetric_ClusterSnapshotPlayers_NoSampleBeforeAt at 之前无样本的实例不进榜——
// 「当时 0 人」只能由真实 0 值样本表达，不能用无数据伪造。
func TestMetric_ClusterSnapshotPlayers_NoSampleBeforeAt(t *testing.T) {
	svc := newMetricSvc(t)
	base := metricBase()
	now := base.Add(time.Hour)

	seedSnapshotInstance(t, svc, "uuid-a", "alpha")
	seedSnapshotInstance(t, svc, "uuid-b", "bravo")

	require.NoError(t, svc.Ingest([]Sample{
		// uuid-a 的样本全在 at 之后；uuid-b 在 at 前有真实 0 值样本。
		playerSampleAt("node-1", "uuid-a", base.Add(10*time.Minute), 40),
		playerSampleAt("node-1", "uuid-b", base.Add(-5*time.Minute), 0),
	}))

	players, err := svc.clusterSnapshotPlayersAt(now, base)
	require.NoError(t, err)
	require.Len(t, players, 1)
	require.Equal(t, "uuid-b", players[0].InstanceUUID)
	require.Equal(t, 0.0, players[0].Players, "真实 0 值样本能进榜（当时确实 0 人）")
}

// TestMetric_ClusterSnapshotPlayers_NoInstanceRowDropped 序列在但实例行查不到时整条掉落
// （不伪造名字）——实际几乎不会发生（实例是软删），防御语义锁定。
func TestMetric_ClusterSnapshotPlayers_NoInstanceRowDropped(t *testing.T) {
	svc := newMetricSvc(t)
	require.NoError(t, svc.db.AutoMigrate(&model.Instance{}))
	base := metricBase()
	now := base.Add(time.Hour)

	require.NoError(t, svc.Ingest([]Sample{
		playerSampleAt("node-1", "ghost-uuid", base.Add(-5*time.Minute), 25),
	}))

	players, err := svc.clusterSnapshotPlayersAt(now, base)
	require.NoError(t, err)
	require.Empty(t, players, "实例行不存在时条目掉落，不伪造名字")
}

// TestMetric_ClusterSnapshotPlayers_LimitAndOrder Top N 截断与降序稳定性。
func TestMetric_ClusterSnapshotPlayers_LimitAndOrder(t *testing.T) {
	svc := newMetricSvc(t)
	base := metricBase()
	now := base.Add(time.Hour)

	samples := make([]Sample, 0, 12)
	for i := 0; i < 12; i++ {
		uuid := "uuid-" + string(rune('a'+i))
		seedSnapshotInstance(t, svc, uuid, "inst-"+string(rune('a'+i)))
		samples = append(samples, playerSampleAt("node-1", uuid, base.Add(-time.Minute), float64(i)))
	}
	require.NoError(t, svc.Ingest(samples))

	players, err := svc.clusterSnapshotPlayersAt(now, base)
	require.NoError(t, err)
	require.Len(t, players, clusterSnapshotPlayerLimit, "12 个实例应截断到 Top N")
	for i := 1; i < len(players); i++ {
		require.GreaterOrEqual(t, players[i-1].Players, players[i].Players, "必须按人数降序")
	}
	require.Equal(t, 11.0, players[0].Players, "最多的是 11 人那个实例")
}

// snapshotFields 检查实际序列化字段，尤其是可用性为假时字段也必须存在。
func snapshotFields(t *testing.T, value any) map[string]any {
	t.Helper()
	data, err := json.Marshal(value)
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, json.Unmarshal(data, &fields))
	return fields
}

// TestMetric_ClusterSnapshot_Cutoff 跨档复现同桶后半段新节点、新实例及较晚读数提前出现的问题。
func TestMetric_ClusterSnapshot_Cutoff(t *testing.T) {
	for _, tc := range []struct {
		res      string
		age, end time.Duration
	}{
		{"raw", 12 * time.Hour, 5 * time.Minute},
		{"5m", 60 * time.Hour, 5 * time.Minute},
		{"1h", 40 * 24 * time.Hour, time.Hour},
	} {
		t.Run(tc.res, func(t *testing.T) {
			svc := newClusterSnapshotSvc(t)
			base := metricBase()
			now, at := base.Add(tc.age), base.Add(2*time.Minute)
			end := base.Add(tc.end)
			before, after := base.Add(time.Minute), end.Add(-time.Minute)
			seedSnapshotInstance(t, svc, "i1", "已有服")
			seedSnapshotInstance(t, svc, "i2", "稍后开服")
			require.NoError(t, svc.Ingest([]Sample{
				cpuSample("n1", before, fp(10)), cpuSample("n1", after, fp(99)), cpuSample("n2", after, fp(98)),
				playerSampleAt("n1", "i1", before, 3), playerSampleAt("n1", "i1", after, 88), playerSampleAt("n2", "i2", after, 87),
			}))
			require.NoError(t, svc.RollupAndPurge(base.Add(2*time.Hour)))
			require.NoError(t, svc.RollupAndPurge(now))
			t.Logf("写入 %s CPU=10 玩家=3，%s CPU=99 玩家=88，新增 n2、i2", before, after)
			check := func(cutoff time.Time, count int, cpu, online float64, stamp time.Time) {
				t.Helper()
				nodes, err := svc.clusterSnapshotAt(now, cutoff)
				require.NoError(t, err)
				players, err := svc.clusterSnapshotPlayersAt(now, cutoff)
				require.NoError(t, err)
				data, err := json.Marshal([]any{nodes, players})
				require.NoError(t, err)
				t.Logf("查询 %s，节点与玩家 %s", cutoff, data)
				assert.Len(t, nodes, count)
				assert.Len(t, players, count)
				if count == 0 || len(nodes) == 0 || len(players) == 0 {
					return
				}
				assert.Equal(t, "n1", nodes[0].NodeUUID)
				assert.Equal(t, "i1", players[0].InstanceUUID)
				assert.Equal(t, cpu, *nodes[0].CPUPct)
				assert.Equal(t, online, players[0].Players)
				assert.Equal(t, tc.res, snapshotFields(t, nodes[0])["resolution"])
				assert.Equal(t, tc.res, snapshotFields(t, players[0])["resolution"])
				assert.Equal(t, stamp, *nodes[0].SampledAt)
				assert.Equal(t, stamp, players[0].SampledAt)
			}
			if tc.res == "raw" {
				check(at, 1, 10, 3, before)
				check(after, 2, 99, 88, after)
			} else {
				check(at, 0, 0, 0, time.Time{})
				check(end.Add(-time.Nanosecond), 0, 0, 0, time.Time{})
				check(end, 2, 99, 88, end)
			}
		})
	}
}

// TestMetric_ClusterSnapshot_PreviousBucket 当前桶未结束时，应返回上个完整桶的末值及其时间上界。
func TestMetric_ClusterSnapshot_PreviousBucket(t *testing.T) {
	svc := newClusterSnapshotSvc(t)
	base := metricBase()
	seedSnapshotInstance(t, svc, "i", "已有服")
	for _, offset := range []time.Duration{-3 * time.Minute, -time.Minute, 4 * time.Minute} {
		ts := base.Add(offset)
		v := 10 + offset.Minutes()
		require.NoError(t, svc.Ingest([]Sample{cpuSample("n", ts, fp(v)), playerSampleAt("n", "i", ts, v)}))
	}
	at := base.Add(2 * time.Minute).In(time.FixedZone("UTC+8", 8*3600))
	for _, age := range []time.Duration{60 * time.Hour, 40 * 24 * time.Hour} {
		now := base.Add(age)
		require.NoError(t, svc.RollupAndPurge(now))
		nodes, err := svc.clusterSnapshotAt(now, at)
		require.NoError(t, err)
		players, err := svc.clusterSnapshotPlayersAt(now, at)
		require.NoError(t, err)
		require.Len(t, nodes, 1)
		require.Len(t, players, 1)
		t.Logf("距今 %s，查询 %s，节点 CPU %.0f、玩家 %.0f，时间上界 %s、%s", age, at.UTC(), *nodes[0].CPUPct, players[0].Players, *nodes[0].SampledAt, players[0].SampledAt)
		assert.Equal(t, 9.0, *nodes[0].CPUPct)
		assert.Equal(t, 9.0, players[0].Players)
		assert.Equal(t, base, *nodes[0].SampledAt)
		assert.Equal(t, base, players[0].SampledAt)
	}
}

// TestMetric_ClusterSnapshot_RetentionEdge 用真实清理线验证窄窗回退，查询时间不早于清理时间。
func TestMetric_ClusterSnapshot_RetentionEdge(t *testing.T) {
	for _, tc := range []struct {
		name, primary, fallback   string
		retention, offset, window time.Duration
	}{
		{"48h", "raw", "5m", 48 * time.Hour, 0, 5 * time.Minute},
		// 5m 按桶起点清理，在清理线本身不可能同时保留已结束的 5m 桶。
		{"30d", "5m", "1h", 30 * 24 * time.Hour, 0, time.Hour},
		{"30d-mixed", "5m", "1h", 30 * 24 * time.Hour, 10 * time.Minute, time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := newClusterSnapshotSvc(t)
			base := metricBase()
			cutoff := base.Add(2 * time.Minute)
			now := cutoff.Add(tc.retention)
			at := cutoff.Add(tc.offset)
			old, future := base.Add(-time.Minute), at.Add(30*time.Second)
			a := seedSnapshotInstance(t, svc, "a", "a")
			b := seedSnapshotInstance(t, svc, "b", "b")
			seedSnapshotInstance(t, svc, "future", "future")
			seedSnapshotInstance(t, svc, "moved", "moved")
			samples := []Sample{
				cpuSample("a", old, fp(10)), playerSampleAt("a", "a", old, 3),
				cpuSample("future", future, fp(99)), playerSampleAt("future", "future", future, 88),
			}
			mixed := tc.primary == "raw" || tc.offset > 0
			fineTS, fineStamp := cutoff, cutoff
			if tc.offset > 0 {
				fineTS, fineStamp = base.Add(6*time.Minute), base.Add(10*time.Minute)
			}
			if mixed {
				// 同一节点已有细档 CPU，粗档负载不能拼进来。实例跨节点后也要整行选档。
				seedNodeMetric(t, svc, "b", model.MetricNodeLoad, "load", old, fp(13))
				samples = append(samples,
					cpuSample("b", old, fp(80)), playerSampleAt("a", "b", old, 80),
					cpuSample("b", fineTS, fp(27)), playerSampleAt("b", "b", fineTS, 7),
					cpuSample("b", future, fp(98)), playerSampleAt("b", "b", future, 87),
				)
			}
			// 最新桶同桶迁服冲突，无论发生在首选档还是回退档，都不能用更粗或更旧的值遮盖。
			conflict := old.Add(-time.Minute)
			if tc.offset > 0 {
				conflict = fineTS
				samples = append(samples, playerSampleAt("a", "moved", old, 12))
			}
			samples = append(samples, playerSampleAt("a", "moved", conflict, 80), playerSampleAt("b", "moved", conflict.Add(time.Minute), 3))
			require.NoError(t, svc.Ingest(samples))
			require.NoError(t, svc.RollupAndPurge(now))
			var remaining int64
			if tc.primary == "raw" {
				require.NoError(t, svc.db.Model(&model.MetricSampleRaw{}).Where("ts < ?", cutoff).Count(&remaining).Error)
			} else {
				require.NoError(t, svc.db.Model(&model.MetricRollup5m{}).Where("bucket_ts < ?", cutoff).Count(&remaining).Error)
			}
			require.Zero(t, remaining)
			nodes, err := svc.clusterSnapshotAt(now, at)
			require.NoError(t, err)
			players, err := svc.clusterSnapshotPlayersAt(now, at)
			require.NoError(t, err)
			data, err := json.Marshal([]any{nodes, players})
			require.NoError(t, err)
			t.Logf("清理时间与查询 now=%s，%s 清理线=%s，线前剩余 %d 行，at=%s，未来样本=%s，节点与玩家 %s", now, tc.primary, cutoff, remaining, at, future, data)
			wantNodes := []NodeSnapshot{{NodeUUID: "a", CPUPct: fp(10), SampledAt: &base, Resolution: tc.fallback}}
			wantPlayers := []PlayerInstanceSnapshot{{InstanceID: a.ID, InstanceUUID: a.UUID, Name: a.Name, Players: 3, SampledAt: base, Resolution: tc.fallback}}
			if mixed {
				wantNodes = append(wantNodes, NodeSnapshot{NodeUUID: "b", CPUPct: fp(27), SampledAt: &fineStamp, Resolution: tc.primary})
				wantPlayers = append([]PlayerInstanceSnapshot{{InstanceID: b.ID, InstanceUUID: b.UUID, Name: b.Name, Players: 7, SampledAt: fineStamp, Resolution: tc.primary}}, wantPlayers...)
			}
			assert.Equal(t, wantNodes, nodes)
			assert.Equal(t, wantPlayers, players)

			// 刚好离开一个粗桶宽度的窗口后，停更对象继续沿用首选档的原规则。
			outside := cutoff.Add(tc.window)
			nodes, err = svc.clusterSnapshotAt(now, outside)
			require.NoError(t, err)
			players, err = svc.clusterSnapshotPlayersAt(now, outside)
			require.NoError(t, err)
			for _, node := range nodes {
				assert.NotEqual(t, "a", node.NodeUUID)
				assert.Equal(t, tc.primary, node.Resolution)
			}
			for _, player := range players {
				assert.NotEqual(t, "a", player.InstanceUUID)
				assert.Equal(t, tc.primary, player.Resolution)
			}
		})
	}
}

// TestMetric_ClusterSnapshotPlayers_Migration 迁移后同桶多序列不能靠扫描顺序或桶的写入顺序判新旧。
func TestMetric_ClusterSnapshotPlayers_Migration(t *testing.T) {
	svc := newClusterSnapshotSvc(t)
	base := metricBase()
	seedSnapshotInstance(t, svc, "moved", "迁移服")
	require.NoError(t, svc.Ingest([]Sample{
		playerSampleAt("a-old", "moved", base.Add(time.Minute), 80),
		playerSampleAt("b-new", "moved", base.Add(4*time.Minute), 3),
		playerSampleAt("a-old", "moved", base.Add(12*time.Minute), 11),
	}))
	at := base.Add(6 * time.Minute)
	for _, age := range []time.Duration{12 * time.Hour, 60 * time.Hour, 40 * 24 * time.Hour} {
		now := base.Add(age)
		require.NoError(t, svc.RollupAndPurge(now))
		cutoff := at
		if age > 30*24*time.Hour {
			cutoff = base.Add(time.Hour)
		}
		players, err := svc.clusterSnapshotPlayersAt(now, cutoff)
		require.NoError(t, err)
		t.Logf("同桶迁移 80 → 3，距今 %s，查询 %s，结果 %+v", age, cutoff, players)
		if age <= 48*time.Hour {
			require.Len(t, players, 1)
			assert.Equal(t, 3.0, players[0].Players)
			assert.Equal(t, base.Add(4*time.Minute), players[0].SampledAt)
		} else {
			assert.Empty(t, players, "原始拍已过期，同桶多序列末值冲突时无法恢复先后")
		}
		if age == 60*time.Hour {
			players, err = svc.clusterSnapshotPlayersAt(now, base.Add(15*time.Minute))
			require.NoError(t, err)
			require.Len(t, players, 1)
			assert.Equal(t, 11.0, players[0].Players, "后续完整桶已能确定唯一读数")
		}
	}
}

// TestMetric_ClusterSnapshotPlayers_EqualRollup 聚合档多序列读数一致时，保留真实的零人记录。
func TestMetric_ClusterSnapshotPlayers_EqualRollup(t *testing.T) {
	svc := newMetricSvc(t)
	base := metricBase()
	seedSnapshotInstance(t, svc, "moved", "迁移服")
	require.NoError(t, svc.Ingest([]Sample{
		playerSampleAt("n1", "moved", base.Add(time.Minute), 0),
		playerSampleAt("n2", "moved", base.Add(2*time.Minute), 0),
	}))
	for _, age := range []time.Duration{60 * time.Hour, 40 * 24 * time.Hour} {
		now := base.Add(age)
		require.NoError(t, svc.RollupAndPurge(now))
		players, err := svc.clusterSnapshotPlayersAt(now, base.Add(time.Hour))
		require.NoError(t, err)
		require.Len(t, players, 1)
		require.Zero(t, players[0].Players)
	}
}

// TestMetric_ClusterSnapshotPlayers_EqualTime 同一时刻在两条序列间反复重放修正，取非空写入中编号最大的一条。
func TestMetric_ClusterSnapshotPlayers_EqualTime(t *testing.T) {
	svc := newMetricSvc(t)
	at := metricBase()
	seedSnapshotInstance(t, svc, "moved", "迁移服")
	for i, node := range []string{"a", "b", "a"} {
		value := float64(i + 1)
		require.NoError(t, svc.Ingest([]Sample{playerSampleAt(node, "moved", at, value)}))
		players, err := svc.clusterSnapshotPlayersAt(at, at)
		require.NoError(t, err)
		require.Len(t, players, 1)
		assert.Equal(t, value, players[0].Players)
	}
}

// TestMetric_ClusterSnapshot_ProcessReplay 重放应在截断前取同一进程最后写入的值，不挤掉同拍其他进程。
func TestMetric_ClusterSnapshot_ProcessReplay(t *testing.T) {
	svc := newMetricSvc(t)
	at := metricBase()
	seedSnapshotInstance(t, svc, "i", "重放服")
	for _, cpu := range []float64{99, 40} {
		require.NoError(t, svc.IngestProcessMetrics("n", []*workerpb.ProcessMetricSample{
			{InstanceUuid: "i", Pid: 345, CpuAvailable: true, CpuPercent: cpu},
			{InstanceUuid: "i", Pid: 346, CpuAvailable: true, CpuPercent: 8},
		}, at))
	}
	require.NoError(t, svc.IngestProcessMetrics("n", []*workerpb.ProcessMetricSample{
		{InstanceUuid: "i", Pid: 345, CpuAvailable: true, CpuPercent: 90},
	}, at.Add(time.Second)))
	procs, err := svc.QueryProcessTop(ProcessTopQuery{At: at, Sort: "cpu", Limit: 2})
	require.NoError(t, err)
	require.Len(t, procs, 2)
	t.Logf("同拍重放后取前二，进程 %d、%d，CPU %.0f、%.0f", procs[0].PID, procs[1].PID, procs[0].CPUPercent, procs[1].CPUPercent)
	assert.Equal(t, int32(345), procs[0].PID)
	assert.Equal(t, 40.0, procs[0].CPUPercent)
	assert.Equal(t, int32(346), procs[1].PID)
}

// TestMetric_ClusterSnapshot_ProcessAvailability 缺测与真实零值分别编码并按主指标可用性排序。
func TestMetric_ClusterSnapshot_ProcessAvailability(t *testing.T) {
	svc := newMetricSvc(t)
	at := metricBase()
	seedSnapshotInstance(t, svc, "i", "缺测服")
	require.NoError(t, svc.IngestProcessMetrics("n", []*workerpb.ProcessMetricSample{
		{InstanceUuid: "i", Pid: 222},
		{InstanceUuid: "i", Pid: 333, CpuAvailable: true, RssAvailable: true},
		{InstanceUuid: "i", Pid: 444, CpuAvailable: true, CpuPercent: 8, ReadBytesPerSec: 1},
		{InstanceUuid: "i", Pid: 555, RssAvailable: true, RssBytes: 8},
	}, at))
	for _, c := range []struct {
		sort string
		top  int32
	}{{"cpu", 444}, {"memory", 555}, {"io", 444}} {
		procs, err := svc.QueryProcessTop(ProcessTopQuery{At: at, Sort: c.sort})
		require.NoError(t, err)
		require.Len(t, procs, 4)
		data, err := json.Marshal(procs)
		require.NoError(t, err)
		t.Logf("按 %s 排序，历史进程 %s", c.sort, data)
		assert.Equal(t, c.top, procs[0].PID)
		assert.Equal(t, int32(333), procs[1].PID)
		for _, p := range procs {
			fields := snapshotFields(t, p)
			assert.Equal(t, p.PID == 333 || p.PID == 444, fields["cpuAvailable"])
			assert.Equal(t, p.PID == 333 || p.PID == 555, fields["rssAvailable"])
		}
	}
}

// TestMetric_ClusterSnapshot_SoftDeletedInstance 软删除后仍可辨认历史读数归属，同时标出实例当前已删除。
func TestMetric_ClusterSnapshot_SoftDeletedInstance(t *testing.T) {
	svc := newClusterSnapshotSvc(t)
	inst := seedSnapshotInstance(t, svc, "deleted", "已下线服")
	at := time.Now().UTC().Add(-time.Minute)
	require.NoError(t, svc.Ingest([]Sample{playerSampleAt("n", inst.UUID, at, 42)}))
	require.NoError(t, svc.IngestProcessMetrics("n", []*workerpb.ProcessMetricSample{
		{InstanceUuid: inst.UUID, Pid: 345, CpuAvailable: true, CpuPercent: 6},
	}, at))
	for _, deleted := range []bool{false, true} {
		if deleted {
			require.NoError(t, svc.db.Delete(&inst).Error)
		}
		players, err := svc.ClusterSnapshotPlayersAt(at)
		require.NoError(t, err)
		procs, err := svc.QueryProcessTop(ProcessTopQuery{At: at})
		require.NoError(t, err)
		require.Len(t, procs, 1)
		t.Logf("软删除=%t，实例 %d，玩家 %+v，进程实例编号 %d", deleted, inst.ID, players, procs[0].InstanceID)
		assert.Equal(t, inst.ID, procs[0].InstanceID)
		require.Len(t, players, 1)
		assert.Equal(t, inst.ID, players[0].InstanceID)
		assert.Equal(t, inst.Name, players[0].Name)
		assert.Equal(t, 42.0, players[0].Players)
		for _, value := range []any{players[0], procs[0]} {
			fields := snapshotFields(t, value)
			if deleted {
				assert.Equal(t, true, fields["instanceDeleted"])
			} else {
				assert.NotContains(t, fields, "instanceDeleted")
			}
		}
	}
}
