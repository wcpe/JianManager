package bot

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBotConfigsToProtoMapsTarget(t *testing.T) {
	protos := botConfigsToProto([]BotConfig{{ID: "b1", Target: "Steve"}})
	require.Len(t, protos, 1)
	require.Equal(t, "Steve", protos[0].GetTarget())
}

func TestBotConfigJSONRoundTripsTarget(t *testing.T) {
	raw, err := json.Marshal(BotConfig{ID: "b1", Target: "Steve"})
	require.NoError(t, err)
	var decoded BotConfig
	require.NoError(t, json.Unmarshal(raw, &decoded))
	require.Equal(t, "Steve", decoded.Target)
}
