package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// OAuthAuth 让 MCP 端点接受 OAuth access token。
//
// 与 AgentAuth 的分工：
//   - AgentAuth 处理 jmat_ 前缀的长期 Agent Token（CLI / CI 用）；
//   - 本中间件处理 OAuth 2.1 的短时 Bearer token（供外部客户端使用）。
//
// 两者并存：外部连接器不支持长期 Token、也不支持设备授权，只能走 OAuth；
// 而既有的 jmat_ 链路一行不改，避免影响已部署的自动化。
//
// 关键设计：OAuth token 会被映射成 **AgentPrincipal 的等价物**（ActAsUserID
// 指向授权用户），这样 MCP 工具层、审批拦截层、审计层的权限判定逻辑全部复用，
// 不需要为 OAuth 单独开一条代码路径——否则两套判定迟早分叉。
func OAuthAuth(oauthSvc *service.OAuthService, agentSvc *service.AgentTokenService, authzSvc *service.AuthzService) gin.HandlerFunc {
	return func(c *gin.Context) {
		if oauthSvc == nil || agentSvc == nil || authzSvc == nil {
			c.Next()
			return
		}
		auth := c.GetHeader("Authorization")
		if auth == "" || !strings.HasPrefix(auth, "Bearer ") {
			c.Next()
			return
		}
		token := strings.TrimPrefix(auth, "Bearer ")

		// jmat_ 前缀的交给 AgentAuth 处理，这里不抢。
		if strings.HasPrefix(token, "jmat_") {
			c.Next()
			return
		}

		claims, err := oauthSvc.ParseAccessToken(token)
		if err != nil {
			// 不是合法 OAuth token 时也放行给后续中间件判断，
			// 避免把「这不是 OAuth 令牌」误报成「认证失败」。
			c.Next()
			return
		}

		if err := oauthSvc.ValidateScope(claims.Scope); err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error":   "UNAUTHORIZED",
				"message": "OAuth 令牌 scope 无效",
			})
			return
		}
		// PrincipalForUser 先确认用户仍存在且未停用；能力/资源 scope 则复用助手身份
		// 同一条 RBAC 降权派生链，不给 OAuth 另造一套迟早分叉的权限语义。
		if _, err := agentSvc.PrincipalForUser(claims.UserID); err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error":   "UNAUTHORIZED",
				"message": "OAuth 令牌对应的用户不可用",
			})
			return
		}
		p, err := service.AssistantPrincipalForOwner(authzSvc, claims.UserID)
		if err != nil || p == nil {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error":   "FORBIDDEN",
				"message": "OAuth 令牌对应的用户没有可用 MCP 权限",
			})
			return
		}
		if !service.OAuthScopeAllowsWrite(claims.Scope) {
			p.Capabilities = service.OAuthReadCapabilities(p.Capabilities)
		}
		p.ActAsUserID = claims.UserID
		// 用客户端标识占位名称，让审计能区分是哪个连接器在操作。
		p.Name = "oauth:" + claims.ClientID
		p.TokenPrefix = "oauth"
		p.CredentialID = claims.SessionID

		c.Set(CtxAgentPrincipal, p)
		c.Set(CtxActorKind, "agent")
		c.Set(CtxUserID, claims.UserID)
		c.Set(CtxUsername, "oauth:"+claims.ClientID)
		c.Next()
	}
}
