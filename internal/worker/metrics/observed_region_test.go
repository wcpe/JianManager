package metrics

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
	assert.Equal(t, int32(10), region.CenterChunkX)
	assert.Equal(t, int32(-4), region.CenterChunkZ)
	assert.Equal(t, int32(1), region.PlayerCount)
	assert.Equal(t, int32(23), region.EntityCount)
	assert.Equal(t, int32(49), region.ChunkCount)
	assert.Equal(t, int64(120), region.SampleCount)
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
	raw := json.RawMessage(`{"tps":20,"observedRegions":[{"worldName":"world","foliaRegionId":12,"regionSequence":4,"observed":true,"centerChunkX":10,"centerChunkZ":-4,"playerCount":1,"entityCount":23,"chunkCount":49,"sampleCount":120,"tpsAvg":19.8,"msptAvg":12.5,"lastSeenMs":1766188800000}]}`)

	snap, ok := ProbeSnapshotFromPushed(raw)
	require.True(t, ok)
	require.Len(t, snap.ObservedRegions, 1)
	region := snap.ObservedRegions[0]
	assert.Equal(t, int64(12), region.FoliaRegionID)
	assert.Equal(t, int64(4), region.RegionSequence)
	assert.Equal(t, int64(1766188800000), region.LastSeenMs)
	assert.Nil(t, region.TPSP95)
	assert.Nil(t, region.MSPTP95Millis)
}
