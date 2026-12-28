package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 只在节点客户端边界替换回执，覆盖实例寻址、固定指令、双层解码与最终序列化。
type diagnosticsWorker struct {
	workerpb.WorkerServiceClient
	t            *testing.T
	instanceUUID string
	outputs      []string
	requests     []string
	deadlines    []time.Time
	reply        func(context.Context) (*workerpb.SendPluginCommandResponse, error)
}

func (w *diagnosticsWorker) SendPluginCommand(ctx context.Context, req *workerpb.SendPluginCommandRequest, _ ...grpc.CallOption) (*workerpb.SendPluginCommandResponse, error) {
	t := w.t
	require.Equal(t, w.instanceUUID, req.InstanceUuid)
	require.True(t, req.Wait)
	require.Equal(t, "core", req.Command.Domain)
	require.Equal(t, "mcp", req.Command.Action)
	require.NotEmpty(t, req.Command.RequestId)
	deadline, ok := ctx.Deadline()
	require.True(t, ok)
	require.LessOrEqual(t, time.Until(deadline), businessDispatchTimeout)
	w.deadlines = append(w.deadlines, deadline)
	w.requests = append(w.requests, req.Command.PayloadJson)
	if w.reply != nil {
		return w.reply(ctx)
	}
	require.NotEmpty(t, w.outputs, "不应有额外的节点往返")
	output := w.outputs[0]
	w.outputs = w.outputs[1:]
	return &workerpb.SendPluginCommandResponse{Success: true, Output: output, RequestId: req.Command.RequestId}, nil
}

func newDiagnosticsFixture(t *testing.T) (*BusinessService, uint, *diagnosticsWorker) {
	t.Helper()
	db := newBusinessTestDB(t)
	node := model.Node{Name: "diagnostics", UUID: "test-node"}
	require.NoError(t, db.Create(&node).Error)
	inst := mkBizInstance(t, db, "diagnostics", node.ID)
	require.NoError(t, db.Model(inst).Update("probe_port", 29942).Error)
	worker := &diagnosticsWorker{t: t, instanceUUID: inst.UUID}
	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest(node.UUID, worker)
	return NewBusinessService(db, pool), inst.ID, worker
}

func diagnosticReply(text string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":%q}]}}`, text)
}

func diagnosticJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

func diagnosticResult(t *testing.T, svc *BusinessService, id uint, category, body, reason string) ProbeDiagnosticsResult {
	t.Helper()
	r, err := svc.ProbeDiagnostics(context.Background(), id, category, []byte(body))
	require.NoError(t, err)
	require.Equal(t, reason, r.ReasonCode)
	require.Equal(t, reason == "", r.Available)
	_, err = time.Parse(time.RFC3339, r.CollectedAt)
	require.NoError(t, err)
	require.True(t, strings.HasSuffix(r.CollectedAt, "Z"))
	serialized := diagnosticJSON(t, r)
	require.LessOrEqual(t, len(serialized), 256<<10)
	if !r.Available {
		require.Nil(t, r.Data)
		require.JSONEq(t, fmt.Sprintf(`{"available":false,"reasonCode":%q,"data":null,"collectedAt":%q,"truncated":false}`, reason, r.CollectedAt), serialized)
	}
	return r
}

