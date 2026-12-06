package router

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// OAuthHandler 面向外部客户端的授权服务器端点。
//
// 与既有 /oauth/device（RFC 8628 设备授权）是两套东西，不能混用：
//   - 设备授权签发的仍是长期 jmut_ 令牌，给 CLI 用；
//   - 这里的 Authorization Code + PKCE 签发短时 access token，给无法保存
//     长期凭证、也不支持设备授权的外部连接器用。
//
// 端点布局遵循 MCP 授权规范与 RFC 8414：
//
//	GET  /.well-known/oauth-authorization-server   授权服务器元数据
//	GET  /.well-known/oauth-protected-resource     受保护资源元数据
//	POST /oauth/register                           动态客户端注册（RFC 7591）
//	GET  /oauth/authorize                          授权端点（需已登录）
//	POST /oauth/token                              令牌端点（code / refresh）
type OAuthHandler struct {
	svc *service.OAuthService
}

// NewOAuthHandler 创建处理器。
func NewOAuthHandler(svc *service.OAuthService) *OAuthHandler {
	return &OAuthHandler{svc: svc}
}

// RegisterWellKnownRoutes 挂匿名发现端点。
//
// 必须在根路径注册（非 /api/v1）：客户端按 issuer 域名直接拼 /.well-known/... 探测。
func (h *OAuthHandler) RegisterWellKnownRoutes(r gin.IRouter) {
	r.GET("/.well-known/oauth-authorization-server", h.AuthorizationServerMetadata)
	// 根路径保留给旧客户端；质询实际下发带资源路径的元数据 URL，保证 metadata.resource
	// 与客户端正在访问的 /api/v1/mcp 或 /api/v1/mcp/sse 精确一致。
	r.GET("/.well-known/oauth-protected-resource", h.ProtectedResourceMetadata)
	r.GET("/.well-known/oauth-protected-resource/api/v1/mcp", h.ProtectedResourceMetadata)
	r.GET("/.well-known/oauth-protected-resource/api/v1/mcp/sse", h.ProtectedResourceMetadata)
}

// RegisterOAuthRoutes 挂 OAuth 业务端点。匿名：这些端点本身就是认证入口。
func (h *OAuthHandler) RegisterOAuthRoutes(rg *gin.RouterGroup) {
	rg.POST("/oauth/register", h.Register)
	rg.GET("/oauth/authorize", h.AuthorizeGet)
	rg.GET("/oauth/client-info", h.ClientInfo)
	rg.POST("/oauth/token", h.Token)
	// RFC 7009 令牌撤销：客户端主动登出时调用。
	rg.POST("/oauth/revoke", h.Revoke)
}

// RegisterManagementRoutes 挂后台管理端点：列出/撤销自己的连接器授权。
func (h *OAuthHandler) RegisterManagementRoutes(rg *gin.RouterGroup) {
	rg.GET("/oauth/grants", h.ListGrants)
	rg.DELETE("/oauth/grants/:clientId", h.RevokeGrant)
}

// Revoke POST /api/v1/oauth/revoke（RFC 7009）
//
// 按规范：无论令牌是否存在都返回 200，避免用它探测令牌有效性。
func (h *OAuthHandler) Revoke(c *gin.Context) {
	// RFC 7009 允许公共客户端不带 secret，但 client_id 仍必须用来限定所有权；
	// 机密客户端则与 token 端点一样校验 secret。令牌不存在/不属于该客户端时
	// 同样返回 200，避免撤销端点成为令牌有效性探针。
	clientID := c.PostForm("client_id")
	clientSecret := c.PostForm("client_secret")
	if u, p, ok := c.Request.BasicAuth(); ok && clientID == "" {
		clientID, clientSecret = u, p
	}
	token := c.PostForm("token")
	if token == "" || clientID == "" {
		// 参数缺失不是「令牌不存在」；按 invalid_request 明确失败。
		oauthError(c, http.StatusBadRequest, "invalid_request", "缺少 token 或 client_id")
		return
	}
	client, err := h.svc.GetClient(clientID)
	if err != nil || h.svc.VerifyClientSecret(client, clientSecret) != nil {
		// RFC 7009：客户端认证失败必须按 invalid_client 失败；
		// 只有「客户端合法但令牌未知/不属于它」才返回 200 防探测。
		c.Header("WWW-Authenticate", `Basic realm="oauth"`)
		oauthError(c, http.StatusUnauthorized, "invalid_client", "客户端认证失败")
		return
	}
	_ = h.svc.RevokeByRefreshToken(token, clientID)
	c.Status(http.StatusOK)
}

