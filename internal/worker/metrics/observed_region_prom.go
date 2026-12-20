package metrics

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/platform/directprobe"
)

// Prometheus 按指标而非区域分行。只为前一批不同身份建组，到达上限后仍可补全已接纳的组。
type observedProm struct {
	regions map[observedRegionKey]*ObservedRegionStat
	worlds  map[string]*ObservedRegionWorldStat
	data    observedRegionData
}

const observedPrefix = "serverprobe_folia_observed_"

// 校验先于建组，防止无效或未知读数生成空行、占用合法区域的名额。
func observedPromValue(kind, metric, quantile string, value float64) (float64, bool) {
	if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, false
	}
	switch metric {
	case "players", "entities", "chunks", "regions":
		return value, value <= math.MaxInt32 && value == math.Trunc(value) && (metric != "regions" || kind == "world")
	case "samples":
		return value, value < 1<<63 && value == math.Trunc(value)
	case "tps", "mspt_seconds":
		if metric == "mspt_seconds" {
			value *= 1000
		}
		return value, !math.IsInf(value, 0) && (quantile == "avg" || quantile == "p95" || quantile == "p99")
	default:
		return 0, false
	}
}

func (p *observedProm) add(s promSample) {
	var source string
	if s.name == "serverprobe_tps" || s.name == "serverprobe_mspt_seconds" {
		source = s.labels["source"]
	}
	if state := observedRegionSource(s.labels["platform"], source); state != "" {
		p.data.freshness = state
	}
	name, ok := strings.CutPrefix(s.name, observedPrefix)
	if !ok || p.data.freshness == "not_folia" {
		return
	}
	kind, metric, _ := strings.Cut(name, "_")
	q := s.labels["quantile"]
	value, ok := observedPromValue(kind, metric, q, s.value)
	if !ok {
		return
	}
	world := s.labels["world"]
	if !validRegionWorld(world) {
		if len(world) > directprobe.MaxRegionWorldBytes {
			p.data.truncated = true
		}
		return
	}
	var fields *observedReadings
	switch kind {
	case "region":
		id, idErr := strconv.ParseInt(s.labels["folia_region_id"], 10, 64)
		seq, seqErr := strconv.ParseInt(s.labels["region"], 10, 64)
		if idErr != nil || seqErr != nil || id < 0 || seq < 0 || s.labels["observed"] != "true" {
			return
		}
		key := observedRegionKey{world, id, seq}
		r := p.regions[key]
		if r == nil {
			if len(p.regions) >= directprobe.MaxObservedRegions {
				p.data.truncated = true
				return
			}
			if p.regions == nil {
				p.regions = make(map[observedRegionKey]*ObservedRegionStat)
			}
			r = &ObservedRegionStat{FoliaRegionID: id, RegionSequence: seq, Observed: true}
			p.regions[key] = r
		}
		fields = &r.observedReadings
	case "world":
		w := p.worlds[world]
		if w == nil {
			if len(p.worlds) >= directprobe.MaxObservedRegions {
				p.data.truncated = true
				return
			}
			if p.worlds == nil {
				p.worlds = make(map[string]*ObservedRegionWorldStat)
			}
			w = &ObservedRegionWorldStat{}
			p.worlds[world] = w
		}
		if metric == "regions" {
			w.ActiveRegions = new(int32(value))
		}
		fields = &w.observedReadings
	default:
		return
	}
	p.data.freshness = "fresh"
	if fields.WorldName == "" {
		// 解引号可能直接返回原行的子串；只复制世界名，快照不持有整行标签。
		fields.WorldName = strings.Clone(world)
	}
	switch metric {
	case "players":
		fields.PlayerCount = new(int32(value))
	case "entities":
		fields.EntityCount = new(int32(value))
	case "chunks":
		fields.ChunkCount = new(int32(value))
	case "samples":
		fields.SampleCount = new(int64(value))
	case "tps":
		setObservedQuantile(&fields.TPSAvg, &fields.TPSP95, &fields.TPSP99, q, value)
	case "mspt_seconds":
		setObservedQuantile(&fields.MSPTAvgMillis, &fields.MSPTP95Millis, &fields.MSPTP99Millis, q, value)
	}
}

func setObservedQuantile(avg, p95, p99 **float64, q string, value float64) {
	switch q {
	case "avg":
		*avg = &value
	case "p95":
		*p95 = &value
	case "p99":
		*p99 = &value
	}
}

func (p *observedProm) result() observedRegionData {
	if p.data.truncated && p.data.freshness == "" {
		p.data.freshness = "unavailable"
	}
	if p.data.freshness == "fresh" {
		for _, r := range p.regions {
			p.data.ObservedRegions = append(p.data.ObservedRegions, *r)
		}
		for _, w := range p.worlds {
			p.data.ObservedRegionWorlds = append(p.data.ObservedRegionWorlds, *w)
		}
		p.data.sort()
	}
	// 文本导出器没有真实 tick 时刻；只记录本次抓取时刻，绝不填 lastSeenMs。
	p.data.collectedAtMs = time.Now().UnixMilli()
	return p.data
}
