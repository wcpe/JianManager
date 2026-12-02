package router

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// TestBusinessDispatch_Write_OutOfScope 不向范围外成员暴露实例，也不记录写动作。
func TestBusinessDispatch_Write_OutOfScope(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	admin := getAdminToken(t, r)
	node := createTestNode(t, db)
	g := createGroupViaAPI(t, r, admin, "g1")
	instID := createInstanceViaAPI(t, r, admin, node.ID, g)

	// 未加入目标组的成员只能得到与不存在目标相同的响应。
	member := getMemberToken(t, r, "nogroup", "password123")

	body := map[string]any{"domain": "serverops", "action": "config.set", "payload": `{}`, "write": true, "operationId": "op-forbidden"}
	w := makeRequest(r, "POST", "/api/v1/instances/"+itoa(instID)+"/business", body, member)
	require.Equal(t, http.StatusNotFound, w.Code, "范围外实例不应暴露存在性")

	// 未记 business.write 审计（被权限拦在下发前）。
	assert.Equal(t, int64(0), countAudit(t, db, "business.write"))
}

// TestBusinessDispatch_Write_AdminDegradeAndAudit 平台管理员写动作：节点未连降级（200+available=false）+ 记 business.write 审计。
func TestBusinessDispatch_Write_AdminDegradeAndAudit(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	admin := getAdminToken(t, r)
	node := createTestNode(t, db) // 仅入库，无 gRPC 连接 → 下发降级
	g := createGroupViaAPI(t, r, admin, "g1")
	instID := createInstanceViaAPI(t, r, admin, node.ID, g)
	// 模拟实例已运行、但测试 Worker 未连接，验证确切的通道降级路径。
	require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", instID).Update("status", model.InstanceStatusRunning).Error)

	body := map[string]any{
		"domain": "serverops", "action": "config.set",
		"payload":     `{"key":"motd","value":"fixture"}`,
		"write":       true,
		"operationId": "12345678-e777-4c55-8f43-1234567890ab",
		"reason":      "本地审计夹具",
	}
	w := makeRequest(r, "POST", "/api/v1/instances/"+itoa(instID)+"/business", body, admin)
	require.Equalf(t, http.StatusOK, w.Code, "写动作应 200 降级而非 5xx: %s", w.Body.String())
	res := parseJSON(t, w)
	assert.Equal(t, false, res["available"], "节点未连接应降级 available=false")
	assert.NotEmpty(t, res["error"])

	// 记一条业务写审计，保留动作和操作号，不记录原因或正文原文。
	var logs []model.AuditLog
	require.NoError(t, db.Where("action = ?", "business.write").Find(&logs).Error)
	require.Len(t, logs, 1, "写动作应恰好记一条 business.write 审计")
	assert.Equal(t, "instance", logs[0].TargetType)
	assert.Equal(t, itoa(instID), logs[0].TargetID)
	var detail map[string]any
	require.NoError(t, json.Unmarshal([]byte(logs[0].Detail), &detail))
	assert.Equal(t, "serverops", detail["domain"])
	assert.Equal(t, "config.set", detail["action"])
	assert.Equal(t, "12345678-e777-4c55-8f43-1234567890ab", detail["operationId"])
	assert.NotContains(t, detail, "reason")
}

// TestBusinessDispatch_Read_NoBusinessWriteAudit 读动作（write=false）走 instance:operate，不记 business.write 审计。
func TestBusinessDispatch_Read_NoBusinessWriteAudit(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	admin := getAdminToken(t, r)
	node := createTestNode(t, db)
	g := createGroupViaAPI(t, r, admin, "g1")
	instID := createInstanceViaAPI(t, r, admin, node.ID, g)

	body := map[string]any{"domain": "serverops", "action": "status", "payload": `{}`}
	w := makeRequest(r, "POST", "/api/v1/instances/"+itoa(instID)+"/business", body, admin)
	require.Equalf(t, http.StatusOK, w.Code, "读动作应 200 降级: %s", w.Body.String())
	res := parseJSON(t, w)
	assert.Equal(t, false, res["available"], "节点未连接降级")

	assert.Equal(t, int64(0), countAudit(t, db, "business.write"), "读动作不应记 business.write")
}

// countAudit 统计指定 action 的审计条数。
func countAudit(t *testing.T, db *gorm.DB, action string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.Model(&model.AuditLog{}).Where("action = ?", action).Count(&n).Error)
	return n
}
