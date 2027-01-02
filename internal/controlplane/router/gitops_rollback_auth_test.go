package router

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

type rollbackAuthFixture struct {
	db                *gorm.DB
	authz             *service.AuthzService
	sessionStore      *service.UserTokenService
	creator, reviewer uint
	targets           []uint
	order             model.RollbackOrder
	access            *service.UserAccess
}

func newRollbackAuthFixture(t *testing.T) *rollbackAuthFixture {
	t.Helper()
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserToken{}, &model.RollbackOrder{}, &model.ReleaseManifest{}))
	authz := service.NewAuthzService(db)
	f := &rollbackAuthFixture{db: db, authz: authz, sessionStore: service.NewUserTokenService(db, authz)}
	for i := 1; i <= 2; i++ {
		g := model.Group{Name: fmt.Sprint("group-", i)}
		require.NoError(t, db.Create(&g).Error)
		inst := model.Instance{NodeID: uint(i), Name: fmt.Sprint("target-", i)}
		require.NoError(t, db.Create(&inst).Error)
		require.NoError(t, db.Create(&model.GroupInstance{GroupID: g.ID, InstanceID: inst.ID}).Error)
		f.targets = append(f.targets, inst.ID)
	}
	for i, dest := range []*uint{&f.creator, &f.reviewer} {
		u := model.User{Username: fmt.Sprint("operator-", i), Role: model.RoleMember}
		require.NoError(t, db.Create(&u).Error)
		*dest = u.ID
		var nodes []model.UserPermissionOverride
		for _, node := range []string{"instance.read", "release.read", "release.write", "release.rollback", "workspace.write"} {
			nodes = append(nodes, model.UserPermissionOverride{Node: node, Effect: model.OverrideAllow})
		}
		require.NoError(t, authz.Permissions().SetUserOverrides(u.ID, nodes))
		for _, target := range f.targets {
			var gi model.GroupInstance
			require.NoError(t, db.Where("instance_id = ?", target).First(&gi).Error)
			require.NoError(t, db.Create(&model.GroupMember{GroupID: gi.GroupID, UserID: u.ID}).Error)
		}
	}
	m := model.ReleaseManifest{Revision: 3, CreatedBy: f.creator}
	require.NoError(t, db.Create(&m).Error)
	f.order = model.RollbackOrder{CreatedBy: f.creator, TargetManifestID: m.ID, TargetIDsJSON: fmt.Sprintf("[%d,%d]", f.targets[0], f.targets[1]), State: model.RollbackStatusAwaitingApproval, ApprovalState: model.RollbackApprovalPending}
	require.NoError(t, db.Create(&f.order).Error)
	var err error
	f.access, err = authz.LoadUserAccess(f.reviewer)
	require.NoError(t, err)
	return f
}

func (f *rollbackAuthFixture) approve(t *testing.T, principal *service.UserTokenPrincipal, expected int) {
	t.Helper()
	r := gin.New()
	group := r.Group("/api/v1", func(c *gin.Context) {
		c.Set(middleware.CtxUserID, f.reviewer)
		c.Set(middleware.CtxAccess, f.access)
		if principal != nil {
			c.Set(middleware.CtxUserTokenPrincipal, principal)
		}
	})
	registerGitOpsRollback(group, gitops.NewRollbackService(f.db), f.authz, nil, f.sessionStore)
	response := makeRequest(r, http.MethodPost, fmt.Sprintf("/api/v1/gitops/rollbacks/%d/approve", f.order.ID), map[string]any{"revision": 3, "comment": "review"}, "")
	require.Equal(t, expected, response.Code, response.Body.String())
	var actual model.RollbackOrder
	require.NoError(t, f.db.First(&actual, f.order.ID).Error)
	if expected == http.StatusOK {
		require.Equal(t, model.RollbackApprovalApproved, actual.ApprovalState)
	} else {
		require.Equal(t, model.RollbackApprovalPending, actual.ApprovalState)
	}
}

