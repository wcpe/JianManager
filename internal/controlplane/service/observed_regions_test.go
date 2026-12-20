package service

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/wcpe/JianManager/internal/platform/directprobe"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestObservedRegionProjection_FieldsAndPrecision(t *testing.T) {
	snapshot := &workerpb.ObservedRegionSnapshot{
		Freshness: "fresh", CollectedAtMs: 1766188800000,
		Regions: []*workerpb.ObservedRegionMetric{{
			WorldName: "主世界", FoliaRegionId: 9007199254740993, RegionSequence: math.MaxInt64, Observed: true,
			PlayerCount: proto.Int32(0), EntityCount: proto.Int32(7), ChunkCount: proto.Int32(20),
			SampleCount: proto.Int64(32), LastSeenMs: proto.Int64(1766188799000),
			TpsAvg: proto.Float64(19.5), TpsP95: proto.Float64(19), TpsP99: proto.Float64(17),
			MsptAvg: proto.Float64(12.5), MsptP95: proto.Float64(18), MsptP99: proto.Float64(22),
		}},
		Worlds: []*workerpb.ObservedRegionWorldMetric{{
			WorldName: "主世界", ActiveRegions: proto.Int32(2), PlayerCount: proto.Int32(0),
			EntityCount: proto.Int32(15), ChunkCount: proto.Int32(30), SampleCount: proto.Int64(48),
			TpsAvg: proto.Float64(18.5), TpsP95: proto.Float64(17), TpsP99: proto.Float64(16),
			MsptAvg: proto.Float64(14.5), MsptP95: proto.Float64(22), MsptP99: proto.Float64(28),
		}},
	}
	encoded, err := json.Marshal(projectObservedRegions(snapshot))
	require.NoError(t, err)
	require.JSONEq(t, `{
		"observedRegionsAvailable":true,"observedRegionsFreshness":"fresh","observedRegionsTruncated":false,"observedRegionsCollectedAtMs":1766188800000,
		"observedRegions":[{"worldName":"主世界","foliaRegionId":"9007199254740993","regionSequence":"9223372036854775807","observed":true,
		"playerCount":0,"entityCount":7,"chunkCount":20,"sampleCount":32,"lastSeenMs":1766188799000,
		"tpsAvg":19.5,"tpsP95":19,"tpsP99":17,"msptAvg":12.5,"msptP95":18,"msptP99":22}],
		"observedRegionWorlds":[{"worldName":"主世界","activeRegions":2,"playerCount":0,"entityCount":15,"chunkCount":30,"sampleCount":48,
		"tpsAvg":18.5,"tpsP95":17,"tpsP99":16,"msptAvg":14.5,"msptP95":22,"msptP99":28}]
	}`, string(encoded))
}

func TestObservedRegionProjection_FreshnessAndMissingValues(t *testing.T) {
	for _, tc := range []struct {
		name     string
		snapshot *workerpb.ObservedRegionSnapshot
		want     string
	}{
		{"旧版未上报", nil, "unavailable"},
		{"未知状态", &workerpb.ObservedRegionSnapshot{Freshness: "unknown"}, "unavailable"},
		{"非区域服", &workerpb.ObservedRegionSnapshot{Freshness: "not_folia"}, "not_folia"},
		{"过期", &workerpb.ObservedRegionSnapshot{Freshness: "stale"}, "stale"},
		{"确实无观测", &workerpb.ObservedRegionSnapshot{Freshness: "fresh"}, "fresh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := projectObservedRegions(tc.snapshot)
			require.Equal(t, tc.want, data.ObservedRegionsFreshness)
			require.Equal(t, tc.want == "fresh", data.ObservedRegionsAvailable)
			require.Nil(t, data.ObservedRegionsCollectedAtMs)
			b, err := json.Marshal(data)
			require.NoError(t, err)
			require.Contains(t, string(b), `"observedRegions":[]`)
			require.Contains(t, string(b), `"observedRegionWorlds":[]`)
			require.Contains(t, string(b), `"observedRegionsCollectedAtMs":null`)
		})
	}

	snapshot := &workerpb.ObservedRegionSnapshot{Freshness: "stale", Truncated: true,
		Regions: []*workerpb.ObservedRegionMetric{{WorldName: "world", Observed: true, FoliaRegionId: 1, RegionSequence: 2,
			PlayerCount: proto.Int32(-1), LastSeenMs: proto.Int64(0), TpsAvg: proto.Float64(math.NaN()), MsptP99: proto.Float64(math.Inf(1))}},
		Worlds: []*workerpb.ObservedRegionWorldMetric{{WorldName: "world", ActiveRegions: proto.Int32(0)}},
	}
	data := projectObservedRegions(snapshot)
	require.False(t, data.ObservedRegionsAvailable)
	require.True(t, data.ObservedRegionsTruncated)
	b, err := json.Marshal(data.ObservedRegions)
	require.NoError(t, err)
	require.JSONEq(t, `[{"worldName":"world","foliaRegionId":"1","regionSequence":"2","observed":true,
		"playerCount":null,"entityCount":null,"chunkCount":null,"sampleCount":null,"lastSeenMs":null,
		"tpsAvg":null,"tpsP95":null,"tpsP99":null,"msptAvg":null,"msptP95":null,"msptP99":null}]`, string(b))
	for _, state := range []string{"unavailable", "not_folia", "bad"} {
		snapshot.Freshness = state
		data = projectObservedRegions(snapshot)
		require.Empty(t, data.ObservedRegions)
		require.Empty(t, data.ObservedRegionWorlds)
	}
}

func TestObservedRegionProjection_Bounds(t *testing.T) {
	longName := strings.Repeat("界", directprobe.MaxRegionWorldBytes/3+1)
	snapshot := &workerpb.ObservedRegionSnapshot{Freshness: "fresh",
		Regions: []*workerpb.ObservedRegionMetric{nil, {WorldName: longName, Observed: true}, {WorldName: "not-observed"}, {WorldName: "valid", Observed: true, FoliaRegionId: 1, RegionSequence: 1}},
		Worlds:  []*workerpb.ObservedRegionWorldMetric{nil, {WorldName: longName}, {WorldName: "bad\x01name"}, {WorldName: "valid"}},
	}
	data := projectObservedRegions(snapshot)
	require.Len(t, data.ObservedRegions, 1)
	require.Len(t, data.ObservedRegionWorlds, 1)
	require.True(t, data.ObservedRegionsTruncated)

	for _, worldName := range []string{"world", strings.Repeat("&", directprobe.MaxRegionWorldBytes)} {
		snapshot = &workerpb.ObservedRegionSnapshot{Freshness: "fresh"}
		for i := 1; i <= 70; i++ {
			snapshot.Regions = append(snapshot.Regions, &workerpb.ObservedRegionMetric{
				WorldName: worldName, FoliaRegionId: int64(i), RegionSequence: int64(i), Observed: true,
			})
			snapshot.Worlds = append(snapshot.Worlds, &workerpb.ObservedRegionWorldMetric{WorldName: worldName})
		}
		data = projectObservedRegions(snapshot)
		require.True(t, data.ObservedRegionsTruncated)
		require.NotEmpty(t, data.ObservedRegions)
		require.LessOrEqual(t, len(data.ObservedRegions), directprobe.MaxObservedRegions)
		require.LessOrEqual(t, len(data.ObservedRegionWorlds), directprobe.MaxObservedRegions)
		b, err := json.Marshal(data)
		require.NoError(t, err)
		require.LessOrEqual(t, len(b), directprobe.MaxRegionPayloadBytes)
	}
}
