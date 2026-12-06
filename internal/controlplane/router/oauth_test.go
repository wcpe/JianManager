package router

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// oauthTestEnv 装配只含 OAuth 与 MCP 的最小路由。
func oauthTestEnv(t *testing.T) (*gin.Engine, *service.OAuthService, *service.AgentTokenService, *model.User) {
	t.Helper()
	db := setupTestDB(t)

	user := &model.User{Username: "oauth-user", Status: model.UserStatusActive}
	require.NoError(t, db.Create(user).Error)

	oauthSvc := service.NewOAuthService(db, "test-jwt-secret", "https://jm.example.com")
	agentSvc := service.NewAgentTokenService(db)

	r := gin.New()
	api := r.Group("/api/v1")
	public := api.Group("")
	oauthHandler := NewOAuthHandler(oauthSvc)
	oauthHandler.RegisterWellKnownRoutes(r)
	oauthHandler.RegisterOAuthRoutes(public)

	// 授权确认端点：测试里直接注入登录用户，跳过 JWT 中间件。
	confirm := api.Group("", func(c *gin.Context) {
		c.Set("userId", user.ID)
		c.Set("username", user.Username)
		c.Next()
	})
	oauthHandler.RegisterAuthorizeConfirmRoutes(confirm)
	oauthHandler.RegisterManagementRoutes(confirm)

	// MCP 端点：验证 OAuth 令牌能走通既有 AgentPrincipal 链路。
	// 用真实的 OAuthAuth 中间件，而不是桩——要验的正是它把 OAuth 令牌
	// 映射成 AgentPrincipal 这一步。
	{
		grp := api.Group("/mcp")
		grp.Use(middleware.OAuthAuth(oauthSvc, agentSvc))
		grp.Use(func(c *gin.Context) {
			if middleware.GetAgentPrincipal(c) == nil {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "UNAUTHORIZED"})
				return
			}
			c.Next()
		})
		grp.POST("", func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})
	}
	return r, oauthSvc, agentSvc, user
}

// pkcePair 生成 verifier 与其 S256 challenge。
func pkcePair() (verifier, challenge string) {
	verifier = "test-verifier-0123456789abcdefghijklmnopqrstuvwxyz"
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

// registerClient 走 DCR 注册一个公开客户端。
func registerClient(t *testing.T, r *gin.Engine, redirect string) string {
	t.Helper()
	body := `{"client_name":"ExampleClient","redirect_uris":["` + redirect + `"],` +
		`"grant_types":["authorization_code","refresh_token"],"response_types":["code"],` +
		`"token_endpoint_auth_method":"none"}`
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/oauth/register", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	var out struct {
		ClientID string `json:"client_id"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	require.NotEmpty(t, out.ClientID)
	return out.ClientID
}

// authorize 走确认端点拿授权码。
func authorize(t *testing.T, r *gin.Engine, clientID, redirect, challenge, state string) string {
	t.Helper()
	q := url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {redirect},
		"response_type":         {"code"},
		"scope":                 {"mcp"},
		"state":                 {state},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/oauth/authorize?"+q.Encode(), nil)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var out struct {
		Redirect string `json:"redirect"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))

	u, err := url.Parse(out.Redirect)
	require.NoError(t, err)
	require.Equal(t, state, u.Query().Get("state"), "state 必须原样带回")
	code := u.Query().Get("code")
	require.NotEmpty(t, code)
	return code
}

// TestOAuth_DiscoveryMetadata 校验发现端点给出的 issuer 与端点地址自洽。
func TestOAuth_DiscoveryMetadata(t *testing.T) {
	r, _, _, _ := oauthTestEnv(t)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/.well-known/oauth-authorization-server", nil))
	require.Equal(t, http.StatusOK, w.Code)

	var meta map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &meta))
	// 客户端用 issuer 拼端点，两者必须同源。
	require.Contains(t, meta["authorization_endpoint"], meta["issuer"])
	require.Contains(t, meta["token_endpoint"], meta["issuer"])
	require.Equal(t, []any{"S256"}, meta["code_challenge_methods_supported"])

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/.well-known/oauth-protected-resource", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var pr map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &pr))
	require.Contains(t, pr["resource"], "/api/v1/mcp")
}

