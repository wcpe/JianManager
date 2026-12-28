package router

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/internal/testutil/auditcheck"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 仅替换节点客户端，保留会话、角色、实例组、业务服务与审计的真实接线。
type diagnosticsWorker struct {
	workerpb.WorkerServiceClient
	calls   int
	failure string
}

func (w *diagnosticsWorker) SendPluginCommand(_ context.Context, req *workerpb.SendPluginCommandRequest, _ ...grpc.CallOption) (*workerpb.SendPluginCommandResponse, error) {
	w.calls++
	if !req.Wait || req.Command.GetDomain() != "core" || req.Command.GetAction() != "mcp" {
		return nil, errors.New("非诊断桥请求")
	}
	if w.failure != "" {
		return &workerpb.SendPluginCommandResponse{Error: w.failure}, nil
	}
	var rpc struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	if err := json.Unmarshal([]byte(req.Command.PayloadJson), &rpc); err != nil {
		return nil, err
	}
	var result any
	switch rpc.Method {
	case "tools/list":
		result = json.RawMessage(`{"tools":[{"name":"thread_top"},{"name":"thread_dump"},{"name":"thread_deadlocks"},{"name":"player_lookup"},{"name":"log_tail"},{"name":"log_search"},{"name":"network_forensics_query"},{"name":"network_forensics_status"},{"name":"server_command"}]}`)
	case "tools/call":
		text := map[string]string{
			"thread_top":               `{"available":true,"threads":[{"id":8,"name":"Server thread","state":"RUNNABLE","cpuTimeNanos":7}]}`,
			"player_lookup":            `{"online":true,"name":"private-fixture","ping":14,"gameMode":"SURVIVAL","inventory":[]}`,
			"log_search":               `{"file":"private-fixture","hits":[{"offset":5,"text":"[ServerProbe] Enabling ServerProbe v2.0.1"}],"nextOffset":30,"truncated":true}`,
			"network_forensics_status": `{"available":true,"droppedRecords":0}`,
			"network_forensics_query":  `{"records":[{"capturedAtMs":1500,"direction":"INGRESS","packetType":"bukkit.ServerboundKeepAlivePacket","length":12,"payloadBase64":"private-fixture"}],"hasNextPage":false}`,
		}[rpc.Params.Name]
		if text == "" {
			return nil, errors.New("非预期的诊断调用")
		}
		result = gin.H{"content": []gin.H{{"type": "text", "text": text}}}
	default:
		return nil, errors.New("非预期的请求方法")
	}
	out, err := json.Marshal(gin.H{"jsonrpc": "2.0", "id": rpc.ID, "result": result})
	return &workerpb.SendPluginCommandResponse{Success: true, Output: string(out), RequestId: req.Command.RequestId}, err
}

type diagnosticsFixture struct {
	db          *gorm.DB
	router      *gin.Engine
	worker      *diagnosticsWorker
	accessLog   *accessRecorder
	id, groupID uint
	admin, path string
}

func setupDiagnostics(t *testing.T) diagnosticsFixture {
	t.Helper()
	db := setupTestDB(t)
	node := createTestNode(t, db)
	worker := &diagnosticsWorker{}
	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest(node.UUID, worker)
	accessLog := &accessRecorder{}
	r := setupTestRouterWithAccess(db, pool, nil, nil, accessLog.config())
	admin := getAdminToken(t, r)
	groupID := createGroupViaAPI(t, r, admin, "diagnostics")
	inst := model.Instance{NodeID: node.ID, Name: "diagnostics", Type: model.InstanceTypeMinecraftJava, Role: model.InstanceRoleBackend, ProcessType: model.ProcessTypeDirect, Status: model.InstanceStatusRunning, ProbePort: 9300}
	require.NoError(t, db.Create(&inst).Error)
	require.NoError(t, db.Create(&model.GroupInstance{GroupID: groupID, InstanceID: inst.ID}).Error)
	return diagnosticsFixture{
		db: db, router: r, worker: worker, accessLog: accessLog,
		id: inst.ID, groupID: groupID, admin: admin,
		path: "/api/v1/instances/" + itoa(inst.ID) + "/probe/diagnostics",
	}
}

func (f diagnosticsFixture) countAudits(t *testing.T) int64 {
	t.Helper()
	var count int64
	require.NoError(t, f.db.Model(&model.AuditLog{}).Count(&count).Error)
	return count
}

