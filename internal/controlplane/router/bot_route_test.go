package router

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type botRouteWorker struct {
	*botLoadHTTPWorker
	config   string
	host     string
	port     int32
	commands []string
}

func (w *botRouteWorker) ReadFile(_ context.Context, req *workerpb.ReadFileRequest, _ ...grpc.CallOption) (*workerpb.ReadFileResponse, error) {
	files := map[string]string{"config.yml": w.config, "server.properties": "server-port=25566\nonline-mode=false", "spigot.yml": "settings: {bungeecord: true}"}
	return &workerpb.ReadFileResponse{Content: []byte(files[req.Path])}, nil
}

func (w *botRouteWorker) ApplyBotBatch(ctx context.Context, req *workerpb.ApplyBotBatchRequest, opts ...grpc.CallOption) (*workerpb.ApplyBotBatchResponse, error) {
	if len(req.Assignments) > 0 {
		w.host = req.Assignments[0].Host
		w.port = req.Assignments[0].Port
	}
	return w.botLoadHTTPWorker.ApplyBotBatch(ctx, req, opts...)
}

func (w *botRouteWorker) ApplyBotCommandSchedules(_ context.Context, req *workerpb.ApplyBotCommandSchedulesRequest, _ ...grpc.CallOption) (*workerpb.ApplyBotCommandSchedulesResponse, error) {
	resp := &workerpb.ApplyBotCommandSchedulesResponse{}
	for _, item := range req.Items {
		for _, occ := range item.Plan.Occurrences {
			w.commands = append(w.commands, occ.Command)
		}
		resp.Results = append(resp.Results, &workerpb.ApplyBotCommandScheduleItemResult{Disposition: "accepted", BotUuid: item.BotUuid})
	}
	return resp, nil
}

func TestBotRouteCheckAndChangedBeforeDispatch(t *testing.T) {
	db, pool, worker, ctx := setupBotLoadHTTP(t, 50)
	const valid = `online_mode: false
ip_forward: true
listeners: [{host: "127.0.0.1:25565", priorities: [lobby, zone]}]
servers: {zone: {address: "127.0.0.1:25566"}}
unrelated_key: should-not-be-returned`
	w := &botRouteWorker{botLoadHTTPWorker: worker, config: valid}
	pool.SetWorkerClientForTest(ctx.node.UUID, w)
	require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", ctx.instanceID).Updates(map[string]any{"role": "backend", "status": "RUNNING", "server_port": 25566, "work_dir": "backend-test"}).Error)
	proxy := model.Instance{NodeID: ctx.node.ID, Name: "route-proxy", WorkDir: "proxy-test", Status: model.InstanceStatusRunning, Role: model.InstanceRoleProxy, ServerPort: 25565}
	require.NoError(t, db.Create(&proxy).Error)
	reg := model.ServerRegistration{ProxyID: proxy.ID, BackendID: ctx.instanceID, Alias: "zone", Enabled: true}
	require.NoError(t, db.Create(&reg).Error)
	url := "/api/v1/bots/route-check?instanceId=" + itoa(ctx.instanceID) + "&proxyId=" + itoa(proxy.ID)
	check := makeRequest(ctx.router, http.MethodGet, url, nil, ctx.token)
	require.Equal(t, 200, check.Code, check.Body.String())
	require.NotContains(t, check.Body.String(), "should-not-be-returned")
	require.Equal(t, true, parseJSON(t, check)["ready"], check.Body.String())
	member := getMemberToken(t, ctx.router, "bot-route-other", "password123")
	hidden := makeRequest(ctx.router, http.MethodGet, url, nil, member)
	require.Contains(t, []int{403, 404}, hidden.Code)
	require.NotContains(t, hidden.Body.String(), proxy.Name)
	const root = "/api/v1/bots/stress-sessions"
	req := map[string]any{
		"instanceId": ctx.instanceID, "count": 1, "namePrefix": "zone",
		"config":          map[string]any{"proxyId": proxy.ID, "proxyAlias": "zone", "server": ctx.node.Host, "port": 25565, "auth": "offline"},
		"loadProfile":     map[string]any{"type": "stable", "targetBots": 1, "rampUpSeconds": 0, "durationSeconds": 60},
		"commandSchedule": map[string]any{"durationMs": 5000, "commands": []any{map[string]any{"id": "join_backend", "atMs": 3000, "command": "/server zone"}}},
	}
	created := makeRequest(ctx.router, http.MethodPost, root, req, ctx.token)
	require.Equal(t, 201, created.Code, created.Body.String())
	id := uint(parseJSON(t, created)["id"].(float64))
	session := root + "/" + itoa(id)
	wrong := makeRequest(ctx.router, http.MethodPost, session+"/preflight", map[string]any{"executorNodeIds": []uint{ctx.node.ID + 1}}, ctx.token)
	require.Equal(t, http.StatusConflict, wrong.Code)
	w.config = "invalid: file"
	denied := makeRequest(ctx.router, http.MethodPost, session+"/preflight", nil, ctx.token)
	require.Equal(t, http.StatusConflict, denied.Code)
	w.config = valid
	plan := preflightBotLoadSession(t, ctx, id, nil)
	start := map[string]any{"planToken": plan["planToken"]}
	w.config = "removed: true"
	denied = makeRequest(ctx.router, http.MethodPost, session+"/start", start, ctx.token)
	require.Equal(t, http.StatusConflict, denied.Code)
	assertBotLoadStartHasNoRows(t, db, id)
	w.config = valid
	ok := makeRequest(ctx.router, http.MethodPost, session+"/start", start, ctx.token)
	require.Equal(t, http.StatusAccepted, ok.Code, ok.Body.String())
	require.Equal(t, ctx.node.Host, w.host)
	require.EqualValues(t, 25565, w.port)
	require.Equal(t, []string{"/server zone"}, w.commands)
}
