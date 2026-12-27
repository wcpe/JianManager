package middleware

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// 认证失败的统一文案（各中间件与混合鉴权共用，避免同一情形的措辞漂移）。
const (
	msgMissingCredentials = "缺少认证信息"
	msgBadAuthContext     = "认证信息异常"
	msgInvalidJWT         = "Token 无效或已过期"
	msgStaleJWT           = "Token 已失效"
	msgLoadAccessFailed   = "加载用户权限失败"
	msgInvalidUserToken   = "用户令牌无效或已失效"
	msgInvalidAgentToken  = "Agent Token 无效或已过期"
	msgAgentAuthDisabled  = "Agent Token 鉴权未启用"
)

// applyAgentPrincipal 把已认证的 Agent principal 写入上下文（与 AgentAuth 同口径）。
func applyAgentPrincipal(c *gin.Context, p *service.AgentPrincipal) {
	c.Set(CtxAgentPrincipal, p)
	c.Set(CtxActorKind, "agent")
	// 兼容审计中间件：用 token id 占位 userId（审计 service 需识别 actor_kind）。
	c.Set(CtxUserID, p.TokenID)
	c.Set(CtxUsername, "agent:"+p.Name)
	c.Set(CtxRole, 0)
	c.Set(CtxAgentClient, service.NormalizeAgentClient(c.GetHeader(HeaderAgentClient)))
	c.Set(CtxAgentCallStart, time.Now())
}

// applyUserTokenPrincipal 把已认证的用户令牌主体写入上下文。
// 复用 JWT 侧既有键（CtxUserID 等），使 RequirePerm / LoadAccess 无需感知凭证来源。
func applyUserTokenPrincipal(c *gin.Context, p *service.UserTokenPrincipal) {
	c.Set(CtxUserTokenPrincipal, p)
	c.Set(CtxUserID, p.UserID)
	c.Set(CtxUsername, p.Username)
	c.Set(CtxRole, p.Role)
	c.Set(CtxAuthVersion, p.AuthVersion)
}

// parseUserJWT 解析人类 JWT access token 并把 claims 写入上下文。
// 返回 (失败文案, 是否成功)。
func parseUserJWT(c *gin.Context, secret, tokenStr string) (string, bool) {
	claims := &service.Claims{}
	token, err := jwt.ParseWithClaims(tokenStr, claims, func(t *jwt.Token) (interface{}, error) {
		return []byte(secret), nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}))
	if err != nil || !token.Valid || claims.TokenType != service.TokenTypeAccess {
		return msgInvalidJWT, false
	}
	c.Set(CtxUserID, claims.UserID)
	c.Set(CtxUsername, claims.Username)
	c.Set(CtxRole, claims.Role)
	c.Set(CtxAuthVersion, claims.AuthVersion)
	return "", true
}

// loadUserAccess 加载当前用户的授权上下文并写入 CtxAccess（含 jmut_ 收窄）。
// 返回 (失败文案, 是否成功)。
func loadUserAccess(c *gin.Context, authz *service.AuthzService) (string, bool) {
	userID, exists := c.Get(CtxUserID)
	if !exists {
		return msgMissingCredentials, false
	}
	uid, ok := userID.(uint)
	if !ok {
		return msgBadAuthContext, false
	}
	rawVersion, ok := c.Get(CtxAuthVersion)
	if !ok {
		return msgBadAuthContext, false
	}
	version, ok := rawVersion.(uint)
	if !ok {
		return msgBadAuthContext, false
	}
	if authz == nil {
		return msgBadAuthContext, false
	}
	access, err := authz.LoadUserAccess(uid)
	if err != nil {
		return msgLoadAccessFailed, false
	}
	if access.AuthVersion != version {
		return msgStaleJWT, false
	}
	// 用户令牌（jmut_）收窄：把令牌声明的能力 ∩ 资源 scope 落到 access 上，
	// 使 RequirePerm / CanAccessInstance / AccessibleInstanceIDs 全链路生效，
	// 越权统一 403。窄化在请求内完成，降权用户再次请求即自动收窄。
	if principal := GetUserTokenPrincipal(c); principal != nil {
		NarrowAccessForUserToken(access, principal)
	}
	c.Set(CtxAccess, access)
	return "", true
}