func TestProbeDiagnosticsRejectBeforeDispatch(t *testing.T) {
	svc := NewBusinessService(nil, nil)
	svc.SetDevMode(true)
	for _, tt := range []struct{ category, body string }{
		{"server_command", `{}`}, {"catalog", `{}`}, {"catalog", ` `},
		{"threads", ``}, {"threads", `null`}, {"threads", `[]`}, {"threads", `{"mode":"dump"} {}`},
		{"threads", `{"mode":"top","name":"server_command"}`}, {"threads", `{"mode":"top","LIMIT":1}`},
		{"threads", `{"mode":"top","limit":null}`}, {"threads", `{"mode":"top","limit":0}`},
		{"threads", `{"mode":"top","limit":201}`}, {"threads", `{"mode":"top","limit":"10"}`},
		{"threads", `{"mode":"top","limit":1.5}`}, {"threads", `{"mode":"top","limit":1,"l\u0069mit":2}`},
		{"threads", `{"mode":"top","threadId":1}`}, {"threads", `{"mode":"deadlocks","threadId":1}`},
		{"threads", `{"mode":"dump","threadId":0}`}, {"threads", `{"mode":"dump","threadId":-1}`},
		{"threads", `{"mode":"dump","threadId":null}`}, {"threads", `{"mode":"arthas_execute"}`},
		{"player", `{}`}, {"player", `{"name":" "}`}, {"player", `{"name":"q","uuid":"x"}`},
		{"player", `{"name":"q","limit":1}`}, {"player", `{"name":"q","arguments":{}}`},
		{"player", `{"name":"` + strings.Repeat("名", 65) + `"}`}, {"player", `{"name":"q"}` + strings.Repeat(" ", 4096)},
		{"player", `{"name":"` + string([]byte{0xff}) + `"}`},
		{"logs", `{"mode":"search"}`}, {"logs", `{"mode":"search","query":"  "}`},
		{"logs", `{"mode":"search","query":"x","offset":-1}`}, {"logs", `{"mode":"tail","offset":0}`},
		{"logs", `{"mode":"search","query":"` + strings.Repeat("词", 257) + `"}`},
		{"logs", `{"mode":"tail","sinceMs":1}`}, {"logs", `{"mode":"tail","query":"x"}`},
		{"evidence", `{"sinceMs":1}`}, {"evidence", `{"sinceMs":0,"untilMs":100}`},
		{"evidence", `{"sinceMs":1,"untilMs":1}`}, {"evidence", `{"sinceMs":2,"untilMs":1}`},
		{"evidence", `{"sinceMs":1,"untilMs":3600002}`}, {"evidence", `{"sinceMs":1,"untilMs":2,"limit":201}`},
		{"evidence", `{"sinceMs":1,"untilMs":3,"direction":""}`}, {"evidence", `{"sinceMs":1,"untilMs":3,"direction":"ingress"}`},
		{"evidence", `{"sinceMs":1,"untilMs":2,"channel":"hidden"}`}, {"evidence", `{"sinceMs":1,"untilMs":2,"cursorId":1}`},
	} {
		_, err := svc.ProbeDiagnostics(context.Background(), 1, tt.category, []byte(tt.body))
		require.ErrorIs(t, err, ErrInvalidBusinessCommand, tt.category)
	}
	_, err := svc.ProbeDiagnostics(context.Background(), 0, "catalog", nil)
	require.ErrorIs(t, err, ErrInvalidBusinessCommand)
}

func TestProbeDiagnosticsInputBoundaries(t *testing.T) {
	name := strings.Repeat("名", 64)
	keyword := strings.Repeat("词", 256)
	body := `{"name":"` + name + `"}`
	body += strings.Repeat(" ", (4<<10)-len(body))
	player, ok := parseDiagnosticsQuery("player", []byte(body))
	require.True(t, ok)
	require.Equal(t, name, player.name)
	_, ok = parseDiagnosticsQuery("player", []byte(body+" "))
	require.False(t, ok)
	logs, ok := parseDiagnosticsQuery("logs", []byte(`{"mode":"search","query":"`+keyword+`","offset":0,"limit":200}`))
	require.True(t, ok)
	require.Equal(t, keyword, logs.keyword)
	require.Equal(t, 200, logs.limit)
}

func TestProbeDiagnosticsCatalog(t *testing.T) {
	svc, id, worker := newDiagnosticsFixture(t)
	svc.SetDevMode(true)
	worker.outputs = []string{`{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"network_forensics_query"},{"name":"log_search"},{"name":"thread_dump"},{"name":"thread_dump"},{"name":"player_lookup","description":"hidden"},{"name":"server_command"}]}}`, `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"thread_top_extra"},{"name":"network_forensics_status"},{"name":"arthas_execute"}]}}`}
	r := diagnosticResult(t, svc, id, "catalog", "", "")
	require.Equal(t, ProbeDiagnosticsCatalog{Categories: []string{"threads", "player", "logs", "evidence"}}, r.Data)
	require.JSONEq(t, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, worker.requests[0])
	r = diagnosticResult(t, svc, id, "catalog", "", "")
	require.JSONEq(t, `{"categories":[]}`, diagnosticJSON(t, r.Data))
	require.False(t, IsReadOnlyProbeDiagnostic("network_forensics_query"))
	require.False(t, IsReadOnlyProbeDiagnostic("network_forensics_status"))
}