func TestGitOpsRollbackRechecksBothActors(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		f := newRollbackAuthFixture(t)
		require.True(t, RollbackActorsAuthorized(f.authz, f.creator, f.reviewer, f.targets))
		require.False(t, RollbackActorsAuthorized(f.authz, f.creator, f.creator, f.targets))
		require.False(t, RollbackActorsAuthorized(f.authz, f.creator, f.reviewer, nil))
		require.False(t, RollbackActorsAuthorized(nil, f.creator, f.reviewer, f.targets))
		f.approve(t, nil, http.StatusOK)
	})
	for _, role := range []string{"creator", "reviewer"} {
		for _, change := range []string{"disabled", "last-group", "release.rollback", "release.read", "release.write", "instance.read", "workspace.write"} {
			t.Run(role+"/"+change, func(t *testing.T) {
				f := newRollbackAuthFixture(t)
				actor := f.creator
				if role == "reviewer" {
					actor = f.reviewer
				}
				switch change {
				case "disabled":
					require.NoError(t, f.db.Model(&model.User{}).Where("id = ?", actor).Update("status", model.UserStatusDisabled).Error)
				case "last-group":
					var gi model.GroupInstance
					require.NoError(t, f.db.Where("instance_id = ?", f.targets[1]).First(&gi).Error)
					require.NoError(t, f.db.Where("user_id = ? AND group_id = ?", actor, gi.GroupID).Delete(&model.GroupMember{}).Error)
					require.True(t, RollbackActorsAuthorized(f.authz, f.creator, f.reviewer, f.targets[:1]))
				default:
					require.NoError(t, f.db.Model(&model.UserPermissionOverride{}).Where("user_id = ? AND node = ?", actor, change).Update("effect", model.OverrideDeny).Error)
				}
				if role == "reviewer" && change == "workspace.write" {
					require.True(t, RollbackActorsAuthorized(f.authz, f.creator, f.reviewer, f.targets))
					f.approve(t, nil, http.StatusOK)
					return
				}
				require.False(t, RollbackActorsAuthorized(f.authz, f.creator, f.reviewer, f.targets))
				f.approve(t, nil, http.StatusForbidden)
			})
		}
	}
	t.Run("changed auth version", func(t *testing.T) {
		f := newRollbackAuthFixture(t)
		require.NoError(t, f.db.Model(&model.User{}).Where("id = ?", f.reviewer).Update("auth_version", f.access.AuthVersion+1).Error)
		f.approve(t, nil, http.StatusForbidden)
	})
}

func TestGitOpsRollbackRechecksToken(t *testing.T) {
	// 只在隔离测试库构建请求主体和元数据，覆盖身份加载后令牌发生变化的情况。
	for _, change := range []string{"valid", "revoked", "expired", "node", "instance", "narrowed", "changed capability", "empty intersection", "wrong owner", "missing service"} {
		t.Run(change, func(t *testing.T) {
			f := newRollbackAuthFixture(t)
			p := &service.UserTokenPrincipal{UserID: f.reviewer, Role: f.access.Role, AuthVersion: f.access.AuthVersion, InstanceIDs: f.targets, NodeIDs: []uint{1, 2}}
			tok := model.UserToken{UserID: f.reviewer, AuthVersion: p.AuthVersion, ExpiresAt: time.Now().Add(time.Hour)}
			switch change {
			case "revoked":
				tok.Revoked = true
			case "expired":
				tok.ExpiresAt = time.Now().Add(-time.Minute)
			case "node":
				p.NodeIDs = p.NodeIDs[:1]
			case "instance":
				p.InstanceIDs = p.InstanceIDs[:1]
			case "changed capability":
				tok.Capabilities = `["read"]`
			case "empty intersection":
				tok.Capabilities = `["read"]`
				p.CapabilitiesRestricted = true
			case "wrong owner":
				tok.UserID = f.creator
			case "missing service":
				f.sessionStore = nil
			}
			raw, err := json.Marshal(p.NodeIDs)
			require.NoError(t, err)
			tok.ScopedNodeIDs = string(raw)
			raw, err = json.Marshal(p.InstanceIDs)
			require.NoError(t, err)
			tok.ScopedInstanceIDs = string(raw)
			if change == "narrowed" {
				tok.ScopedNodeIDs = "[1]"
			}
			require.NoError(t, f.db.Create(&tok).Error)
			p.TokenID = tok.ID
			expected := http.StatusForbidden
			if change == "valid" {
				expected = http.StatusOK
			}
			f.approve(t, p, expected)
		})
	}
}

func TestGitOpsRollbackRevocationDuringReview(t *testing.T) {
	f := newRollbackAuthFixture(t)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/review", nil)
	ctx.Set(middleware.CtxUserID, f.reviewer)
	ctx.Set(middleware.CtxAccess, f.access)
	request, allowed := rollbackWriteContext(ctx, f.authz, f.sessionStore, false, false)
	require.True(t, allowed(f.targets[1]))

	// 模拟清单核验期间撤销了最后一个目标的组成员资格。
	var gi model.GroupInstance
	require.NoError(t, f.db.Where("instance_id = ?", f.targets[1]).First(&gi).Error)
	require.NoError(t, f.db.Where("user_id = ? AND group_id = ?", f.reviewer, gi.GroupID).Delete(&model.GroupMember{}).Error)
	_, err := gitops.NewRollbackService(f.db).Approve(request, f.reviewer, f.order.ID, 3, "review")
	require.ErrorIs(t, err, gitops.ErrForbidden)
	require.True(t, allowed(f.targets[0]))
	require.False(t, allowed(f.targets[1]))
	var order model.RollbackOrder
	require.NoError(t, f.db.First(&order, f.order.ID).Error)
	require.Equal(t, model.RollbackApprovalPending, order.ApprovalState)
}

