package router

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type pluginObservationWorker struct {
	workerpb.WorkerServiceClient
	uuid         string
	reads, calls int
	inspect      func(int, *workerpb.ManagedProcessInspectResponse)
	mutate       func()
	text         string
}

func (w *pluginObservationWorker) InspectManagedProcess(_ context.Context, req *workerpb.ManagedProcessInspectRequest, _ ...grpc.CallOption) (*workerpb.ManagedProcessInspectResponse, error) {
	w.reads++
	if req.InstanceUuid != w.uuid || req.Pid != 400 {
		return nil, errors.New("unexpected process")
	}
	resp := &workerpb.ManagedProcessInspectResponse{Success: true, RootPid: 400,
		Target:   &workerpb.ManagedProcessInfo{Pid: 400, Name: "wrapper", IsRoot: true, StartedAtUnixMs: 101, CommandSummary: "private-fixture"},
		Children: []*workerpb.ManagedProcessInfo{{Pid: 410, Name: "java", StartedAtUnixMs: 102}},
	}
	if w.inspect != nil {
		w.inspect(w.reads, resp)
	}
	return resp, nil
}

func (w *pluginObservationWorker) SendPluginCommand(_ context.Context, req *workerpb.SendPluginCommandRequest, _ ...grpc.CallOption) (*workerpb.SendPluginCommandResponse, error) {
	w.calls++
	if req.InstanceUuid != w.uuid || !req.Wait || req.Command.GetDomain() != "core" || req.Command.GetAction() != "mcp" {
		return nil, errors.New("unexpected destination")
	}
	var msg struct {
		Method string
		Params struct {
			Name      string
			Arguments map[string]any
		}
	}
	if json.Unmarshal([]byte(req.Command.GetPayloadJson()), &msg) != nil || msg.Method != "tools/call" || msg.Params.Name != "plugin_list" || len(msg.Params.Arguments) != 0 {
		return nil, errors.New("unexpected method")
	}
	if w.mutate != nil {
		w.mutate()
	}
	if w.text == "" {
		return &workerpb.SendPluginCommandResponse{Error: "private-fixture"}, nil
	}
	out, err := json.Marshal(gin.H{"jsonrpc": "2.0", "id": 1, "result": gin.H{"content": []gin.H{{"type": "text", "text": w.text}}}})
	return &workerpb.SendPluginCommandResponse{Success: true, Output: string(out), RequestId: req.Command.RequestId}, err
}

func runtimePluginFixture(t *testing.T) (diagnosticsFixture, *pluginObservationWorker) {
	t.Helper()
	db := setupTestDB(t)
	node := createTestNode(t, db)
	w := &pluginObservationWorker{text: `{"available":true,"plugins":[{"name":"Example","version":"1.2.0-SNAPSHOT","enabled":true,"author":"private-fixture","loaderSummary":"private-fixture"},{"name":"Disabled","version":"1.0","enabled":false}]}`}
	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest(node.UUID, w)
	log := &accessRecorder{}
	r := setupTestRouterWithAccess(db, pool, nil, nil, log.config())
	admin := getAdminToken(t, r)
	groupID := createGroupViaAPI(t, r, admin, "runtime-plugins")
	inst := model.Instance{NodeID: node.ID, Name: "sample", Type: model.InstanceTypeMinecraftJava, Role: model.InstanceRoleBackend, ProcessType: model.ProcessTypeDaemon, Status: model.InstanceStatusRunning, PID: 400, ProbePort: 9300}
	require.NoError(t, db.Create(&inst).Error)
	require.NoError(t, db.Create(&model.GroupInstance{GroupID: groupID, InstanceID: inst.ID}).Error)
	w.uuid = inst.UUID
	return diagnosticsFixture{db: db, router: r, accessLog: log, id: inst.ID, groupID: groupID, admin: admin,
		path: "/api/v1/instances/" + itoa(inst.ID) + "/plugins/runtime"}, w
}

func TestRuntimePluginsProjectionAndAuthorization(t *testing.T) {
	f, worker := runtimePluginFixture(t)
	az, users := service.NewAuthzService(f.db), service.NewUserService(f.db)
	both := []string{"instance.read", "monitor.read"}
	viewer := gateUserToken(t, f.router, f.db, az, users, "observer", both, f.groupID)
	outsider := gateUserToken(t, f.router, f.db, az, users, "outside", both, 0)
	readOnly := gateUserToken(t, f.router, f.db, az, users, "instonly", []string{"instance.read", "file.read"}, f.groupID)
	probeOnly := gateUserToken(t, f.router, f.db, az, users, "mononly", []string{"monitor.read"}, f.groupID)
	cliReply := makeRequest(f.router, http.MethodPost, "/api/v1/user/tokens", gin.H{"name": "fixture-cli"}, f.admin)
	require.Equal(t, http.StatusCreated, cliReply.Code)
	cli := parseJSON(t, cliReply)["plaintext"].(string)
	agent := statsIssueAgentToken(t, f.router, f.admin, []uint{f.id})
	for _, tc := range []struct {
		token, url string
		body       any
		status     int
	}{
		{"", f.path, nil, 401}, {agent, f.path, nil, 401}, {cli, f.path, nil, 403},
		{readOnly, f.path, nil, 403}, {probeOnly, f.path, nil, 403}, {outsider, f.path, nil, 404},
		{viewer, f.path + "?tool=private-fixture", nil, 400}, {viewer, f.path, gin.H{"tool": "private-fixture"}, 400},
	} {
		resp := makeRequest(f.router, http.MethodGet, tc.url, tc.body, tc.token)
		require.Equal(t, tc.status, resp.Code)
		require.Equal(t, "no-store", resp.Header().Get("Cache-Control"))
		require.NotContains(t, resp.Body.String(), "private-fixture")
	}
	require.Zero(t, worker.reads)
	require.Zero(t, worker.calls)
	before := f.countAudits(t)
	resp := makeRequest(f.router, http.MethodGet, f.path, nil, viewer)
	require.Equal(t, http.StatusOK, resp.Code)
	require.JSONEq(t, `{"instanceId":`+itoa(f.id)+`,"pid":400,"available":true,"plugins":[{"name":"Example","version":"1.2.0-SNAPSHOT","enabled":true},{"name":"Disabled","version":"1.0","enabled":false}]}`, resp.Body.String())
	require.Equal(t, 2, worker.reads)
	require.Equal(t, 1, worker.calls)
	f.checkAudit(t, before, "runtime_plugins", "OK", false)
	require.NotContains(t, strings.Join(f.accessLog.snapshot(), " "), "private-fixture")
}