// ListGrants GET /api/v1/oauth/grants —— 当前用户已授权的连接器。
func (h *OAuthHandler) ListGrants(c *gin.Context) {
	userID := middleware.GetUserID(c)
	if userID == 0 {
		oauthError(c, http.StatusUnauthorized, "access_denied", "需要登录")
		return
	}
	grants, err := h.svc.ListUserGrants(userID)
	if err != nil {
		oauthError(c, http.StatusInternalServerError, "server_error", "查询授权失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"grants": grants})
}

// RevokeGrant DELETE /api/v1/oauth/grants/:clientId —— 取消对某连接器的授权。
func (h *OAuthHandler) RevokeGrant(c *gin.Context) {
	userID := middleware.GetUserID(c)
	if userID == 0 {
		oauthError(c, http.StatusUnauthorized, "access_denied", "需要登录")
		return
	}
	clientID := c.Param("clientId")
	if clientID == "" {
		oauthError(c, http.StatusBadRequest, "invalid_request", "缺少 clientId")
		return
	}
	if err := h.svc.RevokeGrant(userID, clientID); err != nil {
		oauthError(c, http.StatusInternalServerError, "server_error", "撤销授权失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"revoked": true})
}

// RegisterAuthorizeConfirmRoutes 挂需登录的授权确认端点。
func (h *OAuthHandler) RegisterAuthorizeConfirmRoutes(rg *gin.RouterGroup) {
	rg.POST("/oauth/authorize", h.AuthorizeConfirm)
}

// AuthorizationServerMetadata GET /.well-known/oauth-authorization-server（RFC 8414）
func (h *OAuthHandler) AuthorizationServerMetadata(c *gin.Context) {
	issuer := h.issuerFor(c)
	c.JSON(http.StatusOK, gin.H{
		"issuer":                                issuer,
		"authorization_endpoint":                issuer + "/api/v1/oauth/authorize",
		"token_endpoint":                        issuer + "/api/v1/oauth/token",
		"registration_endpoint":                 issuer + "/api/v1/oauth/register",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none", "client_secret_post"},
		"scopes_supported":                      []string{service.OAuthReadScope, service.OAuthWriteScope},
	})
}

// ProtectedResourceMetadata GET /.well-known/oauth-protected-resource（RFC 9728）
//
// 告诉客户端「访问这个资源要用哪个授权服务器」，是 MCP 客户端发现流程的起点。
func (h *OAuthHandler) ProtectedResourceMetadata(c *gin.Context) {
	issuer := h.issuerFor(c)
	resourcePath := "/api/v1/mcp"
	if strings.HasSuffix(c.Request.URL.Path, "/api/v1/mcp/sse") {
		resourcePath += "/sse"
	}
	c.JSON(http.StatusOK, gin.H{
		"resource":              issuer + resourcePath,
		"authorization_servers": []string{issuer},
		"scopes_supported":      []string{service.OAuthReadScope, service.OAuthWriteScope},
		"bearer_methods_supported": []string{
			"header",
		},
	})
}

// Register POST /api/v1/oauth/register（RFC 7591 动态客户端注册）
func (h *OAuthHandler) Register(c *gin.Context) {
	var req service.OAuthClientRegistration
	if err := c.ShouldBindJSON(&req); err != nil {
		oauthError(c, http.StatusBadRequest, "invalid_client_metadata", "请求体不是合法的 JSON")
		return
	}
	out, err := h.svc.RegisterClient(req, c.ClientIP())
	if err != nil {
		// 注册参数问题按 RFC 7591 §3.2.2 返回 invalid_redirect_uri。
		oauthError(c, http.StatusBadRequest, "invalid_redirect_uri", err.Error())
		return
	}
	c.JSON(http.StatusCreated, out)
}

// authorizeParams 从 query 读取授权请求参数（GET/POST 共用）。
func authorizeParams(c *gin.Context) (clientID, redirectURI, responseType, scope, state, challenge, method, resource string) {
	get := func(k string) string {
		if v := c.Query(k); v != "" {
			return v
		}
		return c.PostForm(k)
	}
	return get("client_id"), get("redirect_uri"), get("response_type"), get("scope"),
		get("state"), get("code_challenge"), get("code_challenge_method"), get("resource")
}

// ClientInfo GET /api/v1/oauth/client-info —— 同意页按 client_id 回查受信任注册信息。
// client_id 本身是高熵公开标识；返回展示名不扩大任何授权。
func (h *OAuthHandler) ClientInfo(c *gin.Context) {
	client, err := h.svc.GetClient(c.Query("client_id"))
	if err != nil {
		oauthError(c, http.StatusBadRequest, "invalid_client", "客户端不存在")
		return
	}
	c.JSON(http.StatusOK, gin.H{"clientId": client.ClientID, "clientName": client.ClientName})
}

// AuthorizeGet GET /api/v1/oauth/authorize
//
// 校验请求后把客户端信息回给前端，由前端渲染同意页。不直接签发授权码——
// 必须等用户在页面上明确同意，否则等于任何人都能凭 client_id 拿到授权。
func (h *OAuthHandler) AuthorizeGet(c *gin.Context) {
	clientID, redirectURI, responseType, scope, state, challenge, method, resource := authorizeParams(c)

	client, err := h.svc.GetClient(clientID)
	if err != nil {
		oauthError(c, http.StatusBadRequest, "invalid_client", "客户端不存在")
		return
	}
	if err := h.svc.ValidateRedirect(client, redirectURI); err != nil {
		// 回调不合法时不重定向（会被用来钓鱼），直接报错。
		oauthError(c, http.StatusBadRequest, "invalid_request", "回调地址不在白名单")
		return
	}
	if responseType != "code" {
		redirectOAuthError(c, redirectURI, state, "unsupported_response_type", "仅支持 code")
		return
	}
	if challenge == "" {
		redirectOAuthError(c, redirectURI, state, "invalid_request", "缺少 code_challenge（必须使用 PKCE）")
		return
	}
	if method != "S256" {
		redirectOAuthError(c, redirectURI, state, "invalid_request", "仅支持 S256")
		return
	}
	if err := h.svc.ValidateScope(scope); err != nil {
		redirectOAuthError(c, redirectURI, state, "invalid_scope", err.Error())
		return
	}
	if err := h.svc.ValidateResource(resource); err != nil {
		redirectOAuthError(c, redirectURI, state, "invalid_target", err.Error())
		return
	}

	// OAuth 授权端点是浏览器导航入口，不是给前端轮询的 JSON API。
	// 校验回调合法后转入站内交互确认页；原 query 原样携带，确认页再用登录态提交。
	values := c.Request.URL.Query()
	// client_name 绝不进入可 bookmark/手改的页面 query；确认页按 client_id 回查注册记录。
	values.Del("client_name")
	location := "/oauth/authorize?" + values.Encode()
	c.Redirect(http.StatusFound, location)
}

// AuthorizeConfirm POST /api/v1/oauth/authorize —— 用户同意后签发授权码。
func (h *OAuthHandler) AuthorizeConfirm(c *gin.Context) {
	userID := middleware.GetUserID(c)
	if userID == 0 {
		oauthError(c, http.StatusUnauthorized, "access_denied", "需要登录后才能授权")
		return
	}
	// 同意授权必须是浏览器交互登录态；用户自助 jmut_ 只是 API 凭证，
	// 不能反过来替用户点击「同意」，否则受限令牌会自我扩权成 OAuth 授权。
	if middleware.GetUserTokenPrincipal(c) != nil {
		oauthError(c, http.StatusForbidden, "access_denied", "用户令牌不能用于交互式授权确认")
		return
	}
	clientID, redirectURI, _, scope, state, challenge, method, resource := authorizeParams(c)

	client, err := h.svc.GetClient(clientID)
	if err != nil {
		oauthError(c, http.StatusBadRequest, "invalid_client", "客户端不存在")
		return
	}
	if err := h.svc.ValidateRedirect(client, redirectURI); err != nil {
		oauthError(c, http.StatusBadRequest, "invalid_request", "回调地址不在白名单")
		return
	}
	if challenge == "" || method != "S256" {
		oauthError(c, http.StatusBadRequest, "invalid_request", "必须使用 S256 PKCE")
		return
	}
	if err := h.svc.ValidateScope(scope); err != nil {
		oauthError(c, http.StatusBadRequest, "invalid_scope", err.Error())
		return
	}
	if err := h.svc.ValidateResource(resource); err != nil {
		oauthError(c, http.StatusBadRequest, "invalid_target", err.Error())
		return
	}

	if c.PostForm("decision") == "deny" {
		redirectOAuthError(c, redirectURI, state, "access_denied", "用户拒绝授权")
		return
	}

	code, err := h.svc.IssueAuthorizationCode(clientID, userID, redirectURI, scope, resource, challenge, method)
	if err != nil {
		oauthError(c, http.StatusInternalServerError, "server_error", "签发授权码失败")
		return
	}

	sep := "?"
	if strings.Contains(redirectURI, "?") {
		sep = "&"
	}
	location := redirectURI + sep + "code=" + url.QueryEscape(code)
	if state != "" {
		location += "&state=" + url.QueryEscape(state)
	}
	c.JSON(http.StatusOK, gin.H{"redirect": location})
}

// Token POST /api/v1/oauth/token —— 授权码兑换 / 刷新令牌。
func (h *OAuthHandler) Token(c *gin.Context) {
	grantType := c.PostForm("grant_type")
	clientID := c.PostForm("client_id")
	clientSecret := c.PostForm("client_secret")

	// 支持 HTTP Basic 客户端认证（机密客户端的惯用做法）。
	if u, p, ok := c.Request.BasicAuth(); ok && clientID == "" {
		clientID, clientSecret = u, p
	}

	client, err := h.svc.GetClient(clientID)
	if err != nil {
		oauthError(c, http.StatusUnauthorized, "invalid_client", "客户端不存在")
		return
	}
	if err := h.svc.VerifyClientSecret(client, clientSecret); err != nil {
		oauthError(c, http.StatusUnauthorized, "invalid_client", "客户端认证失败")
		return
	}

	switch grantType {
	case "authorization_code":
		code := c.PostForm("code")
		redirectURI := c.PostForm("redirect_uri")
		verifier := c.PostForm("code_verifier")

		rec, err := h.svc.ConsumeAuthorizationCode(code, clientID, redirectURI, verifier)
		if err != nil {
			code := "invalid_grant"
			if errors.Is(err, service.ErrOAuthInvalidCodeVerifier) {
				code = "invalid_grant"
			}
			oauthError(c, http.StatusBadRequest, code, err.Error())
			return
		}
		out, err := h.svc.IssueTokensForSession(rec.UserID, clientID, rec.Scope, rec.Resource, rec.SessionID)
		if err != nil {
			oauthError(c, http.StatusInternalServerError, "server_error", "签发令牌失败")
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, out)

	case "refresh_token":
		refresh := c.PostForm("refresh_token")
		out, err := h.svc.RefreshTokens(refresh, clientID)
		if err != nil {
			oauthError(c, http.StatusBadRequest, "invalid_grant", err.Error())
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, out)

	default:
		oauthError(c, http.StatusBadRequest, "unsupported_grant_type", "仅支持 authorization_code 与 refresh_token")
	}
}

// issuerFor 返回服务启动时配置的固定 issuer。
//
// 不能按 Host/X-Forwarded-Host 动态拼装：那会让客户端无法控制的主机头
// 影响元数据与令牌签发，并让服务级 issuer 成为并发共享状态。
func (h *OAuthHandler) issuerFor(c *gin.Context) string {
	return h.svc.Issuer()
}

// oauthError 按 RFC 6749 §5.2 输出错误。
func oauthError(c *gin.Context, status int, code, desc string) {
	c.Header("Cache-Control", "no-store")
	c.JSON(status, gin.H{"error": code, "error_description": desc})
}

// redirectOAuthError 把错误通过回调地址带回客户端（RFC 6749 授权码错误重定向章节）。
func redirectOAuthError(c *gin.Context, redirectURI, state, code, desc string) {
	sep := "?"
	if strings.Contains(redirectURI, "?") {
		sep = "&"
	}
	loc := redirectURI + sep + "error=" + url.QueryEscape(code)
	if desc != "" {
		loc += "&error_description=" + url.QueryEscape(desc)
	}
	if state != "" {
		loc += "&state=" + url.QueryEscape(state)
	}
	// GET 是浏览器导航，必须真正跳转；POST 是站内确认页发起的 API 调用，
	// 返回回调地址由前端执行导航，避免 axios 自动跟随外部/custom-scheme 回调。
	if c.Request.Method == http.MethodPost {
		c.JSON(http.StatusOK, gin.H{"redirect": loc})
		return
	}
	c.Redirect(http.StatusFound, loc)
}