func TestProbeDiagnosticsProjections(t *testing.T) {
	svc, id, worker := newDiagnosticsFixture(t)
	for _, tt := range []struct {
		category, body, name, args, text, want string
		truncated                              bool
	}{
		{"threads", `{"mode":"top"}`, "thread_top", `{}`,
			`{"available":true,"threads":[{"id":7,"name":"Server thread","state":"RUNNABLE","cpuTimeNanos":123}]}`,
			`{"threads":[{"id":7,"name":"Server thread","state":"RUNNABLE","cpuTimeNanos":123,"stack":[]}]}`, false},
		{"threads", `{"mode":"dump","threadId":7,"limit":1}`, "thread_dump", `{}`,
			`{"threads":[{"id":6,"name":"other","state":"WAITING","stack":[]},{"id":7,"name":"Server thread","state":"BLOCKED","lockOwnerName":"hidden","lockName":"hidden","stack":["java.base@21/java.lang.Thread.run(Thread.java:1)","x.y.Main.tick(hidden/path:3)"]}],"truncated":true}`,
			`{"threads":[{"id":7,"name":"Server thread","state":"BLOCKED","cpuTimeNanos":null,"stack":["Thread.run","Main.tick"]}]}`, true},
		{"threads", `{"mode":"deadlocks"}`, "thread_deadlocks", `{}`, `{"deadlocked":[]}`, `{"threads":[]}`, false},
		{"player", `{"name":" test "}`, "player_lookup", `{"name":"test"}`,
			`{"name":"hidden","uuid":"hidden","online":true,"gameMode":"SURVIVAL","ping":0,"foodLevel":18,"health":19.5,"xpLevel":5,"inventory":[{"amount":32,"material":"hidden"}],"equipment":[{}],"recentActivity":[{"detail":"hidden"}],"world":"hidden","location":{"x":999}}`,
			`{"online":true,"gameMode":"SURVIVAL","ping":0,"foodLevel":18,"health":19.5,"xpLevel":5,"inventoryCount":1}`, false},
		{"player", `{"name":"test"}`, "player_lookup", `{"name":"test"}`, `{"online":false,"reason":"hidden","gameMode":"hidden"}`,
			`{"online":false,"gameMode":"","ping":null,"foodLevel":null,"health":null,"xpLevel":null,"inventoryCount":null}`, false},
		{"logs", `{"mode":"tail"}`, "log_tail", `{"lines":50}`, `{"file":"hidden","lines":[{"lineNumber":3,"text":"[12:01:02] [Server thread/INFO]: [ServerProbe] Enabling ServerProbe v1.2.3"}],"lineNumbersExact":true,"truncated":false}`,
			`{"lines":[{"lineNumber":3,"offset":null,"text":"Enabling ServerProbe"}],"nextOffset":null,"lineNumbersExact":true}`, false},
		{"logs", `{"mode":"search","query":"ServerProbe","offset":1,"limit":200}`, "log_search", `{"keyword":"ServerProbe","sinceOffset":1,"maxLines":200}`,
			`{"file":"hidden","hits":[{"offset":4,"text":"[ServerProbe] Enabling ServerProbe v2.0.1-SNAPSHOT"}],"nextOffset":999,"truncated":true}`,
			`{"lines":[{"lineNumber":null,"offset":4,"text":"Enabling ServerProbe"}],"nextOffset":999,"lineNumbersExact":false}`, true},
		{"logs", `{"mode":"search","query":"x"}`, "log_search", `{"keyword":"x","sinceOffset":0,"maxLines":50}`, `{"hits":[],"nextOffset":0,"truncated":false}`,
			`{"lines":[],"nextOffset":null,"lineNumbersExact":false}`, false},
		{"logs", `{"mode":"search","query":"x","offset":32}`, "log_search", `{"keyword":"x","sinceOffset":32,"maxLines":50}`, `{"hits":[],"nextOffset":32,"truncated":false}`,
			`{"lines":[],"nextOffset":null,"lineNumbersExact":false}`, false},
		{"logs", `{"mode":"tail","limit":5}`, "log_tail", `{"lines":5}`,
			`{"lines":[{"lineNumber":3,"text":"[12:01:02] [Server thread/INFO]: Stopping server"},{"lineNumber":4,"text":"[12:01:03] [Server thread/WARN]: Can't keep up! Is the server overloaded? Running 2134ms or 42 ticks behind"},{"lineNumber":5,"text":"java.lang.OutOfMemoryError: Java heap space"}],"lineNumbersExact":true,"truncated":false}`,
			`{"lines":[{"lineNumber":3,"offset":null,"text":"Stopping server"},{"lineNumber":4,"offset":null,"text":"Server overloaded"},{"lineNumber":5,"offset":null,"text":"OutOfMemoryError"}],"nextOffset":null,"lineNumbersExact":true}`, false},
		{"evidence", `{"sinceMs":1,"untilMs":3600001,"direction":"INGRESS"}`, "network_forensics_query", `{"sinceMs":1,"untilMs":3600001,"direction":"INGRESS","limit":50}`,
			`{"count":1,"records":[{"id":99,"capturedAtMs":1,"direction":"INGRESS","packetType":"bukkit.ServerboundKeepAlivePacket","length":0,"playerUuid":"hidden","playerName":"hidden","ip":"hidden","channel":"hidden","payloadBase64":"hidden","sha256":"hidden"}],"hasNextPage":false,"nextCursorCapturedAtMs":null,"nextCursorId":null}`,
			`{"records":[{"capturedAtMs":1,"direction":"INGRESS","packetType":"bukkit.ServerboundKeepAlivePacket","length":0}],"hasNextPage":false}`, false},
	} {
		worker.outputs = []string{diagnosticReply(tt.text)}
		r := diagnosticResult(t, svc, id, tt.category, tt.body, "")
		require.JSONEq(t, tt.want, diagnosticJSON(t, r.Data), tt.name)
		require.Equal(t, tt.truncated, r.Truncated, tt.name)
		require.JSONEq(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, tt.name, tt.args), worker.requests[len(worker.requests)-1])
	}
}

