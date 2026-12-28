package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/testutil/auditcheck"
)

// TestAudit_RecordsFailureWithError 失败操作也记审计并带响应错误内容。
func TestAudit_RecordsFailureWithError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var gotSuccess bool
	var gotErr string
	r := gin.New()
	r.Use(Audit(AuditConfig{
		RecordFunc: func(_ uint, _, _, _, _, _ string, success bool, errMsg string) {
			gotSuccess, gotErr = success, errMsg
		},
	}))
	r.POST("/api/v1/instances/42/start", func(c *gin.Context) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "MEM_GATE", "message": "节点可用内存不足"})
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/instances/42/start", nil))

	if gotSuccess {
		t.Fatal("4xx 应记 success=false")
	}
	failure := auditcheck.Detail(t, gotErr, "error", "message")
	require.Equal(t, "MEM_GATE", failure["error"])
	require.Equal(t, "节点可用内存不足", failure["message"])
}

// TestAudit_SuccessKeepsTrue 成功操作 success=true、error 为空（兼容旧语义）。
func TestAudit_SuccessKeepsTrue(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var gotSuccess bool
	gotErr := "sentinel"
	r := gin.New()
	r.Use(Audit(AuditConfig{
		RecordFunc: func(_ uint, _, _, _, _, _ string, success bool, errMsg string) {
			gotSuccess, gotErr = success, errMsg
		},
	}))
	r.POST("/api/v1/instances/42/start", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/instances/42/start", nil))
	if !gotSuccess || gotErr != "" {
		t.Fatalf("成功应 success=true 且无错误，实际 %v %q", gotSuccess, gotErr)
	}
}

// TestErrorLog_CapturesRespBody respCaptureWriter 截获响应体且不破坏下游输出。
func TestErrorLog_CapturesRespBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(ErrorLog())
	r.POST("/api/v1/x", func(c *gin.Context) {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "E", "message": "boom"})
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/x", nil))
	require.Equal(t, http.StatusUnprocessableEntity, w.Code)
	body := auditcheck.Detail(t, w.Body.String(), "error", "message")
	require.Equal(t, "E", body["error"])
	require.Equal(t, "boom", body["message"])
}
