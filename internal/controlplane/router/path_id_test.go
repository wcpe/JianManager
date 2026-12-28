package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// 主键按正数处理；禁止将 0 交给业务层作为缺省值或查无数据。
func TestPathIDContract(t *testing.T) {
	for _, parser := range []struct {
		name, code string
		parse      func(*gin.Context, string) (uint, error)
	}{
		{"id", "INVALID_REQUEST", func(c *gin.Context, _ string) (uint, error) { return parseID(c) }},
		{"sid", "INVALID_REQUEST", parseIDParam},
		{"jid", "INVALID_ID", parseUintParam},
	} {
		t.Run(parser.name, func(t *testing.T) {
			for _, raw := range []string{"", "0", "00", "-1", "not-id", "18446744073709551616", "1", "42", strconv.FormatUint(uint64(^uint(0)), 10)} {
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Params = gin.Params{{Key: parser.name, Value: raw}}
				id, err := parser.parse(c, parser.name)
				switch raw {
				case "", "0", "00", "-1", "not-id", "18446744073709551616":
					require.Error(t, err, raw)
					require.Zero(t, id)
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Equal(t, parser.code, parseJSON(t, w)["error"])
				default:
					require.NoError(t, err)
					require.Equal(t, raw, strconv.FormatUint(uint64(id), 10))
					require.False(t, c.Writer.Written())
				}
			}
		})
	}
}

func TestZeroIDRouteContract(t *testing.T) {
	r := setupTestRouter(setupTestDB(t))
	token := getAdminToken(t, r)
	for _, path := range []string{
		"/api/v1/groups/0", "/api/v1/instances/0", "/api/v1/nodes/0",
		"/api/v1/bots/stress-sessions/0", "/api/v1/assets/0",
	} {
		t.Run(path, func(t *testing.T) {
			w := makeRequest(r, http.MethodGet, path, nil, token)
			require.Equal(t, http.StatusBadRequest, w.Code)
		})
	}
}

// 路径参数解析器已经写入错误。处理器再次写入会拼出两个 JSON 对象，
// 客户端即使正确收到 400 也无法解码。
func TestRBACInvalidPathIDReturnsSingleJSON(t *testing.T) {
	r := setupTestRouter(setupTestDB(t))
	token := getAdminToken(t, r)
	for _, tc := range []struct{ method, resource string }{
		{http.MethodGet, "roles/invalid"},
		{http.MethodPatch, "roles/invalid"},
		{http.MethodDelete, "roles/invalid"},
		{http.MethodPut, "roles/0/permissions"},
		{http.MethodGet, "users/0/permissions"},
		{http.MethodPut, "users/0/role"},
		{http.MethodPut, "users/0/overrides"},
	} {
		t.Run(tc.method+"_"+tc.resource, func(t *testing.T) {
			path := "/api/v1/rbac/" + tc.resource
			w := makeRequest(r, tc.method, path, nil, token)
			require.Equal(t, http.StatusBadRequest, w.Code)
			var body struct{ Error string }
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			require.Equal(t, "INVALID_ID", body.Error)
		})
	}
}

func TestInstanceQueryRejectsInvalidResourceFilters(t *testing.T) {
	r := setupTestRouter(setupTestDB(t))
	token := getAdminToken(t, r)
	for _, path := range []string{"/api/v1/instances", "/api/v1/instances/search", "/api/v1/instances/aggregate"} {
		for _, key := range []string{"nodeId", "networkId", "groupId"} {
			for _, value := range []string{"", "abc", "-1", "0", "18446744073709551616"} {
				url := path + "?" + key + "=" + value
				w := makeRequest(r, http.MethodGet, url, nil, token)
				require.Equal(t, http.StatusBadRequest, w.Code, url)
				var response struct{ Error string }
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
				require.Equal(t, "INVALID_REQUEST", response.Error)
			}
		}
	}
}

func TestInstanceFilterKeepsEachIDAndHonorsGroupScope(t *testing.T) {
	for _, admin := range []bool{false, true} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/instances?nodeId=12&networkId=34&groupId=56", nil)
		p, ok := parseInstanceSearchParams(c, admin)
		require.True(t, ok)
		require.Equal(t, uint(12), *p.NodeID)
		require.Equal(t, uint(34), *p.NetworkID)
		if admin {
			require.Equal(t, uint(56), *p.GroupID)
		} else {
			require.Nil(t, p.GroupID)
		}
	}
}
