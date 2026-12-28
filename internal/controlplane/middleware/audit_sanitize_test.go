package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/testutil/auditcheck"
)

// TestAuditMiddleware_PasswordNotRecordedInDetail 复现审计 detail 泄漏凭据的缺陷：
// PUT /users/:id 重置密码经审计中间件记为 user.update，原始请求体含明文新密码，
// 若不脱敏则明文落 audit_logs、审计页可见且随导出外带。
// detail 须掩蔽凭据字段，但保留非敏感字段供运维定位。
func TestAuditMiddleware_PasswordNotRecordedInDetail(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var gotAction, gotDetail string
	r := gin.New()
	r.Use(Audit(AuditConfig{
		RecordFunc: func(_ uint, action, _, _, detail, _ string, _ bool, _ string) {
			gotAction, gotDetail = action, detail
		},
	}))
	r.PUT("/api/v1/users/:id", func(c *gin.Context) { c.Status(http.StatusOK) })

	const plaintext = "S3cret-NewPass!"
	body := `{"role":"admin","password":"` + plaintext + `"}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/users/5", strings.NewReader(body))
	r.ServeHTTP(httptest.NewRecorder(), req)

	if gotAction != "user.update" {
		t.Fatalf("action = %q, want user.update", gotAction)
	}
	detail := auditcheck.Detail(t, gotDetail, "role", "password")
	require.Equal(t, "admin", detail["role"])
	require.Equal(t, "***", detail["password"])
}

// TestSanitizeAuditDetail 覆盖凭据字段掩蔽规则：大小写/命名变体、嵌套对象、数组元素，
// 以及非 JSON 请求体按原样记录（保持现状，不因脱敏失败丢审计）。
func TestSanitizeAuditDetail(t *testing.T) {
	tests := []struct{ name, body, want string }{
		{"顶层口令", `{"password":"example","role":"member"}`, `{"password":"***","role":"member"}`},
		{"命名变体", `{"newPassword":"example","refreshToken":"fixture","apiSecret":"demo","note":"keep"}`, `{"newPassword":"***","refreshToken":"***","apiSecret":"***","note":"keep"}`},
		{"大小写", `{"Password":"sample"}`, `{"Password":"***"}`},
		{"嵌套对象与数组", `{"smtp":{"password":"sample"},"items":[{"token":"fixture","id":9}]}`, `{"smtp":{"password":"***"},"items":[{"token":"***","id":9}]}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.JSONEq(t, tt.want, sanitizeAuditDetail([]byte(tt.body)))
		})
	}
	t.Run("非 JSON 原样保留", func(t *testing.T) {
		const raw = "not-json password=raw-8"
		require.Equal(t, raw, sanitizeAuditDetail([]byte(raw)))
	})
}

func TestDetermineManagedProcessAuditAction(t *testing.T) {
	path := "/api/v1/instances/:id/processes/:pid/actions"

	if got := determineActionWithBody(http.MethodPost, path, []byte(`{"action":"kill_tree","confirm":true}`)); got != "process.kill_tree" {
		t.Fatalf("kill_tree action = %q, want process.kill_tree", got)
	}
	if got := determineActionWithBody(http.MethodPost, path, []byte(`{"action":"terminate","confirm":true}`)); got != "process.terminate" {
		t.Fatalf("terminate action = %q, want process.terminate", got)
	}
}
