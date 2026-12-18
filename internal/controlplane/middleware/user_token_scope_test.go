package middleware

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// 用户令牌收窄回归测试：只读令牌调写接口必须 403，
// scope 外实例必须 403，scope 内读取放行。

func setupTokenScopeChain(t *testing.T) (*gin.Engine, *service.UserTokenService, *service.AuthzService, *gorm.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.UserToken{}, &model.DeviceCode{},
		&model.RoleTemplate{}, &model.RolePermission{},
		&model.UserRoleBinding{}, &model.UserPermissionOverride{},
		&model.GroupMember{}, &model.GroupInstance{}, &model.Instance{}, &model.Node{},
	))
	authz := service.NewAuthzService(db)
	require.NoError(t, authz.Permissions().SeedSystemRoles())
	tokenSvc := service.NewUserTokenService(db, authz)

	r := gin.New()
	r.Use(UserTokenAuth(tokenSvc))
	r.Use(JWTAuth("test-secret"))
	r.Use(LoadAccess(authz))
	r.GET("/read", RequirePerm("instance.read"), func(c *gin.Context) { c.Status(http.StatusOK) })
	r.POST("/write", RequirePerm("instance.write"), func(c *gin.Context) { c.Status(http.StatusOK) })
	r.POST("/operate", RequirePerm("instance.operate"), func(c *gin.Context) { c.Status(http.StatusOK) })
	r.GET("/inst/:id", func(c *gin.Context) {
		var id uint
		if _, err := fmt.Sscanf(c.Param("id"), "%d", &id); err != nil || id == 0 {
			c.Status(http.StatusBadRequest)
			return
		}
		ok, err := authz.CanAccessInstance(getAccess(c), id)
		require.NoError(t, err)
		if !ok {
			c.Status(http.StatusForbidden)
			return
		}
		c.Status(http.StatusOK)
	})
	return r, tokenSvc, authz, db
}

func tokenReq(r *gin.Engine, method, path, token string) int {
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code
}

func TestUserToken_CapabilityNarrowingEnforced(t *testing.T) {
	r, tokenSvc, authz, db := setupTokenScopeChain(t)

	user := model.User{Username: "u1", Password: "x", Role: model.RoleMember, Status: model.UserStatusActive}
	require.NoError(t, db.Create(&user).Error)
	// 绑定拥有 instance.read + instance.write 的角色，使令牌能力落在用户权限内。
	role, err := authz.Permissions().CreateRole("rw", "", []string{"instance.read", "instance.write"})
	require.NoError(t, err)
	require.NoError(t, authz.Permissions().BindUserRole(user.ID, role.ID))

	// 只读令牌：只声明 instance.read
	res, err := tokenSvc.Create(user.ID, service.CreateUserTokenRequest{
		Name:         "ro",
		Capabilities: []string{"instance.read"},
	})
	require.NoError(t, err)

	assert.Equal(t, http.StatusOK, tokenReq(r, "GET", "/read", res.Plaintext), "scope 内读取应放行")
	assert.Equal(t, http.StatusForbidden, tokenReq(r, "POST", "/write", res.Plaintext), "只读令牌写操作应 403")
}

func TestUserToken_EmptyCapabilityIntersectionStaysDenied(t *testing.T) {
	r, tokenSvc, authz, db := setupTokenScopeChain(t)

	user := model.User{Username: "u1n", Password: "x", Role: model.RoleMember, Status: model.UserStatusActive}
	require.NoError(t, db.Create(&user).Error)
	// 用户只有写权限；令牌只声明读权限，交集为空。空交集必须表示「无一能力」，
	// 不能被当成「未声明限制」而回落到用户权限。
	role, err := authz.Permissions().CreateRole("write-only", "", []string{"instance.write"})
	require.NoError(t, err)
	require.NoError(t, authz.Permissions().BindUserRole(user.ID, role.ID))

	res, err := tokenSvc.Create(user.ID, service.CreateUserTokenRequest{
		Name:         "empty-intersection",
		Capabilities: []string{"instance.read"},
	})
	require.NoError(t, err)

	assert.Equal(t, http.StatusForbidden, tokenReq(r, "GET", "/read", res.Plaintext))
	assert.Equal(t, http.StatusForbidden, tokenReq(r, "POST", "/write", res.Plaintext), "空权限交集不得放大为签发人权限")
}

func TestUserToken_AgentCapabilityMapsToRBACNode(t *testing.T) {
	r, tokenSvc, authz, db := setupTokenScopeChain(t)

	user := model.User{Username: "u1m", Password: "x", Role: model.RoleMember, Status: model.UserStatusActive}
	require.NoError(t, db.Create(&user).Error)
	role, err := authz.Permissions().CreateRole("operator-only", "", []string{"instance.operate"})
	require.NoError(t, err)
	require.NoError(t, authz.Permissions().BindUserRole(user.ID, role.ID))

	res, err := tokenSvc.Create(user.ID, service.CreateUserTokenRequest{
		Name:         "life",
		Capabilities: []string{"instance.life"},
	})
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, tokenReq(r, "POST", "/operate", res.Plaintext), "instance.life 必须映射到 instance.operate")
}