func (f diagnosticsFixture) checkAudit(t *testing.T, before int64, category, code string, truncated bool) uint {
	t.Helper()
	require.Equal(t, before+1, f.countAudits(t), "只应新增一条专用摘要，不得重复落通用审计")
	var row model.AuditLog
	require.NoError(t, f.db.Last(&row).Error)
	require.Equal(t, "probe.diagnostics", row.Action)
	require.Equal(t, "instance", row.TargetType)
	require.Equal(t, itoa(f.id), row.TargetID)
	require.Empty(t, row.IP)
	require.Empty(t, row.Error)
	require.Equal(t, code != "OK", row.Failed)
	var detail map[string]any
	require.NoError(t, json.Unmarshal([]byte(row.Detail), &detail))
	require.Len(t, detail, 4)
	require.Equal(t, category, detail["category"])
	require.Equal(t, code, detail["resultCode"])
	require.GreaterOrEqual(t, detail["durationMs"], float64(0))
	require.Equal(t, truncated, detail["truncated"])
	return row.UserID
}

func TestProbeDiagnosticsSessionAndAudit(t *testing.T) {
	f := setupDiagnostics(t)
	jwt := gateUserToken(t, f.router, f.db, service.NewAuthzService(f.db), service.NewUserService(f.db), "observer", []string{"instance.read", "monitor.read", "player.read", "log.read"}, f.groupID)
	uid := findUserIDByUsername(t, f.db, "observer")
	for _, tc := range []struct {
		category  string
		body      any
		data      string
		truncated bool
	}{
		{"catalog", nil, `{"categories":["threads","player","logs","evidence"]}`, false},
		{"threads", gin.H{"mode": "top"}, `{"threads":[{"id":8,"name":"Server thread","state":"RUNNABLE","cpuTimeNanos":7,"stack":[]}]}`, false},
		{"player", gin.H{"name": "private-fixture"}, `{"online":true,"ping":14,"health":null,"foodLevel":null,"xpLevel":null,"gameMode":"SURVIVAL","inventoryCount":0}`, false},
		{"logs", gin.H{"mode": "search", "query": "private-query"}, `{"lines":[{"offset":5,"lineNumber":null,"text":"Enabling ServerProbe"}],"nextOffset":30,"lineNumbersExact":false}`, true},
		{"evidence", gin.H{"sinceMs": 1000, "untilMs": 2000}, `{"records":[{"capturedAtMs":1500,"direction":"INGRESS","packetType":"bukkit.ServerboundKeepAlivePacket","length":12}],"hasNextPage":false}`, false},
	} {
		t.Run(tc.category, func(t *testing.T) {
			method, path := "POST", f.path+"/"+tc.category
			if tc.category == "catalog" {
				method, path = "GET", f.path
			}
			before := f.countAudits(t)
			w := makeRequest(f.router, method, path, tc.body, jwt)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			require.LessOrEqual(t, w.Body.Len(), 256<<10)
			res := parseJSON(t, w)
			require.Len(t, res, 5)
			require.Equal(t, true, res["available"])
			require.Equal(t, "", res["reasonCode"])
			require.Equal(t, tc.truncated, res["truncated"])
			_, err := time.Parse(time.RFC3339, res["collectedAt"].(string))
			require.NoError(t, err)
			data, err := json.Marshal(res["data"])
			require.NoError(t, err)
			require.JSONEq(t, tc.data, string(data))
			require.Equal(t, uid, f.checkAudit(t, before, tc.category, "OK", tc.truncated))
		})
	}
}

