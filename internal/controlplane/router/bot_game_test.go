package router

import (
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"testing"
)

func TestBotGameHTTP(t *testing.T) {
	db, _, _, ctx := setupBotLoadHTTP(t, 5)
	b := model.Bot{InstanceID: ctx.instanceID, Name: "Pilot", Behavior: "idle", Status: model.BotStatusConnected}
	require.NoError(t, db.Create(&b).Error)
	path := "/api/v1/bots/" + itoa(b.ID)
	member := getMemberToken(t, ctx.router, "outside", "password123")
	for _, suffix := range []string{"/game", "/automation"} {
		require.Contains(t, []int{403, 404}, makeRequest(ctx.router, "GET", path+suffix, nil, member).Code)
	}
	require.Equal(t, 501, makeRequest(ctx.router, "GET", path+"/game", nil, ctx.token).Code)
	for _, step := range []map[string]any{
		{"kind": "chat", "params": map[string]any{"action": "chat", "text": "hello", "connection": "fake"}},
		{"kind": "wait_ready", "id": 45}, {"kind": "wait_ready", "params": map[string]any{"action": "attack", "entityId": 1}},
	} {
		w := makeRequest(ctx.router, "POST", path+"/automation", map[string]any{"steps": []any{step}}, ctx.token)
		require.Equal(t, 400, w.Code, w.Body.String())
	}
	w := makeRequest(ctx.router, "POST", path+"/game/actions", map[string]any{"botId": "different", "connection": "fake", "action": "jump"}, ctx.token)
	require.Equal(t, 400, w.Code)
	require.NoError(t, db.Model(&b).Update("load_batch_id", 1).Error)
	require.Equal(t, 409, makeRequest(ctx.router, "GET", path+"/game", nil, ctx.token).Code)
}