func TestUserToken_ExplicitEmptyCapabilitiesMeansUnrestricted(t *testing.T) {
	r, tokenSvc, authz, db := setupTokenScopeChain(t)

	user := model.User{Username: "u1e", Password: "x", Role: model.RoleMember, Status: model.UserStatusActive}
	require.NoError(t, db.Create(&user).Error)
	role, err := authz.Permissions().CreateRole("rw-empty", "", []string{"instance.read", "instance.write"})
	require.NoError(t, err)
	require.NoError(t, authz.Permissions().BindUserRole(user.ID, role.ID))

	res, err := tokenSvc.Create(user.ID, service.CreateUserTokenRequest{
		Name:         "empty-caps",
		Capabilities: []string{},
	})
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, tokenReq(r, "GET", "/read", res.Plaintext), "显式空数组必须与省略字段同义，不额外收窄")
}

func TestUserToken_InstanceScopeEnforced(t *testing.T) {
	r, tokenSvc, _, db := setupTokenScopeChain(t)

	user := model.User{Username: "u2", Password: "x", Role: model.RolePlatformAdmin, Status: model.UserStatusActive}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&model.Instance{Name: "i1", NodeID: 1}).Error)
	require.NoError(t, db.Create(&model.Instance{Name: "i2", NodeID: 2}).Error)

	// 令牌 scope 限定 instance 1
	res, err := tokenSvc.Create(user.ID, service.CreateUserTokenRequest{
		Name:              "scoped",
		ScopedInstanceIDs: []uint{1},
	})
	require.NoError(t, err)

	assert.Equal(t, http.StatusOK, tokenReq(r, "GET", "/inst/1", res.Plaintext))
	assert.Equal(t, http.StatusForbidden, tokenReq(r, "GET", "/inst/2", res.Plaintext), "scope 外实例应 403")
}

// bearerAuthEngine 组装只挂 BearerAuth 的最小引擎（模拟 /stats 与业务流的混合鉴权面）。
func bearerAuthEngine(t *testing.T, cfg BearerAuthConfig) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	g := r.Group("/api/v1")
	g.Use(BearerAuth(cfg))
	g.GET("/probe", func(c *gin.Context) {
		scene := "user"
		if p := GetAgentPrincipal(c); p != nil {
			scene = "agent"
		} else if GetUserTokenPrincipal(c) != nil {
			scene = "user-token"
		}
		c.JSON(http.StatusOK, gin.H{"scene": scene, "userId": GetUserID(c)})
	})
	return r
}

// TestBearerAuth_UserTokenBranchBearerAuth 混合鉴权必须接受 jmut_（此前 /stats 与业务流都不认它）。
func TestBearerAuth_UserTokenBranchEndsWithAccess(t *testing.T) {
	_, tokenSvc, authz, db := setupTokenScopeChain(t)

	user := model.User{Username: "u-mixed", Password: "x", Role: model.RoleMember, Status: model.UserStatusActive}
	require.NoError(t, db.Create(&user).Error)
	role, err := authz.Permissions().CreateRole("mixed", "", []string{"instance.read"})
	require.NoError(t, err)
	require.NoError(t, authz.Permissions().BindUserRole(user.ID, role.ID))
	res, err := tokenSvc.Create(user.ID, service.CreateUserTokenRequest{Name: "mixed"})
	require.NoError(t, err)

	jwtSecret := "test-secret"
	r := bearerAuthEngine(t, BearerAuthConfig{
		UserToken: tokenSvc,
		Authz:     authz,
		JWTSecret: jwtSecret,
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/probe", nil)
	req.Header.Set("Authorization", "Bearer "+res.Plaintext)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := parseBearerBody(t, w)
	assert.Equal(t, "user-token", body["scene"], "jmut_ 必须走用户令牌分支")

	// 无凭据：401。
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/probe", nil))
	require.Equal(t, http.StatusUnauthorized, w.Code)
}

// TestBearerAuth_RejectsUnknownPrefix 非 jmat_/jmut_ 的 Bearer 按 JWT 解析，失败即 401。
func TestBearerAuth_RejectsUnknownPrefix(t *testing.T) {
	_, tokenSvc, authz, _ := setupTokenScopeChain(t)
	r := bearerAuthEngine(t, BearerAuthConfig{
		UserToken: tokenSvc,
		Authz:     authz,
		JWTSecret: "test-secret",
	})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/probe", nil)
	req.Header.Set("Authorization", "Bearer not-a-token")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusUnauthorized, w.Code)
	body := parseBearerBody(t, w)
	assert.Equal(t, "UNAUTHORIZED", body["error"])
}

// parseBearerBody 解析响应体为通用 map（测试助手）。
func parseBearerBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	return out
}