func TestGitOpsDeliveryActorsRecheckScope(t *testing.T) {
	f := newRollbackAuthFixture(t)
	check := func() bool { return DeliveryActorsAuthorized(f.authz, f.creator, f.reviewer, f.targets) }
	require.False(t, check())
	require.NoError(t, f.authz.Permissions().SetUserOverrides(f.reviewer, []model.UserPermissionOverride{{Node: "approval.decide", Effect: model.OverrideAllow}, {Node: "instance.read", Effect: model.OverrideAllow}}))
	require.True(t, check())
	require.False(t, DeliveryActorsAuthorized(f.authz, f.creator, f.creator, f.targets))
	require.False(t, DeliveryActorsAuthorized(f.authz, f.creator, f.reviewer, nil))
	var gi model.GroupInstance
	require.NoError(t, f.db.Where("instance_id = ?", f.targets[1]).First(&gi).Error)
	require.NoError(t, f.db.Where("user_id = ? AND group_id = ?", f.reviewer, gi.GroupID).Delete(&model.GroupMember{}).Error)
	require.False(t, check())
}

// 新出库和历史重放都需要申请人当前仍有建锁资格。
func TestGitOpsRollbackJarRejectsDowngradedOwner(t *testing.T) {
	f := newRollbackAuthFixture(t)
	require.NoError(t, f.db.Model(&f.order).Updates(map[string]any{"history_delivery_id": 4, "jar_lock_id": "test-lock", "target_ids_json": fmt.Sprintf("[%d]", f.targets[0])}).Error)
	f.approve(t, nil, http.StatusForbidden)
}

func TestGitOpsRollbackJarHumanAndCurrentPermission(t *testing.T) {
	for _, mode := range []string{"human", "token", "disabled", "scope"} {
		t.Run(mode, func(t *testing.T) {
			f := newRollbackAuthFixture(t)
			require.NoError(t, f.db.Model(&model.User{}).Where("id = ?", f.creator).Update("role", model.RolePlatformAdmin).Error)
			require.True(t, JarApplicantAuthorized(f.authz, f.creator, f.targets[0]))
			require.False(t, JarApplicantAuthorized(nil, f.creator, f.targets[0]))
			require.False(t, JarApplicantAuthorized(f.authz, f.creator, 0))
			require.False(t, JarApplicantAuthorized(f.authz, f.reviewer, f.targets[0]))
			require.NoError(t, f.db.Model(&f.order).Updates(map[string]any{"history_delivery_id": 4, "jar_lock_id": "test-lock", "target_ids_json": fmt.Sprintf("[%d]", f.targets[0])}).Error)
			switch mode {
			case "human":
				f.approve(t, nil, http.StatusOK)
				return
			case "token":
				tok := model.UserToken{UserID: f.reviewer, AuthVersion: f.access.AuthVersion, ExpiresAt: time.Now().Add(time.Hour)}
				require.NoError(t, f.db.Create(&tok).Error)
				f.approve(t, &service.UserTokenPrincipal{TokenID: tok.ID, UserID: f.reviewer, AuthVersion: f.access.AuthVersion, Role: f.access.Role}, http.StatusForbidden)
				return
			case "disabled":
				require.NoError(t, f.db.Model(&model.User{}).Where("id = ?", f.creator).Update("status", model.UserStatusDisabled).Error)
			case "scope":
				require.NoError(t, f.db.Model(&f.order).Update("target_ids_json", fmt.Sprintf("[%d,%d]", f.targets[0], f.targets[1])).Error)
			}
			f.approve(t, nil, http.StatusForbidden)
		})
	}
}