func TestProbeDiagnosticsBoundedSummaries(t *testing.T) {
	svc, id, worker := newDiagnosticsFixture(t)
	raw := []string{
		"[ServerProbe] Enabling ServerProbe v1.0.0 token=hidden", "[Server thread/INFO]: <hidden> Enabling ServerProbe",
		"[Server thread/INFO]: hidden issued server command: /login hidden", "[Server thread/INFO]: hidden joined the game",
		"[ServerProbe] 192.0.2.1", "[ServerProbe] hidden@example.com", `hidden\config.yml`, "[ServerProbe] hidden",
		"[ServerProbe] Enabling ServerProbe v1.0.0\nhidden", strings.Repeat("hidden", 1000),
	}
	lines := make([]map[string]any, 0, len(raw))
	for i, text := range raw {
		lines = append(lines, map[string]any{"lineNumber": i + 1, "text": text})
	}
	worker.outputs = []string{diagnosticReply(diagnosticJSON(t, map[string]any{"lines": lines, "lineNumbersExact": true}))}
	r := diagnosticResult(t, svc, id, "logs", `{"mode":"tail"}`, "")
	require.True(t, r.Truncated)
	page := r.Data.(diagnosticLogPage)
	require.Len(t, page.Lines, len(raw))
	require.True(t, page.LineNumbersExact)
	for i, entry := range page.Lines {
		require.NotNil(t, entry.LineNumber)
		require.EqualValues(t, i+1, *entry.LineNumber)
		require.Nil(t, entry.Offset)
		require.Equal(t, "[REDACTED]", entry.Text)
	}

	stack := []string{"hidden body", "hidden/path", "hidden: ERROR"}
	for range 64 {
		stack = append(stack, "pkg."+strings.Repeat("A", 48)+"."+strings.Repeat("b", 48)+"(hidden:1)")
	}
	threads := make([]map[string]any, 200)
	for i := range threads {
		threads[i] = map[string]any{"id": i + 1, "name": "hidden/secret", "state": "WAITING", "stack": stack}
	}
	worker.outputs = []string{diagnosticReply(diagnosticJSON(t, map[string]any{"threads": threads}))}
	r = diagnosticResult(t, svc, id, "threads", `{"mode":"dump","limit":200}`, "")
	require.True(t, r.Truncated)
	summary := r.Data.(diagnosticThreadPage)
	require.Len(t, summary.Threads, len(threads))
	frame := strings.Repeat("A", 48) + "." + strings.Repeat("b", 48)
	for i, row := range summary.Threads {
		require.EqualValues(t, i+1, row.ID)
		require.Equal(t, fmt.Sprintf("Thread-%d", i+1), row.Name)
		require.Equal(t, "WAITING", row.State)
		require.Equal(t, []string{frame, frame, frame, frame, frame}, row.Stack)
	}
	worker.outputs = []string{diagnosticReply(diagnosticJSON(t, map[string]any{"threads": threads[:51]}))}
	r = diagnosticResult(t, svc, id, "threads", `{"mode":"dump"}`, "")
	require.True(t, r.Truncated)
	require.Len(t, r.Data.(diagnosticThreadPage).Threads, 50)
}

