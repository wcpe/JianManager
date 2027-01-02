package mcp

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func TestLivePlayersProjectionPreservesDefaultMetrics(t *testing.T) {
	data := &service.MetricsData{OnlinePlayers: 23, PlayersAvailable: true, TPS: 20, PlayerNames: []string{"sample"}, PlayerNamesPartial: true}
	normal := projectInstanceMetrics(data, false, false)
	require.False(t, normal.IsError)
	require.Contains(t, normal.Content[0].Text, `"onlinePlayers":23`)
	require.NotContains(t, normal.Content[0].Text, "onlinePlayersSource")
	require.True(t, projectInstanceMetrics(data, true, false).IsError)
	for _, n := range []int32{24, 0} {
		data.DirectOnlinePlayers = &n
		direct := projectInstanceMetrics(data, true, false)
		require.False(t, direct.IsError)
		require.Contains(t, direct.Content[0].Text, `"onlinePlayersSource":"direct"`)
		require.Contains(t, direct.Content[0].Text, `"tps":20`)
		require.EqualValues(t, 23, data.OnlinePlayers)
		require.JSONEq(t, normal.Content[0].Text, projectInstanceMetrics(data, false, false).Content[0].Text)
		if n == 0 {
			require.Contains(t, direct.Content[0].Text, `"onlinePlayers":0`)
		} else {
			require.Contains(t, direct.Content[0].Text, `"onlinePlayers":24`)
		}
	}
}

func TestLivePlayersSummaryRetainsOnlyAllowedFields(t *testing.T) {
	data := &service.MetricsData{OnlinePlayers: 23, PlayersAvailable: true, TPS: 20, MemoryMB: 15, PlayerNames: []string{"hidden"}, DirectOnlinePlayers: new(int32(0))}
	require.JSONEq(t, `{"onlinePlayers":0,"playersAvailable":true,"memoryMb":15,"tps":20}`, projectInstanceMetrics(data, true, true).Content[0].Text)
	require.JSONEq(t, `{"onlinePlayers":23,"playersAvailable":true,"memoryMb":15,"tps":20}`, projectInstanceMetrics(data, false, true).Content[0].Text)
	require.EqualValues(t, 23, data.OnlinePlayers)
	data.DirectOnlinePlayers = nil
	require.True(t, projectInstanceMetrics(data, true, true).IsError)
}