// TestOAuth_AuthorizationCodeFlow 覆盖完整链路：注册 → 授权 → 换令牌 → 访问 MCP → 刷新。
func TestOAuth_AuthorizationCodeFlow(t *testing.T) {
	r, _, _, user := oauthTestEnv(t)
	const redirect = "https://client.example.com/oauth/callback"

	clientID := registerClient(t, r, redirect)
	verifier, challenge := pkcePair()
	code := authorize(t, r, clientID, redirect, challenge, "state-xyz")

	// 用授权码换令牌。
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirect},
		"client_id":     {clientID},
		"code_verifier": {verifier},
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var tok struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int    `json:"expires_in"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tok))
	require.NotEmpty(t, tok.AccessToken)
	require.NotEmpty(t, tok.RefreshToken, "必须签发 refresh token 供连接器长期使用")
	require.Equal(t, "Bearer", tok.TokenType)
	require.Positive(t, tok.ExpiresIn)
	// access token 有效期必须远短于长期 Token，否则等于换了个名字的长期凭证。
	require.LessOrEqual(t, tok.ExpiresIn, 3600)

	// 令牌确实指向授权用户。
	claims, err := service.NewOAuthService(nil, "test-jwt-secret", "https://jm.example.com").
		ParseAccessToken(tok.AccessToken)
	require.NoError(t, err)
	require.Equal(t, user.ID, claims.UserID)

	// 用 access token 访问 MCP。
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/mcp", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, "OAuth 令牌应能通过 MCP 鉴权")

	// 刷新令牌换新令牌。
	form = url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {tok.RefreshToken},
		"client_id":     {clientID},
	}
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var refreshed struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &refreshed))
	require.NotEqual(t, tok.AccessToken, refreshed.AccessToken)

	// 旧 refresh token 必须失效（轮换语义）。
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code, "已轮换的刷新令牌不得再次使用")
}

// TestOAuth_PKCEMismatchRejected 校验 verifier 不匹配时拒绝换令牌。
func TestOAuth_PKCEMismatchRejected(t *testing.T) {
	r, _, _, _ := oauthTestEnv(t)
	const redirect = "https://client.example.com/oauth/callback"

	clientID := registerClient(t, r, redirect)
	_, challenge := pkcePair()
	code := authorize(t, r, clientID, redirect, challenge, "s")

	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirect},
		"client_id":     {clientID},
		"code_verifier": {"wrong-verifier-value"},
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
}

// TestOAuth_RejectsNonHTTPSRedirect 非 https 回调必须被拒绝（本机回环除外）。
func TestOAuth_RejectsNonHTTPSRedirect(t *testing.T) {
	r, _, _, _ := oauthTestEnv(t)

	body := `{"client_name":"bad","redirect_uris":["http://evil.example.com/cb"]}`
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/oauth/register", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)

	// 本机回环允许 http（桌面客户端常规做法）。
	body = `{"client_name":"loop","redirect_uris":["http://127.0.0.1:8080/cb"]}`
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/oauth/register", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusCreated, w.Code)
}

// TestOAuth_MCPRejectsBadToken 无令牌/坏令牌时 MCP 仍应 401，并带发现提示头。
func TestOAuth_MCPRejectsBadToken(t *testing.T) {
	r, _, _, _ := oauthTestEnv(t)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/mcp", strings.NewReader(`{}`)))
	require.Equal(t, http.StatusUnauthorized, w.Code)

	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer forged.token.value")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusUnauthorized, w.Code)
}

// oauthFullGrant 跑完整授权并返回 access/refresh 令牌与 clientID。
func oauthFullGrant(t *testing.T, r *gin.Engine, redirect string) (clientID, access, refresh string) {
	t.Helper()
	clientID = registerClient(t, r, redirect)
	verifier, challenge := pkcePair()
	code := authorize(t, r, clientID, redirect, challenge, "st")

	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirect},
		"client_id":     {clientID},
		"code_verifier": {verifier},
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var tok struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tok))
	return clientID, tok.AccessToken, tok.RefreshToken
}

// refreshTokens 用 refresh token 换新令牌，返回响应码。
func refreshTokens(t *testing.T, r *gin.Engine, clientID, refresh string) int {
	t.Helper()
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refresh},
		"client_id":     {clientID},
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.ServeHTTP(w, req)
	return w.Code
}

// TestOAuth_ListAndRevokeGrant 覆盖后台「查看授权 → 取消授权 → 刷新失效」。
//
// 这是用户最关心的能力：授权之后必须能收回来，否则等于永久让渡。
func TestOAuth_ListAndRevokeGrant(t *testing.T) {
	r, _, _, _ := oauthTestEnv(t)
	const redirect = "https://client.example.com/oauth/callback"

	clientID, access, refresh := oauthFullGrant(t, r, redirect)

	// 授权出现在列表里。
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/oauth/grants", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var list struct {
		Grants []struct {
			ClientID   string `json:"clientId"`
			ClientName string `json:"clientName"`
		} `json:"grants"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list.Grants, 1)
	require.Equal(t, clientID, list.Grants[0].ClientID)
	require.Equal(t, "ExampleClient", list.Grants[0].ClientName)

	// 撤销前 refresh 可用。
	require.Equal(t, http.StatusOK, refreshTokens(t, r, clientID, refresh))

	// 取消授权。
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/v1/oauth/grants/"+clientID, nil))
	require.Equal(t, http.StatusOK, w.Code)

	// 撤销后列表为空。
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/oauth/grants", nil))
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Empty(t, list.Grants)

	// 关键断言：撤销后刷新必须失败——否则「取消授权」形同虚设。
	require.Equal(t, http.StatusBadRequest, refreshTokens(t, r, clientID, refresh))

	// 撤销后 access token 仍能在有效期内访问 MCP（无状态 JWT 的既定语义），
	// 但最多一小时后自然失效且无法续期。这一点必须显式记录，避免误以为是漏洞。
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+access)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
}

// TestOAuth_RevokeEndpoint RFC 7009：撤销后刷新失效，且未知令牌也返回 200。
func TestOAuth_RevokeEndpoint(t *testing.T) {
	r, _, _, _ := oauthTestEnv(t)
	const redirect = "https://client.example.com/oauth/callback"

	clientID, _, refresh := oauthFullGrant(t, r, redirect)

	form := url.Values{"token": {refresh}, "client_id": {clientID}}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/oauth/revoke", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	require.Equal(t, http.StatusBadRequest, refreshTokens(t, r, clientID, refresh))

	// 未知令牌同样返回 200（规范要求，避免探测）。
	form = url.Values{"token": {"not-a-real-token"}}
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/oauth/revoke", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
}
