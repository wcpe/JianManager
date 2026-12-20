package metrics

import (
	"sort"
	"strconv"

	"github.com/wcpe/JianManager/internal/platform/directprobe"
)

// ObservedRegionStat 是 ServerProbe Folia observed-region 的受控快照。
// 指针数值保留缺测语义，不能把缺失字段伪造为 0。
type ObservedRegionStat struct {
	WorldName      string
	FoliaRegionID  int64
	RegionSequence int64
	Observed       bool
	CenterChunkX   int32
	CenterChunkZ   int32
	PlayerCount    int32
	EntityCount    int32
	ChunkCount     int32
	SampleCount    int64
	TPSAvg         *float64
	TPSP95         *float64
	TPSP99         *float64
	MSPTAvgMillis  *float64
	MSPTP95Millis  *float64
	MSPTP99Millis  *float64
	LastSeenMs     int64
}

type observedRegionKey struct {
	world string
	id    string
}

type observedRegionBuilder struct {
	stat ObservedRegionStat
}

// parseObservedRegionMetrics 从 Prometheus 样本组装 Folia observed-region 快照。
// ServerProbe 使用 region sequence 作为运行期身份，Prometheus label 仍保留原始
// folia_region_id 与 region，二者共同组成本次快照的稳定 key。
func parseObservedRegionMetrics(samples []promSample) []ObservedRegionStat {
	groups := make(map[observedRegionKey]*observedRegionBuilder)
	for _, sample := range samples {
		if sample.name != "serverprobe_folia_observed_region_players" &&
			sample.name != "serverprobe_folia_observed_region_entities" &&
			sample.name != "serverprobe_folia_observed_region_chunks" &&
			sample.name != "serverprobe_folia_observed_region_samples" &&
			sample.name != "serverprobe_folia_observed_region_tps" &&
			sample.name != "serverprobe_folia_observed_region_mspt_seconds" {
			continue
		}
		world := sample.labels["world"]
		regionID := sample.labels["folia_region_id"]
		sequence := sample.labels["region"]
		if world == "" || regionID == "" || sequence == "" {
			continue
		}
		key := observedRegionKey{world: world, id: regionID + "\x00" + sequence}
		builder := groups[key]
		if builder == nil {
			foliaID, idErr := strconv.ParseInt(regionID, 10, 64)
			regionSequence, sequenceErr := strconv.ParseInt(sequence, 10, 64)
			if idErr != nil || sequenceErr != nil || foliaID < 0 || regionSequence < 0 {
				continue
			}
			builder = &observedRegionBuilder{stat: ObservedRegionStat{
				WorldName:      world,
				FoliaRegionID:  foliaID,
				RegionSequence: regionSequence,
				Observed:       sample.labels["observed"] != "false",
				CenterChunkX:   parseObservedRegionInt32(sample.labels["chunk_x"]),
				CenterChunkZ:   parseObservedRegionInt32(sample.labels["chunk_z"]),
			}}
			groups[key] = builder
		}
		switch sample.name {
		case "serverprobe_folia_observed_region_players":
			builder.stat.PlayerCount = int32(sample.value)
		case "serverprobe_folia_observed_region_entities":
			builder.stat.EntityCount = int32(sample.value)
		case "serverprobe_folia_observed_region_chunks":
			builder.stat.ChunkCount = int32(sample.value)
		case "serverprobe_folia_observed_region_samples":
			builder.stat.SampleCount = int64(sample.value)
		case "serverprobe_folia_observed_region_tps":
			setObservedRegionQuantile(&builder.stat.TPSAvg, &builder.stat.TPSP95, &builder.stat.TPSP99, sample)
		case "serverprobe_folia_observed_region_mspt_seconds":
			value := sample.value * 1000
			setObservedRegionQuantileValue(&builder.stat.MSPTAvgMillis, &builder.stat.MSPTP95Millis, &builder.stat.MSPTP99Millis, sample.labels["quantile"], value)
		}
	}
	regions := make([]ObservedRegionStat, 0, len(groups))
	for _, builder := range groups {
		regions = append(regions, builder.stat)
	}
	sort.Slice(regions, func(i, j int) bool {
		if regions[i].WorldName != regions[j].WorldName {
			return regions[i].WorldName < regions[j].WorldName
		}
		if regions[i].RegionSequence != regions[j].RegionSequence {
			return regions[i].RegionSequence < regions[j].RegionSequence
		}
		return regions[i].FoliaRegionID < regions[j].FoliaRegionID
	})
	if len(regions) > directprobe.MaxObservedRegions {
		regions = regions[:directprobe.MaxObservedRegions]
	}
	return regions
}

func parseObservedRegionInt32(value string) int32 {
	parsed, err := strconv.ParseInt(value, 10, 32)
	if err != nil {
		return 0
	}
	return int32(parsed)
}

func setObservedRegionQuantile(avg, p95, p99 **float64, sample promSample) {
	setObservedRegionQuantileValue(avg, p95, p99, sample.labels["quantile"], sample.value)
}

func setObservedRegionQuantileValue(avg, p95, p99 **float64, quantile string, value float64) {
	valueCopy := value
	switch quantile {
	case "avg", "":
		*avg = &valueCopy
	case "p95":
		*p95 = &valueCopy
	case "p99":
		*p99 = &valueCopy
	}
}