func TestRuntimePluginsRejectsIncompleteOrStaleEvidence(t *testing.T) {
	f, w := runtimePluginFixture(t)
	unavailable := func() {
		t.Helper()
		resp := makeRequest(f.router, http.MethodGet, f.path, nil, f.admin)
		require.Equal(t, http.StatusOK, resp.Code)
		require.JSONEq(t, `{"instanceId":`+itoa(f.id)+`,"pid":0,"available":false,"plugins":[]}`, resp.Body.String())
	}
	good := w.text
	for _, body := range []string{
		"", "private-fixture", `{"available":false,"plugins":[]}`, `{"available":true}`,
		`{"available":true,"plugins":[{"name":"Example","version":"1"}]}`,
		`{"available":true,"plugins":[{"name":"Example","version":"private-fixture=invalid","enabled":true}]}`,
		`{"available":true,"plugins":[{"name":"Example","version":"1","enabled":true},{"name":"example","version":"2","enabled":true}]}`,
	} {
		w.text = body
		unavailable()
	}
	w.text = good
	for _, change := range []func(*workerpb.ManagedProcessInspectResponse){
		func(r *workerpb.ManagedProcessInspectResponse) { r.RootPid++ },
		func(r *workerpb.ManagedProcessInspectResponse) { r.Target.StartedAtUnixMs++ },
		func(r *workerpb.ManagedProcessInspectResponse) { r.Children[0].Pid++ },
		func(r *workerpb.ManagedProcessInspectResponse) { r.Children[0].StartedAtUnixMs++ },
		func(r *workerpb.ManagedProcessInspectResponse) { r.Children = nil },
		func(r *workerpb.ManagedProcessInspectResponse) { r.Children = append(r.Children, r.Children[0]) },
	} {
		w.reads = 0
		w.inspect = func(n int, r *workerpb.ManagedProcessInspectResponse) {
			if n == 2 {
				change(r)
			}
		}
		unavailable()
		require.Equal(t, 2, w.reads)
	}
	w.inspect = nil
	write := func(field string, value any) {
		require.NoError(t, f.db.Model(&model.Instance{}).Where("id = ?", f.id).Update(field, value).Error)
	}
	w.mutate = func() { write("lifecycle_revision", 1) }
	unavailable()
	w.mutate = func() { write("work_dir", "new-root") }
	unavailable()
	w.mutate = func() { write("status", model.InstanceStatusStopped) }
	unavailable()
	calls := w.calls
	unavailable()
	require.Equal(t, calls, w.calls)
}

func TestRuntimePluginsMembershipRevokedInFlight(t *testing.T) {
	f, w := runtimePluginFixture(t)
	viewer := gateUserToken(t, f.router, f.db, service.NewAuthzService(f.db), service.NewUserService(f.db), "reader", []string{"instance.read", "monitor.read"}, f.groupID)
	uid := findUserIDByUsername(t, f.db, "reader")
	w.mutate = func() {
		require.NoError(t, f.db.Where("user_id = ? AND group_id = ?", uid, f.groupID).Delete(&model.GroupMember{}).Error)
	}
	resp := makeRequest(f.router, http.MethodGet, f.path, nil, viewer)
	require.Equal(t, http.StatusNotFound, resp.Code)
	require.Equal(t, 1, w.calls)
	require.NotContains(t, resp.Body.String(), "Example")
}

func TestRuntimePluginsRechecksBindingAfterLastWorkerRead(t *testing.T) {
	f, w := runtimePluginFixture(t)
	w.inspect = func(n int, r *workerpb.ManagedProcessInspectResponse) {
		if n == 2 {
			require.NoError(t, f.db.Model(&model.Instance{}).Where("id = ?", f.id).Update("p_id", 401).Error)
		}
	}
	resp := makeRequest(f.router, http.MethodGet, f.path, nil, f.admin)
	require.Equal(t, http.StatusOK, resp.Code)
	require.Equal(t, 2, w.reads)
	require.Equal(t, false, parseJSON(t, resp)["available"])
	require.NotContains(t, resp.Body.String(), "Example")
}
