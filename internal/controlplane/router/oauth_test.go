package router

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// oauthTestEnv 装配只含 OAuth 与 MCP 的最小路由。
func oauthTestEnv(t *testing.T) (*gin.Engine, *service.OAuthService, *service.AgentTokenService, *model.User) {
	t.Helper()
	db := setupTestDB(t)

	user := &model.User{Username: "oauth-user", Role: model.RolePlatformAdmin, Status: model.UserStatusActive}
	require.NoError(t, db.Create(user).Error)

	oauthSvc := service.NewOAuthService(db, "test-jwt-secret", "https://jm.example.com")
	agentSvc := service.NewAgentTokenService(db)
	authzSvc := service.NewAuthzService(db)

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
		grp.Use(middleware.OAuthAuth(oauthSvc, agentSvc, authzSvc))
		grp.Use(func(c *gin.Context) {
			if middleware.GetAgentPrincipal(c) == nil {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "UNAUTHORIZED"})
				return
			}
			c.Next()
		})
		grp.POST("", func(c *gin.Context) {
			p := middleware.GetAgentPrincipal(c)
			c.JSON(http.StatusOK, gin.H{
				"ok": true, "capabilities": len(p.Capabilities), "capabilityList": p.Capabilities,
				"instances": len(p.ScopedInstanceIDs), "nodes": len(p.ScopedNodeIDs),
			})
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
		"scope":                 {"mcp:write"},
		"state":                 {state},
		"resource":              {"https://jm.example.com/api/v1/mcp"},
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
	require.Equal(t, "https://jm.example.com/api/v1/mcp", pr["resource"])

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/.well-known/oauth-protected-resource/api/v1/mcp/sse", nil))
	require.Equal(t, http.StatusOK, w.Code)
	pr = map[string]any{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &pr))
	require.Equal(t, "https://jm.example.com/api/v1/mcp/sse", pr["resource"], "SSE 发现元数据必须精确声明 SSE 资源地址")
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
	var mcpBody struct {
		Capabilities int `json:"capabilities"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &mcpBody))
	require.Positive(t, mcpBody.Capabilities, "OAuth principal 必须按用户 RBAC 派生能力，不能是空能力身份")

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
	form = url.Values{"token": {"not-a-real-token"}, "client_id": {clientID}}
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/oauth/revoke", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
}

func TestOAuth_RefreshRotationKeepsSessionAndReplayRevokesSuccessor(t *testing.T) {
	db := setupTestDB(t)
	svc := service.NewOAuthService(db, "test-jwt-secret", "https://jm.example.com")
	out, err := svc.IssueTokens(1, "client", service.OAuthDefaultScope, svc.ResourceURI())
	require.NoError(t, err)
	first, err := svc.ParseAccessToken(out.AccessToken)
	require.NoError(t, err)

	rotated, err := svc.RefreshTokens(out.RefreshToken, "client")
	require.NoError(t, err)
	second, err := svc.ParseAccessToken(rotated.AccessToken)
	require.NoError(t, err)
	require.Equal(t, first.SessionID, second.SessionID, "refresh 轮换必须保留授权族标识，SSE 才不会被正常续期踢断")
	require.NotEqual(t, first.SessionID, "", "授权族标识不能为空")

	_, err = svc.RefreshTokens(out.RefreshToken, "client")
	require.Error(t, err, "旧 refresh token 重放必须失败")
	var successor model.OAuthRefreshToken
	require.NoError(t, db.Where("token_hash = ?", sha256Hex(rotated.RefreshToken)).First(&successor).Error)
	require.True(t, successor.Revoked, "重放处置必须把后继令牌落库撤销")
	_, err = svc.RefreshTokens(rotated.RefreshToken, "client")
	require.Error(t, err, "检测到重放后，已换出的后继令牌也必须失效")
}

func TestOAuth_ExpiredRefreshReplayDoesNotRevokeSuccessor(t *testing.T) {
	db := setupTestDB(t)
	svc := service.NewOAuthService(db, "test-jwt-secret", "https://jm.example.com")
	out, err := svc.IssueTokens(1, "client", service.OAuthDefaultScope, svc.ResourceURI())
	require.NoError(t, err)
	rotated, err := svc.RefreshTokens(out.RefreshToken, "client")
	require.NoError(t, err)

	// 旧令牌已经过期后，重放它只能按 invalid_grant 失败；它不再拥有触发
	// 授权族撤销的权力，否则公开客户端旧令牌可破坏仍有效的继任令牌。
	require.NoError(t, db.Model(&model.OAuthRefreshToken{}).
		Where("token_hash = ?", sha256Hex(out.RefreshToken)).
		Update("expires_at", time.Now().Add(-time.Minute)).Error)
	_, err = svc.RefreshTokens(out.RefreshToken, "client")
	require.Error(t, err)
	var successor model.OAuthRefreshToken
	require.NoError(t, db.Where("token_hash = ?", sha256Hex(rotated.RefreshToken)).First(&successor).Error)
	require.False(t, successor.Revoked, "过期旧令牌重放不得撤销仍有效的继任令牌")
}

func TestOAuth_SSEAudienceAndDuplicateScope(t *testing.T) {
	db := setupTestDB(t)
	svc := service.NewOAuthService(db, "test-jwt-secret", "https://jm.example.com")
	require.NoError(t, svc.ValidateResource("https://jm.example.com/api/v1/mcp/sse"))
	out, err := svc.IssueTokens(1, "client", service.OAuthDefaultScope, "https://jm.example.com/api/v1/mcp/sse")
	require.NoError(t, err)
	_, err = svc.ParseAccessToken(out.AccessToken)
	require.NoError(t, err, "SSE 实际端点受众签发的令牌必须可用于 MCP")
	require.Error(t, svc.ValidateScope("mcp:read mcp:read"), "重复 scope 不得签发不可用令牌")
}

func TestOAuth_RevokeRejectsBadClientSecret(t *testing.T) {
	r, _, _, _ := oauthTestEnv(t)
	form := url.Values{"token": {"anything"}, "client_id": {"missing-or-bad"}, "client_secret": {"wrong"}}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/oauth/revoke", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusUnauthorized, w.Code, "客户端认证失败不能伪装成撤销成功")
	require.NotEmpty(t, w.Header().Get("WWW-Authenticate"), "401 invalid_client 必须携带认证质询")
}

func TestOAuth_ConfirmRequiresPKCEAndResource(t *testing.T) {
	r, _, _, _ := oauthTestEnv(t)
	const redirect = "https://client.example.com/oauth/callback"
	clientID := registerClient(t, r, redirect)
	_, challenge := pkcePair()

	base := url.Values{
		"client_id":     {clientID},
		"redirect_uri":  {redirect},
		"response_type": {"code"},
		"scope":         {"mcp:write"},
		"resource":      {"https://jm.example.com/api/v1/mcp"},
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/oauth/authorize?"+base.Encode(), nil)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code, "缺少 PKCE 的确认请求必须失败")

	base.Set("code_challenge", challenge)
	base.Set("code_challenge_method", "S256")
	base.Del("resource")
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/oauth/authorize?"+base.Encode(), nil)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code, "缺少 resource 的确认请求必须失败")

	base.Set("resource", "https://attacker.example.com/api/v1/mcp")
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/oauth/authorize?"+base.Encode(), nil)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code, "外部 resource 必须失败")
}

func TestOAuth_ConfidentialClientStaysConfidential(t *testing.T) {
	db := setupTestDB(t)
	svc := service.NewOAuthService(db, "test-jwt-secret", "https://jm.example.com")
	out, err := svc.RegisterClient(service.OAuthClientRegistration{
		ClientName:              "server-client",
		RedirectURIs:            []string{"https://client.example.com/cb"},
		TokenEndpointAuthMethod: "client_secret_post",
	}, "192.0.2.1")
	require.NoError(t, err)
	require.NotEmpty(t, out.ClientSecret)
	client, err := svc.GetClient(out.ClientID)
	require.NoError(t, err)
	require.False(t, client.Public, "机密客户端不得因布尔零值/default 标签退化成为公开客户端")
}

func TestOAuth_AudienceAndResourceAreValidated(t *testing.T) {
	db := setupTestDB(t)
	svc := service.NewOAuthService(db, "test-jwt-secret", "https://jm.example.com")
	out, err := svc.IssueTokens(1, "client", service.OAuthDefaultScope, "https://attacker.example.com/api/v1/mcp")
	require.NoError(t, err)
	_, err = svc.ParseAccessToken(out.AccessToken)
	require.Error(t, err, "其他受众签发的令牌不得被 MCP 接受")
}

func TestOAuth_RevokeRequiresOwningClient(t *testing.T) {
	r, _, _, _ := oauthTestEnv(t)
	const redirect = "https://client.example.com/oauth/callback"
	owner := registerClient(t, r, redirect)
	other := registerClient(t, r, redirect)
	verifier, challenge := pkcePair()
	code := authorize(t, r, owner, redirect, challenge, "s")
	form := url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirect},
		"client_id": {owner}, "code_verifier": {verifier},
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var tok struct {
		RefreshToken string `json:"refresh_token"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tok))

	revoke := func(clientID, refreshToken string) {
		body := url.Values{"token": {refreshToken}, "client_id": {clientID}}
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/oauth/revoke", strings.NewReader(body.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
	}
	refresh := func(refreshToken string) (int, string) {
		body := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}, "client_id": {owner}}
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/oauth/token", strings.NewReader(body.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			return w.Code, ""
		}
		var out struct {
			RefreshToken string `json:"refresh_token"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		return w.Code, out.RefreshToken
	}

	revoke(other, tok.RefreshToken)
	status, rotated := refresh(tok.RefreshToken)
	require.Equal(t, http.StatusOK, status, "其他客户端不得撤销本客户端令牌")
	require.NotEmpty(t, rotated)

	revoke(owner, rotated)
	status, _ = refresh(rotated)
	require.Equal(t, http.StatusBadRequest, status, "持有令牌所属客户端撤销后必须不能续期")
}

func TestOAuthReadScopeFiltersWriteCapabilities(t *testing.T) {
	r, svc, _, user := oauthTestEnv(t)
	readTokens, err := svc.IssueTokens(user.ID, "client-read", service.OAuthDefaultScope, svc.ResourceURI())
	require.NoError(t, err)
	writeTokens, err := svc.IssueTokens(user.ID, "client-write", service.OAuthWriteScope, svc.ResourceURI())
	require.NoError(t, err)

	call := func(token string) map[string]any {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp", strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+token)
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var out map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		return out
	}
	read := call(readTokens.AccessToken)
	write := call(writeTokens.AccessToken)
	require.Less(t, read["capabilities"].(float64), write["capabilities"].(float64), "默认只读授权不得继承写能力")
	require.NotContains(t, read["capabilityList"], service.AgentCapabilityInstanceLife)
	require.NotContains(t, read["capabilityList"], service.AgentCapabilityInstanceWrite)
	require.Contains(t, read["capabilityList"], service.AgentCapabilityInstanceRead)
	require.Contains(t, write["capabilityList"], service.AgentCapabilityInstanceLife)
}

func TestOAuthRevokeGrantBlocksAuthorizationCodeAndRefreshChain(t *testing.T) {
	r, svc, _, user := oauthTestEnv(t)
	const redirect = "https://client.example.com/oauth/callback"
	clientID := registerClient(t, r, redirect)
	verifier, challenge := pkcePair()
	code := authorize(t, r, clientID, redirect, challenge, "state")

	require.NoError(t, svc.RevokeGrant(user.ID, clientID))
	_, err := svc.ConsumeAuthorizationCode(code, clientID, redirect, verifier)
	require.Error(t, err, "撤销授权后未兑换授权码不得再换令牌")

	tokens, err := svc.IssueTokens(user.ID, clientID, service.OAuthDefaultScope, svc.ResourceURI())
	require.NoError(t, err)
	require.NoError(t, svc.RevokeGrant(user.ID, clientID))
	_, err = svc.RefreshTokens(tokens.RefreshToken, clientID)
	require.ErrorIs(t, err, service.ErrOAuthRefreshRevoked, "撤销授权后刷新链不得继续轮换")
}

func TestOAuthAuthorizeGetRedirectsToInteractiveConfirmPage(t *testing.T) {
	r, _, _, _ := oauthTestEnv(t)
	const redirect = "https://client.example.com/oauth/callback"
	clientID := registerClient(t, r, redirect)
	_, challenge := pkcePair()
	q := url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {redirect},
		"response_type":         {"code"},
		"state":                 {"browser-state"},
		"resource":              {"https://jm.example.com/api/v1/mcp"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/oauth/authorize?"+q.Encode(), nil)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusFound, w.Code, "浏览器授权端点必须进入交互确认页而不是显示 JSON")
	location, err := url.Parse(w.Header().Get("Location"))
	require.NoError(t, err)
	require.Equal(t, "/oauth/authorize", location.Path)
	require.Equal(t, clientID, location.Query().Get("client_id"))
	require.Empty(t, location.Query().Get("client_name"), "客户端展示名不得进入可篡改的页面 query")
	require.Equal(t, challenge, location.Query().Get("code_challenge"))

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/oauth/client-info?client_id="+url.QueryEscape(clientID), nil)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "ExampleClient", "确认页必须能通过 client_id 回查受信任注册名")
}

func TestOAuthAuthorizeGetErrorNavigatesBackToClient(t *testing.T) {
	r, _, _, _ := oauthTestEnv(t)
	const redirect = "https://client.example.com/oauth/callback"
	clientID := registerClient(t, r, redirect)
	q := url.Values{
		"client_id":     {clientID},
		"redirect_uri":  {redirect},
		"response_type": {"token"},
		"state":         {"err-state"},
		"resource":      {"https://jm.example.com/api/v1/mcp"},
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/oauth/authorize?"+q.Encode(), nil)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusFound, w.Code, "回调已验证的授权错误必须导航回客户端")
	location, err := url.Parse(w.Header().Get("Location"))
	require.NoError(t, err)
	require.Equal(t, "unsupported_response_type", location.Query().Get("error"))
	require.Equal(t, "err-state", location.Query().Get("state"))
}

func TestOAuthAuthorizeConfirmDenyReturnsClientCallback(t *testing.T) {
	r, _, _, _ := oauthTestEnv(t)
	const redirect = "https://client.example.com/oauth/callback"
	clientID := registerClient(t, r, redirect)
	_, challenge := pkcePair()
	form := url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {redirect},
		"response_type":         {"code"},
		"state":                 {"deny-state"},
		"resource":              {"https://jm.example.com/api/v1/mcp"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"decision":              {"deny"},
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/oauth/authorize", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var out struct {
		Redirect string `json:"redirect"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	callback, err := url.Parse(out.Redirect)
	require.NoError(t, err)
	require.Equal(t, "access_denied", callback.Query().Get("error"))
	require.Equal(t, "deny-state", callback.Query().Get("state"))
	require.Empty(t, callback.Query().Get("code"), "拒绝授权不得签发授权码")
}

