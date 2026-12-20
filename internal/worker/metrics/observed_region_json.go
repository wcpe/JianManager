package metrics

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/wcpe/JianManager/internal/platform/directprobe"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 托管推送和状态查询共享探针的区域模型。只读已知字段，不留存原始响应。
type observedRegionPayload struct {
	Tick struct {
		Source string `json:"source"`
	} `json:"tick"`
	ObservedRegions      observedRows `json:"observedRegions"`
	ObservedRegionWorlds observedRows `json:"observedRegionWorlds"`
}

type observedRow struct {
	ObservedRegionStat
	ActiveRegions *int32 `json:"activeRegions"`
}

type observedRows struct {
	rows      []observedRow
	present   bool
	truncated bool
}

// UnmarshalJSON 逐条处理受限前缀，不先把大数组完整解成切片再截断。
// 数组缺失或为 null 与确实观测到空数组不同；单条坏数据不影响同帧其余指标。
func (list *observedRows) UnmarshalJSON(raw []byte) error {
	*list = observedRows{}
	if len(raw) == 0 || raw[0] != '[' {
		return nil
	}
	list.present = true
	if len(raw) > directprobe.MaxRegionPayloadBytes {
		raw = raw[:directprobe.MaxRegionPayloadBytes]
		list.truncated = true
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		return nil
	}
	for i := 0; dec.More(); i++ {
		if i == directprobe.MaxObservedRegions {
			list.truncated = true
			break
		}
		var item json.RawMessage
		if err := dec.Decode(&item); err != nil {
			list.truncated = true
			break
		}
		var row observedRow
		// Folia 的编号可从零开始；省略或 null 必须与显式的零区分。
		row.FoliaRegionID, row.RegionSequence = -1, -1
		if json.Unmarshal(item, &row) != nil || !validRegionWorld(row.WorldName) {
			list.truncated = true
			continue
		}
		row.PlayerCount = nonnegative(row.PlayerCount)
		row.EntityCount = nonnegative(row.EntityCount)
		row.ChunkCount = nonnegative(row.ChunkCount)
		row.SampleCount = nonnegative(row.SampleCount)
		row.ActiveRegions = nonnegative(row.ActiveRegions)
		row.TPSAvg, row.TPSP95, row.TPSP99 = nonnegative(row.TPSAvg), nonnegative(row.TPSP95), nonnegative(row.TPSP99)
		row.MSPTAvgMillis, row.MSPTP95Millis, row.MSPTP99Millis = nonnegative(row.MSPTAvgMillis), nonnegative(row.MSPTP95Millis), nonnegative(row.MSPTP99Millis)
		row.LastSeenMs = nonnegative(row.LastSeenMs)
		list.rows = append(list.rows, row)
	}
	return nil
}

func nonnegative[T int32 | int64 | float64](v *T) *T {
	if v != nil && *v < 0 {
		return nil
	}
	return v
}

func (p *observedRegionPayload) data(platform string, collectedAt int64) observedRegionData {
	d := observedRegionData{freshness: observedRegionSource(platform, p.Tick.Source), collectedAtMs: collectedAt}
	if d.freshness == "not_folia" {
		return d
	}
	d.truncated = p.ObservedRegions.truncated || p.ObservedRegionWorlds.truncated
	seen := make(map[observedRegionKey]bool)
	for _, r := range p.ObservedRegions.rows {
		key := observedRegionKey{r.WorldName, r.FoliaRegionID, r.RegionSequence}
		if !r.Observed || r.FoliaRegionID < 0 || r.RegionSequence < 0 || seen[key] {
			continue
		}
		seen[key] = true
		d.ObservedRegions = append(d.ObservedRegions, r.ObservedRegionStat)
	}
	worlds := make(map[string]bool)
	for _, w := range p.ObservedRegionWorlds.rows {
		if !worlds[w.WorldName] {
			worlds[w.WorldName] = true
			d.ObservedRegionWorlds = append(d.ObservedRegionWorlds, ObservedRegionWorldStat{w.observedReadings, w.ActiveRegions})
		}
	}
	// 真实区域或汇总本身就是能力证据。没有明细时，只有明确的 Folia 来源和
	// 显式区域数组一起才能表明本拍确实为空；仅有全局 tick 的旧推送仍需补查。
	switch {
	case len(d.ObservedRegions) > 0 || len(d.ObservedRegionWorlds) > 0:
		d.freshness = "fresh"
		d.sort()
	case d.truncated:
		d.freshness = "unavailable"
	case d.freshness != "fresh" || !p.ObservedRegions.present:
		d.freshness = ""
	}
	return d
}

// ObservedRegionSnapshotFromStatus 仅解析 server_status 返回的内层状态对象；
// 快照采集时间来自探针，不能用当前请求时间或最后一次区域 tick 替代。
func ObservedRegionSnapshotFromStatus(raw json.RawMessage) *workerpb.ObservedRegionSnapshot {
	var status struct {
		Latest struct {
			TimestampMs int64                 `json:"timestampMs"`
			Platform    string                `json:"platform"`
			Server      observedRegionPayload `json:"server"`
		} `json:"latestMetricSnapshot"`
	}
	if err := json.Unmarshal(raw, &status); err != nil {
		return &workerpb.ObservedRegionSnapshot{Freshness: "unavailable"}
	}
	data := status.Latest.Server.data(status.Latest.Platform, status.Latest.TimestampMs)
	return data.snapshot(time.Now())
}
