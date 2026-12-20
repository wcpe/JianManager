package service

import (
	"encoding/json"
	"strings"
	"time"
)

// ObservedRegionResult 是浏览器实例指标面板需要的最小 Folia region 快照。
// 不把 ServerProbe 原始 JSON 透传给浏览器。
type ObservedRegionResult struct {
	Available   bool                   `json:"observedRegionsAvailable"`
	Freshness   string                 `json:"observedRegionsFreshness"`
	Regions     []ObservedRegionRecord `json:"observedRegions"`
	Truncated   bool                   `json:"observedRegionsTruncated,omitempty"`
	CollectedAt string                 `json:"collectedAt,omitempty"`
	ReasonCode  string                 `json:"reasonCode,omitempty"`
}

// ObservedRegionRecord 只保留区域运维所需的聚合指标，不含玩家身份、坐标或原始探针载荷。
type ObservedRegionRecord struct {
	WorldName    string   `json:"worldName"`
	RegionID     int64    `json:"foliaRegionId"`
	Sequence     int64    `json:"regionSequence"`
	Observed     bool     `json:"observed"`
	CenterChunkX int32    `json:"centerChunkX"`
	CenterChunkZ int32    `json:"centerChunkZ"`
	Players      int32    `json:"playerCount"`
	Entities     int32    `json:"entityCount"`
	Chunks       int32    `json:"chunkCount"`
	Samples      int64    `json:"sampleCount"`
	TPSAvg       *float64 `json:"tpsAvg"`
	TPSP95       *float64 `json:"tpsP95"`
	TPSP99       *float64 `json:"tpsP99"`
	MSPTAvg      *float64 `json:"msptAvg"`
	MSPTP95      *float64 `json:"msptP95"`
	MSPTP99      *float64 `json:"msptP99"`
	LastSeenMs   int64    `json:"lastSeenMs"`
}

type serverStatusEnvelope struct {
	LatestMetricSnapshot struct {
		TimestampMs int64 `json:"timestampMs"`
		Server      struct {
			ObservedRegions []ObservedRegionRecord `json:"observedRegions"`
		} `json:"server"`
	} `json:"latestMetricSnapshot"`
	Server struct {
		ObservedRegions []ObservedRegionRecord `json:"observedRegions"`
	} `json:"server"`
}

// ProbeObservedRegions 通过既有 core.mcp 桥读取 server_status 的 observedRegions。
// 这里不新增 Worker RPC，避免浏览器路径和 Agent 路径出现两套传输真相。
func (s *BusinessService) ProbeObservedRegions(instanceID uint) (ObservedRegionResult, error) {
	result := ObservedRegionResult{Freshness: "unavailable", Regions: []ObservedRegionRecord{}}
	business, err := s.ProbeDiagnose(instanceID, "server_status", map[string]any{})
	if err != nil {
		return result, err
	}
	if !business.Available {
		result.ReasonCode = probeUnavailableReason(business.Error)
		return result, nil
	}
	payload, err := unwrapProbeBusinessOutput(business.Output)
	if err != nil {
		result.ReasonCode = "UPSTREAM_ERROR"
		return result, err
	}
	var envelope serverStatusEnvelope
	if err := json.Unmarshal(payload, &envelope); err != nil {
		result.ReasonCode = "UPSTREAM_ERROR"
		return result, err
	}
	regions := envelope.LatestMetricSnapshot.Server.ObservedRegions
	collectedAt := envelope.LatestMetricSnapshot.TimestampMs
	if len(regions) == 0 {
		regions = envelope.Server.ObservedRegions
	}
	if len(regions) > 256 {
		regions = regions[:256]
		result.Truncated = true
	}
	result.Available = true
	result.Freshness = "fresh"
	result.Regions = regions
	if collectedAt > 0 {
		result.CollectedAt = time.UnixMilli(collectedAt).UTC().Format(time.RFC3339Nano)
	}
	return result, nil
}

func unwrapProbeBusinessOutput(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return []byte(`{}`), nil
	}
	var wrapped struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &wrapped) == nil && len(wrapped.Content) > 0 && wrapped.Content[0].Text != "" {
		inner := []byte(wrapped.Content[0].Text)
		if json.Valid(inner) {
			return inner, nil
		}
	}
	if !json.Valid(raw) {
		return nil, ErrInvalidBusinessCommand
	}
	return raw, nil
}

func probeUnavailableReason(detail string) string {
	message := strings.ToLower(detail)
	if strings.Contains(message, "未连接") || strings.Contains(message, "unavailable") {
		return "PROBE_DISCONNECTED"
	}
	if strings.Contains(message, "未部署") || strings.Contains(message, "not deployed") {
		return "PROBE_NOT_DEPLOYED"
	}
	return "UPSTREAM_ERROR"
}