func TestOAuthRevokeGrantUsesAuthorizationFamilyAndAllowsReauthorization(t *testing.T) {
	db := setupTestDB(t)
	svc := service.NewOAuthService(db, "test-jwt-secret", "https://jm.example.com")
	tokens, err := svc.IssueTokens(1, "client", service.OAuthDefaultScope, svc.ResourceURI())
	require.NoError(t, err)
	var stored model.OAuthRefreshToken
	require.NoError(t, db.Where("token_hash = ?", sha256Hex(tokens.RefreshToken)).First(&stored).Error)
	require.NotEmpty(t, stored.SessionID)

	// 模拟竞态后继：撤销扫描之后才落库，因此行本身未被标记 revoked；
	// 授权族闸门仍必须阻止它继续轮换。
	require.NoError(t, svc.RevokeGrant(1, "client"))
	require.NoError(t, db.Model(&model.OAuthRefreshToken{}).Where("id = ?", stored.ID).Update("revoked", false).Error)
	_, err = svc.RefreshTokens(tokens.RefreshToken, "client")
	require.ErrorIs(t, err, service.ErrOAuthRefreshRevoked)

	// 撤销不是客户端永久黑名单：用户之后重新授权同一客户端会得到新授权族，必须可用。
	reauthorized, err := svc.IssueTokens(1, "client", service.OAuthDefaultScope, svc.ResourceURI())
	require.NoError(t, err)
	_, err = svc.RefreshTokens(reauthorized.RefreshToken, "client")
	require.NoError(t, err, "重新授权的新刷新链不得被旧授权族撤销误伤")
}
