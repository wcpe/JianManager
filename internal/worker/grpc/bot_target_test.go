package grpc

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/worker/bot"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestPlanBotBatchCarriesTargetIntoCreateConfig(t *testing.T) {
	assignment := &workerpb.BotAssignment{
		BotUuid: "bot-target", InstanceUuid: "instance-1", SessionUuid: "session-1",
		Generation: 1, DesiredState: "running", ConfigHash: strings.Repeat("a", 64),
		Name: "bot-target", Host: "127.0.0.1", Port: 25565, Target: "Steve",
	}
	plan := planBotBatch([]*workerpb.BotAssignment{assignment}, bot.BotCapacitySnapshot{Ready: true, MaxBots: 1}, nil, nil)
	require.Len(t, plan.results, 1)
	require.Nil(t, plan.results[0], "准入成功的回执由后续派发回填")
	require.Len(t, plan.createConfigs, 1)
	require.Equal(t, "Steve", plan.createConfigs[0].Target)
}

type createCaptureManager struct {
	botManager
	configs []bot.BotConfig
}

func (m *createCaptureManager) Start(context.Context) error { return nil }
func (m *createCaptureManager) IsRunning() bool             { return true }
func (m *createCaptureManager) GetBot(string) (*bot.BotState, bool) {
	return nil, false
}
func (m *createCaptureManager) CreateBots(configs []bot.BotConfig) error {
	m.configs = append(m.configs, configs...)
	return nil
}

func TestLegacyCreateBotMapsTarget(t *testing.T) {
	mgr := &createCaptureManager{}
	srv := &Server{botMgr: mgr, botOwnership: map[string]botFleetOwnership{}}
	resp, err := srv.CreateBot(context.Background(), &workerpb.CreateBotRequest{
		BotUuid: "bot-1", InstanceUuid: "instance-1", Name: "bot-1", Host: "127.0.0.1",
		Port: 25565, Username: "bot-1", Version: "1.21.11", Auth: "offline",
		Behavior: "follow", Target: "Steve",
	})
	require.NoError(t, err)
	require.True(t, resp.Success)
	require.Len(t, mgr.configs, 1)
	require.Equal(t, "follow", mgr.configs[0].Behavior)
	require.Equal(t, "Steve", mgr.configs[0].Target)
}

func TestLegacyCreateBotRejectsBungeeBeforeDial(t *testing.T) {
	mgr := &createCaptureManager{}
	srv := &Server{botMgr: mgr}
	resp, err := srv.CreateBot(t.Context(), &workerpb.CreateBotRequest{
		BotUuid: "bot-1", Name: "bot-1", Host: "localhost", Port: 25565,
		BungeeConfig: `{"server":"example-hub"}`,
	})
	require.NoError(t, err)
	require.False(t, resp.Success)
	require.Contains(t, resp.Error, "直连")
	require.Empty(t, mgr.configs)
}