func TestProbeDiagnosticsGuardsAndFilteredCatalog(t *testing.T) {
	f := setupDiagnostics(t)
	authz, users := service.NewAuthzService(f.db), service.NewUserService(f.db)
	viewer := gateUserToken(t, f.router, f.db, authz, users, "viewer", []string{"instance.read", "monitor.read"}, f.groupID)
	w := makeRequest(f.router, "GET", f.path, nil, viewer)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, map[string]any{"categories": []any{"threads"}}, parseJSON(t, w)["data"])
	w = makeRequest(f.router, "POST", "/api/v1/user/tokens", gin.H{"name": "diagnostics-cli"}, f.admin)
	require.Equal(t, http.StatusCreated, w.Code)
	cli := parseJSON(t, w)["plaintext"].(string)
	agent := statsIssueAgentToken(t, f.router, f.admin, []uint{f.id})
	outsider := gateUserToken(t, f.router, f.db, authz, users, "outside", []string{"instance.read", "monitor.read", "player.read", "log.read"}, 0)
	instanceOnly := gateUserToken(t, f.router, f.db, authz, users, "instonly", []string{"instance.read"}, f.groupID)
	monitorOnly := gateUserToken(t, f.router, f.db, authz, users, "mononly", []string{"monitor.read"}, f.groupID)
	for _, tc := range []struct {
		name, token, category string
		status                int
		code                  string
	}{
		{"匿名", "", "catalog", 401, "UNAUTHORIZED"},
		{"外部令牌", agent, "threads", 401, "UNAUTHORIZED"},
		{"管理员自助令牌", cli, "catalog", 403, "FORBIDDEN"},
		{"自助令牌查询", cli, "threads", 403, "FORBIDDEN"},
		{"缺监控权限", instanceOnly, "catalog", 403, "FORBIDDEN"},
		{"缺实例权限", monitorOnly, "threads", 403, "FORBIDDEN"},
		{"缺玩家权限", viewer, "player", 403, "FORBIDDEN"},
		{"缺日志权限", viewer, "logs", 403, "FORBIDDEN"},
		{"缺取证权限", viewer, "evidence", 403, "FORBIDDEN"},
		{"组外目录", outsider, "catalog", 404, "NOT_FOUND"},
		{"组外查询", outsider, "player", 404, "NOT_FOUND"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			method, path := "POST", f.path+"/"+tc.category
			var body any = gin.H{"name": "private-fixture"}
			if tc.category == "catalog" {
				method, path, body = "GET", f.path, nil
			}
			before, calls := f.countAudits(t), f.worker.calls
			w := makeRequest(f.router, method, path, body, tc.token)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			require.Equal(t, tc.code, parseJSON(t, w)["error"])
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			require.Equal(t, calls, f.worker.calls)
			uid := f.checkAudit(t, before, tc.category, tc.code, false)
			if tc.status != 401 {
				require.NotZero(t, uid)
			}
		})
	}
}

func TestProbeDiagnosticsBoundedInput(t *testing.T) {
	f := setupDiagnostics(t)
	beforePaths := f.accessLog.snapshot()
	require.Contains(t, beforePaths, "/api/v1/setup")
	for _, tc := range []struct {
		method, path, body string
		status             int
		code               string
	}{
		{"GET", f.path + "?name=private-fixture", "", 400, "INVALID_REQUEST"},
		{"GET", f.path, `{}`, 400, "INVALID_REQUEST"},
		{"POST", f.path + "/logs?query=private-query", `{"mode":"tail"}`, 400, "INVALID_REQUEST"},
		{"POST", f.path + "/player", `{"name":"private-fixture","tool":"server_command"}`, 400, "INVALID_REQUEST"},
		{"POST", f.path + "/threads", `{"mode":"top"}{}`, 400, "INVALID_REQUEST"},
		{"POST", f.path + "/threads", `{"mode":"top"}` + strings.Repeat(" ", 32<<10), 400, "INVALID_REQUEST"},
		{"GET", "/api/v1/instances/0/probe/diagnostics", "", 400, "INVALID_REQUEST"},
		{"GET", "/api/v1/instances/private-fixture/probe/diagnostics", "", 400, "INVALID_REQUEST"},
		{"GET", "/api/v1/instances/9999/probe/diagnostics", "", 404, "NOT_FOUND"},
	} {
		reader := strings.NewReader(tc.body)
		req := httptest.NewRequest(tc.method, tc.path, reader)
		req.Header.Set("Authorization", "Bearer "+f.admin)
		req.Header.Set("Content-Type", "application/json")
		req.ContentLength = -1
		req.TransferEncoding = []string{"chunked"}
		w := httptest.NewRecorder()
		before := f.countAudits(t)
		f.router.ServeHTTP(w, req)
		require.Equal(t, tc.status, w.Code, w.Body.String())
		require.Equal(t, tc.code, parseJSON(t, w)["error"])
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		require.LessOrEqual(t, len(tc.body)-reader.Len(), (4<<10)+1, "分块请求不能被通用审计或处理器无界读入")
		require.Equal(t, before+1, f.countAudits(t))
		var row model.AuditLog
		require.NoError(t, f.db.Last(&row).Error)
		require.Equal(t, "probe.diagnostics", row.Action)
		require.Empty(t, row.Error)
		switch row.TargetID {
		case "0", itoa(f.id), "9999":
		default:
			t.Fatal("诊断审计不得记录非法的原始实例标识")
		}
		fields := auditcheck.Detail(t, row.Detail, "category", "resultCode", "durationMs", "truncated")
		require.Equal(t, tc.code, fields["resultCode"])
		require.Equal(t, false, fields["truncated"])
		require.GreaterOrEqual(t, fields["durationMs"], float64(0))
		switch fields["category"] {
		case "catalog", "threads", "player", "logs":
		default:
			t.Fatal("诊断审计不得记录请求原文")
		}
		require.NotContains(t, w.Body.String(), "private-")
	}
	require.Zero(t, f.worker.calls)
	require.Equal(t, beforePaths, f.accessLog.snapshot(), "诊断请求不应进入访问日志")
	const base = "/api/v1/instances/:id/probe/diagnostics"
	var registered []string
	for _, route := range f.router.Routes() {
		if route.Path == base || strings.HasPrefix(route.Path, base+"/") {
			registered = append(registered, route.Method+" "+route.Path)
		}
	}
	require.ElementsMatch(t, []string{"GET " + base, "POST " + base + "/threads", "POST " + base + "/player", "POST " + base + "/logs", "POST " + base + "/evidence"}, registered)
}

