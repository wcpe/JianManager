package service

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/wcpe/JianManager/internal/platform/directprobe"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// ObservedRegionsData 仅承载当前实例的区域快照，不与世界负载或持久时序混用。
type ObservedRegionsData struct {
	ObservedRegions              []ObservedRegion      `json:"observedRegions"`
	ObservedRegionWorlds         []ObservedRegionWorld `json:"observedRegionWorlds"`
	ObservedRegionsAvailable     bool                  `json:"observedRegionsAvailable"`
	ObservedRegionsFreshness     string                `json:"observedRegionsFreshness"`
	ObservedRegionsTruncated     bool                  `json:"observedRegionsTruncated"`
	ObservedRegionsCollectedAtMs *int64                `json:"observedRegionsCollectedAtMs"`
}

// ObservedRegionValues 复用单区及世界汇总的同单位字段，指针区分缺测和真实零值。
type ObservedRegionValues struct {
	WorldName   string   `json:"worldName"`
	PlayerCount *int32   `json:"playerCount"`
	EntityCount *int32   `json:"entityCount"`
	ChunkCount  *int32   `json:"chunkCount"`
	SampleCount *int64   `json:"sampleCount"`
	TPSAvg      *float64 `json:"tpsAvg"`
	TPSP95      *float64 `json:"tpsP95"`
	TPSP99      *float64 `json:"tpsP99"`
	MSPTAvg     *float64 `json:"msptAvg"`
	MSPTP95     *float64 `json:"msptP95"`
	MSPTP99     *float64 `json:"msptP99"`
}

// ObservedRegion 使用十进制字符串保留两个运行期标识，避免浏览器数值精度损失。
type ObservedRegion struct {
	ObservedRegionValues
	FoliaRegionID  string `json:"foliaRegionId"`
	RegionSequence string `json:"regionSequence"`
	Observed       bool   `json:"observed"`
	LastSeenMs     *int64 `json:"lastSeenMs"`
}

// ObservedRegionWorld 只投影探针给出的世界汇总，不从单区分位值二次推算。
type ObservedRegionWorld struct {
	ObservedRegionValues
	ActiveRegions *int32 `json:"activeRegions"`
}

func projectObservedRegions(snapshot *workerpb.ObservedRegionSnapshot) ObservedRegionsData {
	data := ObservedRegionsData{
		ObservedRegions: []ObservedRegion{}, ObservedRegionWorlds: []ObservedRegionWorld{},
		ObservedRegionsFreshness: "unavailable",
	}
	switch snapshot.GetFreshness() {
	case "fresh", "stale":
		data.ObservedRegionsFreshness = snapshot.Freshness
		data.ObservedRegionsAvailable = snapshot.Freshness == "fresh"
	case "not_folia":
		data.ObservedRegionsFreshness = "not_folia"
		return data
	default:
		// 旧节点不含快照，未知状态同样不得当成空的健康快照。
		return data
	}
	if snapshot.CollectedAtMs > 0 {
		data.ObservedRegionsCollectedAtMs = &snapshot.CollectedAtMs
	}
	data.ObservedRegionsTruncated = snapshot.Truncated
	// 线上的 JSON 与二进制协议大小不同，尤其世界名可能被转义。两类数组共享剩余字节。
	base, err := json.Marshal(data)
	if err != nil {
		data.ObservedRegionsTruncated = true
		return data
	}
	budget := directprobe.MaxRegionPayloadBytes - len(base)
	for i, region := range snapshot.Regions {
		if i >= directprobe.MaxObservedRegions {
			data.ObservedRegionsTruncated = true
			break
		}
		if !region.GetObserved() || !validRegionWorld(region.WorldName) || region.FoliaRegionId < 0 || region.RegionSequence < 0 {
			data.ObservedRegionsTruncated = true
			continue
		}
		row := ObservedRegion{
			FoliaRegionID: strconv.FormatInt(region.FoliaRegionId, 10), RegionSequence: strconv.FormatInt(region.RegionSequence, 10),
			Observed: true,
			ObservedRegionValues: ObservedRegionValues{
				WorldName:   region.WorldName,
				PlayerCount: observedReading(region.PlayerCount), EntityCount: observedReading(region.EntityCount),
				ChunkCount: observedReading(region.ChunkCount), SampleCount: observedReading(region.SampleCount),
				TPSAvg: observedReading(region.TpsAvg), TPSP95: observedReading(region.TpsP95), TPSP99: observedReading(region.TpsP99),
				MSPTAvg: observedReading(region.MsptAvg), MSPTP95: observedReading(region.MsptP95), MSPTP99: observedReading(region.MsptP99),
			},
		}
		if region.GetLastSeenMs() > 0 {
			row.LastSeenMs = region.LastSeenMs
		}
		if !appendObservedRow(&data.ObservedRegions, row, &budget) {
			data.ObservedRegionsTruncated = true
			break
		}
	}
	for i, world := range snapshot.Worlds {
		if i >= directprobe.MaxObservedRegions {
			data.ObservedRegionsTruncated = true
			break
		}
		if !validRegionWorld(world.GetWorldName()) {
			data.ObservedRegionsTruncated = true
			continue
		}
		row := ObservedRegionWorld{
			ActiveRegions: observedReading(world.ActiveRegions),
			ObservedRegionValues: ObservedRegionValues{
				WorldName:   world.WorldName,
				PlayerCount: observedReading(world.PlayerCount), EntityCount: observedReading(world.EntityCount),
				ChunkCount: observedReading(world.ChunkCount), SampleCount: observedReading(world.SampleCount),
				TPSAvg: observedReading(world.TpsAvg), TPSP95: observedReading(world.TpsP95), TPSP99: observedReading(world.TpsP99),
				MSPTAvg: observedReading(world.MsptAvg), MSPTP95: observedReading(world.MsptP95), MSPTP99: observedReading(world.MsptP99),
			},
		}
		if !appendObservedRow(&data.ObservedRegionWorlds, row, &budget) {
			data.ObservedRegionsTruncated = true
			break
		}
	}
	return data
}

func validRegionWorld(name string) bool {
	return len(name) <= directprobe.MaxRegionWorldBytes && utf8.ValidString(name) &&
		strings.TrimSpace(name) != "" && strings.IndexFunc(name, unicode.IsControl) < 0
}

// 非有限值会令整个指标响应编码失败，只舍弃当前读数。
func observedReading[T int32 | int64 | float64](value *T) *T {
	if value == nil || *value < 0 || math.IsNaN(float64(*value)) || math.IsInf(float64(*value), 0) {
		return nil
	}
	return value
}

func appendObservedRow[T ObservedRegion | ObservedRegionWorld](rows *[]T, row T, budget *int) bool {
	encoded, err := json.Marshal(row)
	if err != nil {
		return false
	}
	cost := len(encoded)
	if len(*rows) > 0 {
		cost++ // 数组元素之间的逗号。
	}
	if cost > *budget {
		return false
	}
	*budget -= cost
	*rows = append(*rows, row)
	return true
}