// BearerAuthConfig 混合鉴权配置：Agent Token（jmat_）优先，用户令牌（jmut_）/人类 JWT 兜底。
//
// 适用面是同时面向机器调用方（业务台 / CLI 持 Agent Token）与运维页面（浏览器 JWT /
// 用户令牌）的端点（业务事件流、位点查询、对外只读统计契约）。两类合法主体并列，
// 都失败才 401——不放宽任何一条既有校验。
//
// 实现上按 Token 前缀「三选一」，且整条链只调用一次 c.Next()：
// AgentAuth / JWTAuth / LoadAccess 都以 c.Next() 收尾，把它们串在同一条链上会把
// 后续中间件与最终 handler 推进多遍（第一遍执行时后续上下文键尚未注入）。
type BearerAuthConfig struct {
	// Agent Agent Token 服务；nil 时 jmat_ 一律 401。
	Agent *service.AgentTokenService
	// UserToken 用户自助令牌服务；nil 时 jmut_ 一律 401。
	UserToken *service.UserTokenService
	// Authz 授权上下文加载器（用户分支必需）。
	Authz *service.AuthzService
	// JWTSecret 人类 JWT 验签密钥。
	JWTSecret string
	// Unauthorized 自定义 401 响应体；缺省 {error:"UNAUTHORIZED",message}。
	// 对外统计契约要求 {code:"UNAUTHORIZED",message}，由调用方提供。
	Unauthorized func(c *gin.Context, message string)
	// Forbidden 自定义 403 响应体；缺省 {error:"FORBIDDEN",message}。
	Forbidden func(c *gin.Context, message string)
	// RequireUserNode 用户分支的附加权限节点（如 instance.read）。
	// Agent 分支不经过它：Agent 自带 capability 与 scope 约束。
	RequireUserNode string
	// RequireUserNodeMessage RequireUserNode 不满足时的文案（缺省「权限不足」）。
	RequireUserNodeMessage string
	// AfterUserAuth 用户分支鉴权与权限节点都通过后的钩子（如计算可访问实例集合）。
	AfterUserAuth func(c *gin.Context)
}

func (cfg BearerAuthConfig) abortUnauthorized(c *gin.Context, message string) {
	if cfg.Unauthorized != nil {
		cfg.Unauthorized(c, message)
		return
	}
	c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
		"error":   "UNAUTHORIZED",
		"message": message,
	})
}

func (cfg BearerAuthConfig) abortForbidden(c *gin.Context, message string) {
	if cfg.Forbidden != nil {
		cfg.Forbidden(c, message)
		return
	}
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
		"error":   "FORBIDDEN",
		"message": message,
	})
}

// BearerAuth 返回混合鉴权中间件（按 Token 前缀三选一，只调用一次 c.Next()）。
func BearerAuth(cfg BearerAuthConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		auth := c.GetHeader("Authorization")
		tokenStr := strings.TrimPrefix(auth, "Bearer ")
		hasBearer := strings.HasPrefix(auth, "Bearer ") && tokenStr != ""

		if hasBearer && strings.HasPrefix(tokenStr, "jmat_") {
			// ── Agent 分支：自带 capability 与 scope，不再叠 RBAC ──
			if cfg.Agent == nil {
				cfg.abortUnauthorized(c, msgAgentAuthDisabled)
				return
			}
			p, err := cfg.Agent.Authenticate(tokenStr)
			if err != nil {
				cfg.abortUnauthorized(c, msgInvalidAgentToken)
				return
			}
			applyAgentPrincipal(c, p)
			c.Next()
			return
		}

		// ── 用户分支：jmut_ 用户令牌优先，其余按人类 JWT 解析 ──
		if !hasBearer {
			cfg.abortUnauthorized(c, msgMissingCredentials)
			return
		}
		if strings.HasPrefix(tokenStr, "jmut_") {
			if cfg.UserToken == nil {
				cfg.abortUnauthorized(c, msgInvalidUserToken)
				return
			}
			p, err := cfg.UserToken.Authenticate(tokenStr)
			if err != nil {
				cfg.abortUnauthorized(c, msgInvalidUserToken)
				return
			}
			applyUserTokenPrincipal(c, p)
		} else if msg, ok := parseUserJWT(c, cfg.JWTSecret, tokenStr); !ok {
			cfg.abortUnauthorized(c, msg)
			return
		}
		if msg, ok := loadUserAccess(c, cfg.Authz); !ok {
			cfg.abortUnauthorized(c, msg)
			return
		}
		if cfg.RequireUserNode != "" {
			access := getAccess(c)
			if access == nil || !access.Can(cfg.RequireUserNode) {
				message := cfg.RequireUserNodeMessage
				if message == "" {
					message = "权限不足"
				}
				cfg.abortForbidden(c, message)
				return
			}
		}
		if cfg.AfterUserAuth != nil {
			cfg.AfterUserAuth(c)
		}
		c.Next()
	}
}