func TestProbeDiagnosticsInternalError(t *testing.T) {
	for _, table := range []string{"group_instances", "instances"} {
		t.Run(table, func(t *testing.T) {
			f := setupDiagnostics(t)
			viewer := gateUserToken(t, f.router, f.db, service.NewAuthzService(f.db), service.NewUserService(f.db), "observer", []string{"instance.read", "monitor.read"}, f.groupID)
			// 只在实例组判定或实例寻址阶段注入故障，保留真实身份校验和审计写入。
			require.NoError(t, f.db.Callback().Query().Before("gorm:query").Register("diagnostics:query_error", func(tx *gorm.DB) {
				if tx.Statement.Table == table {
					_ = tx.AddError(errors.New("private-database-error"))
				}
			}))
			if table == "group_instances" {
				ordinary := makeRequest(f.router, "GET", "/api/v1/instances/"+itoa(f.id), nil, viewer)
				require.Equal(t, http.StatusNotFound, ordinary.Code, "普通实例接口保持原有隐藏语义")
			}
			before := f.countAudits(t)
			w := makeRequest(f.router, "GET", f.path, nil, viewer)
			require.Equal(t, http.StatusInternalServerError, w.Code)
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			require.Equal(t, "INTERNAL_ERROR", parseJSON(t, w)["error"])
			require.NotContains(t, w.Body.String(), "private-")
			require.Zero(t, f.worker.calls)
			f.checkAudit(t, before, "catalog", "INTERNAL_ERROR", false)
		})
	}
}

func TestProbeDiagnosticsUnavailable(t *testing.T) {
	f := setupDiagnostics(t)
	for _, tc := range []struct {
		status        model.InstanceStatus
		port          int
		failure, code string
	}{
		{model.InstanceStatusStopped, 9300, "", "INSTANCE_STOPPED"},
		{model.InstanceStatusRunning, 0, "", "PROBE_NOT_DEPLOYED"},
		{model.InstanceStatusRunning, 9300, "探针未连接", "PROBE_DISCONNECTED"},
		{model.InstanceStatusRunning, 9300, "private-upstream-failure", "UPSTREAM_ERROR"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			require.NoError(t, f.db.Model(&model.Instance{}).Where("id = ?", f.id).Updates(map[string]any{"status": tc.status, "probe_port": tc.port}).Error)
			f.worker.failure = tc.failure
			before, calls := f.countAudits(t), f.worker.calls
			w := makeRequest(f.router, "POST", f.path+"/logs", gin.H{"mode": "search", "query": "private-query"}, f.admin)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			res := parseJSON(t, w)
			require.Len(t, res, 5)
			require.Equal(t, false, res["available"])
			require.Equal(t, tc.code, res["reasonCode"])
			require.Nil(t, res["data"])
			require.NotContains(t, w.Body.String(), "private-")
			if tc.failure == "" {
				require.Equal(t, calls, f.worker.calls)
			}
			f.checkAudit(t, before, "logs", tc.code, false)
		})
	}
}
