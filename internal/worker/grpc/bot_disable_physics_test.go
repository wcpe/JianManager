package grpc

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/worker/bot"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestPlanBotBatchCarriesDisablePhysicsIntoCreateConfig(t *testing.T) {
	falseValue, trueValue := false, true
	tests := []struct {
		name string
		flag *bool
	}{
		{name: "absent"},
		{name: "false", flag: &falseValue},
		{name: "true", flag: &trueValue},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assignment := &workerpb.BotAssignment{
				BotUuid: "bot-physics", InstanceUuid: "instance-1", SessionUuid: "session-1",
				Generation: 1, DesiredState: "running", ConfigHash: strings.Repeat("a", 64),
				Name: "bot-physics", Host: "127.0.0.1", Port: 25565, DisablePhysics: tt.flag,
			}
			plan := planBotBatch([]*workerpb.BotAssignment{assignment}, bot.BotCapacitySnapshot{Ready: true, MaxBots: 1}, nil, nil)
			require.Len(t, plan.createConfigs, 1)
			assertWorkerOptionalBool(t, tt.flag, plan.createConfigs[0].DisablePhysics)
		})
	}
}

func TestLegacyCreateBotMapsDisablePhysics(t *testing.T) {
	tests := []struct {
		name string
		flag bool
		want *bool
	}{
		{name: "false keeps behavior-derived default", flag: false, want: nil},
		{name: "true disables physics", flag: true, want: boolFlag(true)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mgr := &createCaptureManager{}
			srv := &Server{botMgr: mgr, botOwnership: map[string]botFleetOwnership{}}
			resp, err := srv.CreateBot(context.Background(), &workerpb.CreateBotRequest{
				BotUuid: "bot-legacy-physics", InstanceUuid: "instance-1", Name: "bot-legacy-physics",
				Host: "127.0.0.1", Port: 25565, Username: "bot-legacy-physics",
				Version: "1.21.11", Auth: "offline", Behavior: "idle", DisablePhysics: tt.flag,
			})
			require.NoError(t, err)
			require.True(t, resp.Success)
			require.Len(t, mgr.configs, 1)
			assertWorkerOptionalBool(t, tt.want, mgr.configs[0].DisablePhysics)
		})
	}
}

func boolFlag(value bool) *bool {
	return &value
}

func assertWorkerOptionalBool(t *testing.T, want, got *bool) {
	t.Helper()
	if want == nil {
		require.Nil(t, got)
		return
	}
	require.NotNil(t, got)
	require.Equal(t, *want, *got)
}