func TestProbeDiagnosticsEvidencePagination(t *testing.T) {
	svc, id, worker := newDiagnosticsFixture(t)
	row := `{"capturedAtMs":100,"direction":"EGRESS","packetType":"CustomPayload","length":42}`
	worker.outputs = []string{
		diagnosticReply(`{"records":[` + strings.Repeat(row+",", 99) + row + `],"hasNextPage":true,"nextCursorCapturedAtMs":100,"nextCursorId":8}`),
		diagnosticReply(`{"records":[` + row + `],"hasNextPage":true,"nextCursorCapturedAtMs":100,"nextCursorId":7}`),
	}
	r := diagnosticResult(t, svc, id, "evidence", `{"sinceMs":1,"untilMs":100,"limit":101}`, "")
	require.True(t, r.Truncated)
	records := r.Data.(diagnosticEvidencePage).Records
	require.Len(t, records, 101)
	for _, record := range records {
		require.Equal(t, "CustomPayload", record.PacketType)
	}
	require.Len(t, worker.requests, 2)
	require.Equal(t, worker.deadlines[0], worker.deadlines[1])
	for i, args := range []string{`{"sinceMs":1,"untilMs":100,"limit":100}`, `{"sinceMs":1,"untilMs":100,"limit":1,"cursorCapturedAtMs":100,"cursorId":8}`} {
		require.JSONEq(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"network_forensics_query","arguments":`+args+`}}`, worker.requests[i])
	}
	for _, tt := range []struct{ status, reason string }{
		{`{"available":true}`, ""}, {`{"available":false,"unavailableReason":"hidden"}`, "UNAVAILABLE"}, {`{}`, "UPSTREAM_ERROR"},
	} {
		worker.outputs = []string{diagnosticReply(`{"records":[],"hasNextPage":false}`), diagnosticReply(tt.status)}
		r = diagnosticResult(t, svc, id, "evidence", `{"sinceMs":1,"untilMs":100}`, tt.reason)
		require.JSONEq(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"network_forensics_status","arguments":{}}}`, worker.requests[len(worker.requests)-1])
		if r.Available {
			require.JSONEq(t, `{"records":[],"hasNextPage":false}`, diagnosticJSON(t, r.Data))
		}
	}
}

