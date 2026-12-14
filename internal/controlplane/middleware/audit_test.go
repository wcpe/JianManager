package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestDetermineAction_PluginBatchDeploy(t *testing.T) {
	if got := determineAction("POST", "/api/v1/plugins/batch-deploy"); got != "plugin.batchDeploy" {
		t.Fatalf("action = %q", got)
	}
}

func TestDetermineAction_InstanceBatch(t *testing.T) {
	if got := determineAction("POST", "/api/v1/instances/batch"); got != "instance.batch" {
		t.Fatalf("action = %q", got)
	}
}

// TestAudit_SkipsArtifactCatalog 制品目录登记路径必须跳过中间件兜底审计：
// handler 以固定字段精确记录（含版本 ID 与登记结果），中间件再记一条只会是
// 无业务维度的重复行。此处从中间件行为直接钉死豁免存在——即使将来有人给
// determineAction 补上 artifact-catalog 的匹配，本用例会失败而不是静默双写。
func TestAudit_SkipsArtifactCatalog(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1")
	var records int
	api.Use(Audit(AuditConfig{
		RecordFunc: func(userID uint, action, targetType, targetID, detail, ip string, success bool, errMsg string) {
			records++
		},
	}))
	api.POST("/artifact-catalog", func(c *gin.Context) { c.Status(http.StatusCreated) })
	api.POST("/artifact-catalog/assets/1/extra", func(c *gin.Context) { c.Status(http.StatusOK) })

	for _, path := range []string{"/api/v1/artifact-catalog", "/api/v1/artifact-catalog/assets/1/extra"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"assetId":1}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(httptest.NewRecorder(), req)
	}
	if records != 0 {
		t.Fatalf("artifact-catalog 路径必须豁免中间件审计，实际记录 %d 条", records)
	}
}
