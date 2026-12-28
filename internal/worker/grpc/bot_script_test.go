package grpc

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/worker/bot"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type scriptRecorder struct {
	botManager
	runs      int
	id        string
	steps     []bot.ScriptStep
	targets   []string
	rejection error
}

func (m *scriptRecorder) GetBot(id string) (*bot.BotState, bool) {
	switch id {
	case "owned":
		return &bot.BotState{ID: id, SessionID: "fleet"}, true
	case "first", "second":
		return &bot.BotState{ID: id}, true
	default:
		return nil, false
	}
}
func (m *scriptRecorder) RunScript(id string, steps []bot.ScriptStep, targets []string) error {
	m.runs++
	m.id, m.steps, m.targets = id, steps, targets
	return m.rejection
}

func TestRunBotScriptTypedDispatch(t *testing.T) {
	manager := &scriptRecorder{}
	s := &Server{botMgr: manager}
	req := &workerpb.RunBotScriptRequest{ScriptId: "run", BotUuids: []string{"second", "first"},
		StepsJson: "[{\"action\":\"move\",\"pos\":{\"x\":-1,\"y\":65,\"z\":3}},{\"action\":\"wait\",\"duration\":75}]"}
	got, err := s.RunBotScript(t.Context(), req)
	require.NoError(t, err)
	require.True(t, got.Success)
	require.Equal(t, 1, manager.runs)
	require.Equal(t, "run", manager.id)
	require.Equal(t, req.BotUuids, manager.targets)
	require.Equal(t, []bot.ScriptStep{{Action: "move", Pos: &bot.Vec3{X: -1, Y: 65, Z: 3}}, {Action: "wait", Duration: 75}}, manager.steps)
	manager.rejection = errors.New("运行时拒绝")
	got, err = s.RunBotScript(t.Context(), req)
	require.NoError(t, err)
	require.False(t, got.Success)
	require.Equal(t, manager.rejection.Error(), got.Error)
}

func TestRunBotScriptRejectsBeforeDispatch(t *testing.T) {
	const valid = "[{\"action\":\"wait\",\"duration\":75}]"
	for _, tc := range []struct {
		name, id, steps string
		targets         []string
	}{
		{"empty_id", " ", valid, []string{"first"}},
		{"invalid_json", "s", "[", []string{"first"}},
		{"empty_steps", "s", "[]", []string{"first"}},
		{"missing_action", "s", "[{}]", []string{"first"}},
		{"too_many", "s", "[" + strings.Repeat("{\"action\":\"wait\"},", 1024) + "{}]", []string{"first"}},
		{"empty_targets", "s", valid, nil},
		{"duplicate", "s", valid, []string{"first", "first"}},
		{"unknown", "s", valid, []string{"first", "gone"}},
		{"fleet", "s", valid, []string{"first", "owned"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager := &scriptRecorder{}
			s := &Server{botMgr: manager}
			got, err := s.RunBotScript(t.Context(), &workerpb.RunBotScriptRequest{ScriptId: tc.id, StepsJson: tc.steps, BotUuids: tc.targets})
			require.NoError(t, err)
			require.False(t, got.Success)
			require.NotEmpty(t, got.Error)
			require.Zero(t, manager.runs)
		})
	}
}