func TestGitOpsRollbackJarRequestRequiresHumanAdmin(t *testing.T) {
	for _, mode := range []string{"token", "agent", "member", "revoked", "grant_missing"} {
		t.Run(mode, func(t *testing.T) {
			f := newRollbackAuthFixture(t)
			if mode != "member" {
				require.NoError(t, f.db.Model(&model.User{}).Where("id = ?", f.creator).Update("role", model.RolePlatformAdmin).Error)
			}
			access, err := f.authz.LoadUserAccess(f.creator)
			require.NoError(t, err)
			if mode == "grant_missing" {
				delete(access.Nodes, "release.write")
			}
			if mode == "revoked" {
				require.NoError(t, f.db.Model(&model.User{}).Where("id = ?", f.creator).Update("role", model.RoleMember).Error)
			}
			r := gin.New()
			g := r.Group("/api/v1", func(c *gin.Context) {
				c.Set(middleware.CtxUserID, f.creator)
				c.Set(middleware.CtxAccess, access)
				switch mode {
				case "token":
					c.Set(middleware.CtxUserTokenPrincipal, &service.UserTokenPrincipal{UserID: f.creator})
				case "agent":
					c.Set(middleware.CtxAgentPrincipal, &service.AgentPrincipal{})
				}
			})
			registerGitOpsRollback(g, gitops.NewRollbackService(f.db), f.authz, nil, f.sessionStore)
			resp := makeRequest(r, http.MethodPost, "/api/v1/gitops/rollbacks", map[string]any{
				"targetManifestId": f.order.TargetManifestID, "historyDeliveryId": 4, "environment": "test", "targetIds": f.targets[:1], "idempotencyKey": "jar-history-only",
			}, "")
			require.Equal(t, http.StatusForbidden, resp.Code)
		})
	}
}

func TestDevelopmentAdminReview(t *testing.T) {
	for _, mode := range []string{"test", "dev", "production-plane", "prod", "conflict", "disabled", "member", "missing", "user-token"} {
		t.Run(mode, func(t *testing.T) {
			f := newRollbackAuthFixture(t)
			f.reviewer = f.creator
			if mode != "member" {
				require.NoError(t, f.db.Model(&model.User{}).Where("id=?", f.creator).Update("role", model.RolePlatformAdmin).Error)
			}
			var err error
			f.access, err = f.authz.LoadUserAccess(f.creator)
			require.NoError(t, err)
			plane := service.DevelopmentPlane
			if mode == "production-plane" {
				plane = service.ProductionPlane
			}
			f.authz.SetDeployment(&service.Deployment{Role: plane})
			f.authz.SetReleaseDevMode(mode != "disabled")
			env := "test"
			if mode == "dev" || mode == "prod" {
				env = mode
			}
			require.NoError(t, f.db.Model(&f.order).Update("environment", env).Error)
			tags := fmt.Sprintf(`["environment:%s","namespace:%s"]`, env, env)
			require.NoError(t, f.db.Model(&model.Instance{}).Where("id IN ?", f.targets).Update("tags", tags).Error)
			if mode == "conflict" || mode == "missing" {
				other := `["environment:test","namespace:prod"]`
				if mode == "missing" {
					other = `[]`
				}
				require.NoError(t, f.db.Model(&model.Instance{}).Where("id=?", f.targets[1]).Update("tags", other).Error)
			}
			ok := mode == "test" || mode == "dev" || mode == "user-token"
			require.Equal(t, ok, DeliveryActorsAuthorized(f.authz, f.creator, f.creator, f.targets))
			require.Equal(t, ok, RollbackActorsAuthorized(f.authz, f.creator, f.creator, f.targets))
			if mode == "user-token" {
				f.approve(t, &service.UserTokenPrincipal{UserID: f.creator}, http.StatusForbidden)
				return
			}
			if ok {
				f.approve(t, nil, http.StatusOK)
			} else if mode == "conflict" || mode == "prod" || mode == "production-plane" {
				f.approve(t, nil, http.StatusNotFound)
			} else {
				f.approve(t, nil, http.StatusForbidden)
			}
		})
	}
}

func TestProductionReleaseApprovalUsesCurrentPlatformRole(t *testing.T) {
	f := newRollbackAuthFixture(t)
	f.authz.SetDeployment(&service.Deployment{Role: service.ProductionPlane})
	require.NoError(t, f.db.Model(&model.Instance{}).Where("id IN ?", f.targets).Update("tags", `["environment:prod","namespace:prod"]`).Error)
	require.False(t, f.authz.CanReviewOwnRelease(f.creator, f.targets))
	require.NoError(t, f.db.Model(&model.User{}).Where("id=?", f.creator).Update("role", model.RolePlatformAdmin).Error)
	require.True(t, f.authz.CanReviewOwnRelease(f.creator, f.targets))
	require.True(t, DeliveryActorsAuthorized(f.authz, f.reviewer, f.creator, f.targets))
	require.NoError(t, f.db.Model(&model.Instance{}).Where("id=?", f.targets[1]).Update("tags", `["environment:test","namespace:test"]`).Error)
	require.False(t, f.authz.CanReviewOwnRelease(f.creator, f.targets))
	require.NoError(t, f.db.Model(&model.User{}).Where("id=?", f.creator).Update("status", model.UserStatusDisabled).Error)
	require.False(t, f.authz.CanReviewOwnRelease(f.creator, f.targets[:1]))
}

