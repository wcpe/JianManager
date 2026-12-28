package logutil

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// 只观察本次请求的响应和独立 LevelVar。全局日志器与控制台保持原状。
func TestLogLevelEndpoint(t *testing.T) {
	const valid = `{"level":"debug"}`
	for _, tc := range []struct {
		name, method, body string
		status             int
		want               slog.Level
		response           string
	}{
		{"读取", http.MethodGet, "", 200, slog.LevelInfo, "info"},
		{"修改", http.MethodPost, valid, 200, slog.LevelDebug, "debug"},
		{"完整一千零二十四字节", http.MethodPost, valid + strings.Repeat(" ", 1024-len(valid)), 200, slog.LevelDebug, "debug"},
		{"空请求", http.MethodPost, "", 400, slog.LevelInfo, ""},
		{"等级类型错误", http.MethodPost, `{"level":7}`, 400, slog.LevelInfo, ""},
		{"别名和空白", http.MethodPost, "{\"level\":\" Warning \"} \n", 200, slog.LevelWarn, "warn"},
		{"不支持的等级", http.MethodPost, "{\"level\":\"verbose\"}", 400, slog.LevelInfo, ""},
		{"缺少等级", http.MethodPost, "{}", 400, slog.LevelInfo, ""},
		{"截断的对象", http.MethodPost, "{\"level\":", 400, slog.LevelInfo, ""},
		{"多个对象", http.MethodPost, "{\"level\":\"debug\"} {\"level\":\"error\"}", 400, slog.LevelInfo, ""},
		{"对象后有非空内容", http.MethodPost, "{\"level\":\"error\"}unexpected", 400, slog.LevelInfo, ""},
		{"超过一千零二十四字节", http.MethodPost, valid + strings.Repeat(" ", 1025-len(valid)), 400, slog.LevelInfo, ""},
		{"不支持的方法", http.MethodPatch, "{}", 405, slog.LevelInfo, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var level slog.LevelVar
			handler := NewLogLevelController(&level).Handler()
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(tc.method, "/debug/log-level", strings.NewReader(tc.body)))
			require.Equal(t, tc.status, rec.Code)
			require.Equal(t, tc.want, level.Level())
			require.Equal(t, "application/json; charset=utf-8", rec.Header().Get("Content-Type"))
			var data struct{ Level, Error string }
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &data))
			require.Equal(t, tc.response, data.Level)
			if tc.status == http.StatusOK {
				require.Empty(t, data.Error)
				read := httptest.NewRecorder()
				handler.ServeHTTP(read, httptest.NewRequest(http.MethodGet, "/debug/log-level", nil))
				require.Equal(t, http.StatusOK, read.Code)
				require.JSONEq(t, rec.Body.String(), read.Body.String())
			} else {
				require.NotEmpty(t, data.Error)
			}
			if tc.status == http.StatusMethodNotAllowed {
				require.Equal(t, "GET, POST", rec.Header().Get("Allow"))
			}
		})
	}
}

func TestLogLevelDisabled(t *testing.T) {
	for _, controller := range []*LogLevelController{nil, NewLogLevelController(nil)} {
		rec := httptest.NewRecorder()
		controller.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/debug/log-level", nil))
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		var body map[string]string
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.NotEmpty(t, body["error"])
	}
}
