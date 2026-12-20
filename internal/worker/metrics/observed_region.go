package metrics

import (
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	"github.com/wcpe/JianManager/internal/platform/directprobe"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 区域和世界的性能值均来自探针，不能用区域均值再算世界分位，也不能回填全局指标。
// 所有读数保留缺测位，真实的零次采样和没有样本数字段并不等价。
type observedReadings struct {
	WorldName     string   `json:"worldName"`
	PlayerCount   *int32   `json:"playerCount"`
	EntityCount   *int32   `json:"entityCount"`
	ChunkCount    *int32   `json:"chunkCount"`
	SampleCount   *int64   `json:"sampleCount"`
	TPSAvg        *float64 `json:"tpsAvg"`
	TPSP95        *float64 `json:"tpsP95"`
	TPSP99        *float64 `json:"tpsP99"`
	MSPTAvgMillis *float64 `json:"msptAvg"`
	MSPTP95Millis *float64 `json:"msptP95"`
	MSPTP99Millis *float64 `json:"msptP99"`
}

// ObservedRegionStat 以探针提供的运行期身份区分合并和拆分，不采集中心区块坐标。
type ObservedRegionStat struct {
	observedReadings
	FoliaRegionID  int64  `json:"foliaRegionId"`
	RegionSequence int64  `json:"regionSequence"`
	Observed       bool   `json:"observed"`
	LastSeenMs     *int64 `json:"lastSeenMs"`
}

// ObservedRegionWorldStat 与普通世界负载分开，表示该世界已观测区域的汇总。
type ObservedRegionWorldStat struct {
	observedReadings
	ActiveRegions *int32 `json:"activeRegions"`
}

type observedRegionKey struct {
	world        string
	id, sequence int64
}

type observedRegionData struct {
	ObservedRegions      []ObservedRegionStat
	ObservedRegionWorlds []ObservedRegionWorldStat
	collectedAtMs        int64
	freshness            string
	truncated            bool
}

func validRegionWorld(name string) bool {
	return len(name) <= directprobe.MaxRegionWorldBytes && strings.TrimSpace(name) != "" &&
		utf8.ValidString(name) && strings.IndexFunc(name, unicode.IsControl) < 0
}

// BUKKIT 同时涵盖 Paper 和 Folia；没有来源或区域字段的老推送不能据此判定为非 Folia。
func observedRegionSource(platform, source string) string {
	switch platform {
	case "BUNGEE", "VELOCITY":
		return "not_folia"
	}
	switch source {
	case "FOLIA_GLOBAL_REGION":
		return "fresh"
	case "PAPER_API", "NMS_RECENT_TPS", "SELF_SAMPLING":
		return "not_folia"
	}
	return ""
}

func (data *observedRegionData) sort() {
	sort.Slice(data.ObservedRegions, func(i, j int) bool {
		a, b := data.ObservedRegions[i], data.ObservedRegions[j]
		if a.WorldName != b.WorldName {
			return a.WorldName < b.WorldName
		}
		if a.RegionSequence != b.RegionSequence {
			return a.RegionSequence < b.RegionSequence
		}
		return a.FoliaRegionID < b.FoliaRegionID
	})
	sort.Slice(data.ObservedRegionWorlds, func(i, j int) bool {
		return data.ObservedRegionWorlds[i].WorldName < data.ObservedRegionWorlds[j].WorldName
	})
}

// ObservedRegionSnapshot 在消费时判断缓存龄期，不能在心跳重读时刷新采样时间。
// 无探针或旧推送没有区域能力证据时返回 nil，供实时请求按需补查。
func (t *InstanceTelemetry) ObservedRegionSnapshot() *workerpb.ObservedRegionSnapshot {
	if t == nil || !t.ProbeAvailable || t.observed.freshness == "" {
		return nil
	}
	return t.observed.snapshot(time.Now())
}

func (data *observedRegionData) snapshot(now time.Time) *workerpb.ObservedRegionSnapshot {
	s := &workerpb.ObservedRegionSnapshot{Freshness: data.freshness, CollectedAtMs: data.collectedAtMs, Truncated: data.truncated}
	if s.Freshness == "not_folia" {
		return s
	}
	if s.Freshness != "fresh" || s.CollectedAtMs <= 0 {
		s.Freshness = "unavailable"
		return s
	}
	// 探针按自身配置淘汰各区域，最后一次真实 tick 的时刻不代表快照的采样时刻。
	if s.CollectedAtMs < now.Add(-directprobe.ObservedRegionTTL).UnixMilli() {
		s.Freshness = "stale"
	}
	for _, r := range data.ObservedRegions {
		s.Regions = append(s.Regions, &workerpb.ObservedRegionMetric{
			WorldName: r.WorldName, FoliaRegionId: r.FoliaRegionID, RegionSequence: r.RegionSequence, Observed: r.Observed,
			PlayerCount: r.PlayerCount, EntityCount: r.EntityCount, ChunkCount: r.ChunkCount, SampleCount: r.SampleCount,
			TpsAvg: r.TPSAvg, TpsP95: r.TPSP95, TpsP99: r.TPSP99, LastSeenMs: r.LastSeenMs,
			MsptAvg: r.MSPTAvgMillis, MsptP95: r.MSPTP95Millis, MsptP99: r.MSPTP99Millis,
		})
	}
	for _, w := range data.ObservedRegionWorlds {
		s.Worlds = append(s.Worlds, &workerpb.ObservedRegionWorldMetric{
			WorldName: w.WorldName, ActiveRegions: w.ActiveRegions,
			PlayerCount: w.PlayerCount, EntityCount: w.EntityCount, ChunkCount: w.ChunkCount, SampleCount: w.SampleCount,
			TpsAvg: w.TPSAvg, TpsP95: w.TPSP95, TpsP99: w.TPSP99,
			MsptAvg: w.MSPTAvgMillis, MsptP95: w.MSPTP95Millis, MsptP99: w.MSPTP99Millis,
		})
	}
	// 输入已限制名称和条数；按实际编码长度兜底，避免协议扩展后击穿单份预算。
	for proto.Size(s) > directprobe.MaxRegionPayloadBytes {
		s.Truncated = true
		if len(s.Worlds) > 0 {
			s.Worlds = s.Worlds[:len(s.Worlds)-1]
		} else if len(s.Regions) > 0 {
			s.Regions = s.Regions[:len(s.Regions)-1]
		} else {
			break
		}
	}
	return s
}