func TestApprovalCenterRequiresEveryDeliveryTarget(t *testing.T) {
	for _, decision := range []string{"approve", "reject"} {
		t.Run(decision, func(t *testing.T) {
			f := newRollbackAuthFixture(t)
			var grants []model.UserPermissionOverride
			for _, node := range []string{"approval.read", "approval.decide", "instance.read", "release.read"} {
				grants = append(grants, model.UserPermissionOverride{Node: node, Effect: model.OverrideAllow})
			}
			require.NoError(t, f.authz.Permissions().SetUserOverrides(f.reviewer, grants))
			center := service.NewApprovalService(f.db)
			delivery := service.NewDeliveryService(f.db, nil, center)
			delivery.RegisterApproval(nil, func(owner, reviewer uint, ids []uint) bool {
				return DeliveryActorsAuthorized(f.authz, owner, reviewer, ids)
			})
			m := model.ReleaseManifest{CreatedBy: f.creator, State: gitops.ManifestStateVerified, Environment: "test", Revision: 1, Digest: gitops.ManifestDigest([]byte("manifest"))}
			require.NoError(t, f.db.Create(&m).Error)
			for _, id := range f.targets {
				require.NoError(t, f.db.Create(&model.ReleaseManifestItem{ManifestID: m.ID, TargetID: id, Kind: "config", Source: "git", Path: "server.properties", Digest: gitops.ManifestDigest([]byte("sample"))}).Error)
				require.NoError(t, f.db.Create(&model.ReleaseManifestTargetSnapshot{ManifestID: m.ID, TargetID: id, Authorized: true, Online: true}).Error)
			}
			b, _, e := delivery.Create(service.DeliveryInput{ManifestID: fmt.Sprint(m.ID), TargetIDs: f.targets, Mode: "approval", IdempotencyKey: "review-scope"}, f.creator)
			require.NoError(t, e)
			require.NotNil(t, b.ApprovalID)
			r := gin.New()
			group := r.Group("/api/v1", func(c *gin.Context) {
				current, err := f.authz.LoadUserAccess(f.reviewer)
				require.NoError(t, err)
				c.Set(middleware.CtxAccess, current)
				c.Set(middleware.CtxUserID, f.reviewer)
			})
			handler := NewApprovalHandler(center, nil, nil)
			handler.authz = f.authz
			handler.RegisterAdminRoutes(group, group)
			ticketURL := fmt.Sprintf("/api/v1/approvals/%d", *b.ApprovalID)
			require.Equal(t, http.StatusOK, makeRequest(r, http.MethodGet, ticketURL, nil, "").Code)
			var binding model.GroupInstance
			require.NoError(t, f.db.Where("instance_id=?", f.targets[1]).First(&binding).Error)
			require.NoError(t, f.db.Where("group_id=? AND user_id=?", binding.GroupID, f.reviewer).Delete(&model.GroupMember{}).Error)
			list := makeRequest(r, http.MethodGet, "/api/v1/approvals", nil, "")
			require.Equal(t, http.StatusOK, list.Code)
			require.Empty(t, parseJSON(t, list)["items"])
			require.Equal(t, http.StatusNotFound, makeRequest(r, http.MethodGet, ticketURL, nil, "").Code)
			require.Equal(t, http.StatusNotFound, makeRequest(r, http.MethodPost, ticketURL+"/"+decision, nil, "").Code)
			pending, e := center.GetApproval(*b.ApprovalID, nil)
			require.NoError(t, e)
			require.Equal(t, model.ApprovalStatusPending, pending.Status)
			require.Nil(t, pending.DecidedByUserID)
			require.Nil(t, pending.ConsumedAt)
			row, e := delivery.Get(b.ID)
			require.NoError(t, e)
			require.Equal(t, model.DeliveryBatchAwaitingApproval, row.State)
			require.NoError(t, f.db.Create(&model.GroupMember{GroupID: binding.GroupID, UserID: f.reviewer}).Error)
			require.Equal(t, http.StatusOK, makeRequest(r, http.MethodPost, ticketURL+"/"+decision, nil, "").Code)
			final, e := center.GetApproval(*b.ApprovalID, nil)
			require.NoError(t, e)
			want := model.ApprovalStatusExecuting
			if decision == "reject" {
				want = model.ApprovalStatusRejected
			}
			require.Equal(t, want, final.Status)
		})
	}
}