func TestProbeDiagnosticsEmptySecondEvidencePage(t *testing.T) {
	svc, id, worker := newDiagnosticsFixture(t)
	row := `{"capturedAtMs":100,"direction":"EGRESS","packetType":"CustomPayload","length":42}`
	first := diagnosticReply(`{"records":[` + strings.Repeat(row+",", 99) + row + `],"hasNextPage":true,"nextCursorCapturedAtMs":100,"nextCursorId":8}`)
	for _, tt := range []struct{ state, reason string }{
		{`{"available":true}`, ""}, {`{"available":false}`, "UNAVAILABLE"}, {`{}`, "UPSTREAM_ERROR"},
	} {
		worker.outputs = []string{first, diagnosticReply(`{"records":[],"hasNextPage":false}`), diagnosticReply(tt.state)}
		start := len(worker.requests)
		r := diagnosticResult(t, svc, id, "evidence", `{"sinceMs":1,"untilMs":100,"limit":200}`, tt.reason)
		require.Len(t, worker.requests[start:], 3)
		require.JSONEq(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"network_forensics_status","arguments":{}}}`, worker.requests[start+2])
		require.Equal(t, worker.deadlines[start], worker.deadlines[start+2])
		if r.Available {
			page := r.Data.(diagnosticEvidencePage)
			require.Len(t, page.Records, 100)
			require.False(t, page.HasNextPage)
		}
	}
}

func TestProbeDiagnosticsNodeLookupFailure(t *testing.T) {
	svc, id, worker := newDiagnosticsFixture(t)

	// 节点查询本身故障时，诊断不能误报为节点当前断线。
	fault := errors.New("模拟节点读取故障")
	callbackName := "diagnostics:node_failure"
	require.NoError(t, svc.db.Callback().Query().Before("gorm:query").Register(callbackName, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*model.Node); ok {
			_ = tx.AddError(fault)
		}
	}))
	defer func() { _ = svc.db.Callback().Query().Remove(callbackName) }()
	_, err := svc.ProbeDiagnostics(context.Background(), id, "catalog", nil)
	require.ErrorIs(t, err, fault)
	require.Empty(t, worker.requests)

	// 去掉故障钩子后，普通业务调用仍保留节点记录缺失时的软降级口径。
	require.NoError(t, svc.db.Callback().Query().Remove(callbackName))
	require.NoError(t, svc.db.Model(&model.Instance{}).Where("id = ?", id).Update("node_id", 999).Error)
	ordinary, err := svc.Dispatch(id, "serverops", "status", "")
	require.NoError(t, err)
	require.False(t, ordinary.Available)
	require.Equal(t, "节点不存在", ordinary.Error)
	require.Empty(t, worker.requests)
}

func TestProbeDiagnosticsInvalidReceipts(t *testing.T) {
	svc, id, worker := newDiagnosticsFixture(t)
	for _, tt := range []struct{ category, body, output, reason string }{
		{"catalog", ``, `{}`, "UPSTREAM_ERROR"},
		{"catalog", ``, `{"jsonrpc":"2.0","id":1,"result":{}}`, "UPSTREAM_ERROR"},
		{"catalog", ``, `{"jsonrpc":"2.0","id":1,"result":{"isError":true,"tools":[]}}`, "UPSTREAM_ERROR"},
		{"catalog", ``, `{"jsonrpc":"2.0","id":1,"result":{"tools":[{}]}}`, "UPSTREAM_ERROR"},
		{"catalog", ``, `{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"hidden"}}`, "UNSUPPORTED_TOOL"},
		{"threads", `{"mode":"top"}`, `{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"未找到 MCP 工具：thread_top"}}`, "UNSUPPORTED_TOOL"},
		{"threads", `{"mode":"top"}`, `{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"hidden"}}`, "UPSTREAM_ERROR"},
		{"threads", `{"mode":"top"}`, `{"jsonrpc":"2.0","id":1,"result":{"content":[],"isError":true}}`, "UPSTREAM_ERROR"},
		{"threads", `{"mode":"top"}`, `{"jsonrpc":"2.0","id":3,"result":{"content":[{"type":"text","text":"{}"}]}}`, "UPSTREAM_ERROR"},
		{"threads", `{"mode":"top"}`, diagnosticReply(`{"available":false,"reason":"hidden"}`), "UNAVAILABLE"},
		{"threads", `{"mode":"top"}`, diagnosticReply(`{"threads":null}`), "UPSTREAM_ERROR"},
		{"threads", `{"mode":"dump"}`, diagnosticReply(`{"threads":[{"id":1,"name":"Server thread","state":"hidden"}]}`), "UPSTREAM_ERROR"},
		{"player", `{"name":"test"}`, diagnosticReply(`{"name":"hidden"}`), "UPSTREAM_ERROR"},
		{"player", `{"name":"test"}`, diagnosticReply(`{"available":false,"reason":"hidden"}`), "UNAVAILABLE"},
		{"logs", `{"mode":"tail"}`, diagnosticReply(`{"available":false,"reason":"hidden"}`), "UNAVAILABLE"},
		{"logs", `{"mode":"search","query":"test"}`, diagnosticReply(`{"hits":[],"nextOffset":-1}`), "UPSTREAM_ERROR"},
		{"logs", `{"mode":"tail"}`, diagnosticReply(`{"lines":[{}]}`), "UPSTREAM_ERROR"},
		{"logs", `{"mode":"tail"}`, diagnosticReply(`{"lines":[{"lineNumber":1,"text":null}]}`), "UPSTREAM_ERROR"},
		{"logs", `{"mode":"search","query":"x"}`, diagnosticReply(`{"hits":[{"offset":1}],"nextOffset":2}`), "UPSTREAM_ERROR"},
		{"evidence", `{"sinceMs":1,"untilMs":2}`, diagnosticReply(`{"records":[{"capturedAtMs":2,"direction":"EGRESS","length":null,"packetType":"CustomPayload"}],"hasNextPage":false}`), "UPSTREAM_ERROR"},
		{"logs", `{"mode":"tail"}`, diagnosticReply(`hidden`), "UPSTREAM_ERROR"},
		{"evidence", `{"sinceMs":1,"untilMs":2}`, diagnosticReply(`{"records":[{"capturedAtMs":3,"direction":"EGRESS","length":1,"packetType":"hidden"}],"hasNextPage":false}`), "UPSTREAM_ERROR"},
		{"evidence", `{"sinceMs":1,"untilMs":2,"direction":"INGRESS"}`, diagnosticReply(`{"records":[{"capturedAtMs":1,"direction":"EGRESS","length":1,"packetType":"hidden"}],"hasNextPage":false}`), "UPSTREAM_ERROR"},
	} {
		worker.outputs = []string{tt.output}
		diagnosticResult(t, svc, id, tt.category, tt.body, tt.reason)
	}
}

func TestProbeDiagnosticsDegradedTransport(t *testing.T) {
	svc, id, worker := newDiagnosticsFixture(t)
	_, err := svc.ProbeDiagnostics(context.Background(), id+1, "catalog", nil)
	require.ErrorIs(t, err, ErrInstanceNotFound)
	for _, tt := range []struct {
		message string
		err     error
		reason  string
	}{
		{"探针未连接", nil, "PROBE_DISCONNECTED"}, {"本节点未启用插件桥", nil, "PROBE_DISCONNECTED"},
		{"探针指令执行超时", nil, "TIMEOUT"}, {"hidden", nil, "UPSTREAM_ERROR"},
		{"未知治理动作:mcp", nil, "UNSUPPORTED_TOOL"}, {"本平台未实现治理执行", nil, "UNSUPPORTED_TOOL"},
		{"", errors.New("hidden"), "UPSTREAM_ERROR"}, {"", status.Error(codes.DeadlineExceeded, "hidden"), "TIMEOUT"},
	} {
		worker.reply = func(context.Context) (*workerpb.SendPluginCommandResponse, error) {
			return &workerpb.SendPluginCommandResponse{Error: tt.message, Outcome: "transport"}, tt.err
		}
		diagnosticResult(t, svc, id, "catalog", "", tt.reason)
	}
	svc.pool = cpgrpc.NewClientPool()
	diagnosticResult(t, svc, id, "catalog", "", "PROBE_DISCONNECTED")
	require.NoError(t, svc.db.Model(&model.Instance{}).Where("id = ?", id).Update("probe_port", 0).Error)
	diagnosticResult(t, svc, id, "catalog", "", "PROBE_NOT_DEPLOYED")
	require.NoError(t, svc.db.Model(&model.Instance{}).Where("id = ?", id).Update("status", model.InstanceStatusStopped).Error)
	diagnosticResult(t, svc, id, "catalog", "", "INSTANCE_STOPPED")
}

func TestProbeDiagnosticsContext(t *testing.T) {
	svc, id, worker := newDiagnosticsFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	worker.reply = func(inner context.Context) (*workerpb.SendPluginCommandResponse, error) {
		cancel()
		require.ErrorIs(t, inner.Err(), context.Canceled)
		return nil, inner.Err()
	}
	for range 2 {
		r, err := svc.ProbeDiagnostics(ctx, id, "catalog", nil)
		require.NoError(t, err)
		require.Equal(t, "TIMEOUT", r.ReasonCode)
		require.Nil(t, r.Data)
	}
	require.Len(t, worker.requests, 1)
}
