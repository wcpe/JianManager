package router

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func rollbackPermissions(access *service.UserAccess, creator bool) bool {
	return access != nil && access.Can("release.rollback") && access.Can("release.read") &&
		access.Can("release.write") && access.Can("instance.read") && (!creator || access.Can("workspace.write"))
}

func rollbackTarget(authz *service.AuthzService, access *service.UserAccess, id uint) bool {
	if authz == nil || access == nil || id == 0 {
		return false
	}
	allowed, err := authz.CanManageInstance(access, id)
	return err == nil && allowed
}

// JarApplicantAuthorized 联合回退与首次交付使用相同的制品锁授权。
// 从数据库读取申请人当前的权限，不能沿用建单时的管理员快照。
func JarApplicantAuthorized(authz *service.AuthzService, applicant, target uint) bool {
	if authz == nil || applicant == 0 || target == 0 {
		return false
	}
	current, err := authz.LoadUserAccess(applicant)
	return err == nil && canCreateArtifactLock(current) && rollbackTarget(authz, current, target)
}

func jarHumanSession(c *gin.Context) bool {
	return middleware.GetAgentPrincipal(c) == nil && middleware.GetUserTokenPrincipal(c) == nil
}

func jarRollbackOrder(o *gitops.RollbackOrderView) bool {
	return o.HistoryDeliveryID != 0 || o.JarLockID != "" || o.JarLockDigest != ""
}

// DeliveryActorsAuthorized rechecks the original publisher and the human
// ticket reviewer before both approval paths dispatch a frozen batch.
func DeliveryActorsAuthorized(authz *service.AuthzService, applicant, reviewer uint, ids []uint) bool {
	if authz == nil || applicant == 0 || reviewer == 0 || (applicant == reviewer && !authz.CanReviewOwnRelease(reviewer, ids)) || len(ids) == 0 {
		return false
	}
	owner, err := authz.LoadUserAccess(applicant)
	if err != nil || owner == nil || !(owner.Can("release.write") || owner.Can("instance.write")) ||
		!(owner.Can("release.read") || owner.Can("instance.read")) {
		return false
	}
	actor, err := authz.LoadUserAccess(reviewer)
	if err != nil || actor == nil || !actor.Can("approval.decide") {
		return false
	}
	for _, id := range ids {
		if !rollbackTarget(authz, owner, id) || !rollbackTarget(authz, actor, id) {
			return false
		}
	}
	return true
}

// RollbackActorsAuthorized 在交付等待审批后再次核对双方的实时授权，服务端不依赖历史 HTTP 上下文。
func RollbackActorsAuthorized(authz *service.AuthzService, creator, approver uint, ids []uint) bool {
	return rollbackActorsAuthorized(authz, creator, approver, ids, nil)
}

func rollbackActorsAuthorized(authz *service.AuthzService, creator, approver uint, ids []uint, current *service.UserAccess) bool {
	if authz == nil || creator == 0 || approver == 0 || (creator == approver && !authz.CanReviewOwnRelease(approver, ids)) || len(ids) == 0 ||
		(current != nil && current.UserID != creator && current.UserID != approver) {
		return false
	}
	for _, user := range []uint{creator, approver} {
		access := current
		if access == nil || access.UserID != user {
			var err error
			access, err = authz.LoadUserAccess(user)
			if err != nil {
				return false
			}
		}
		if !rollbackPermissions(access, user == creator) {
			return false
		}
		for _, id := range ids {
			if !rollbackTarget(authz, access, id) {
				return false
			}
		}
	}
	return true
}

// 令牌能力已在认证时与角色权限求交集。检查声明未收紧，原先被裁掉的能力不随刷新恢复。
func rollbackTokenCurrent(tokens *service.UserTokenService, principal *service.UserTokenPrincipal, access *service.UserAccess) bool {
	if principal == nil {
		return true
	}
	if tokens == nil || principal.TokenID == 0 || principal.UserID != access.UserID ||
		principal.Role != access.Role || principal.AuthVersion != access.AuthVersion {
		return false
	}
	tok, err := tokens.GetByID(principal.TokenID)
	if err != nil || tok.Revoked || !time.Now().Before(tok.ExpiresAt) ||
		tok.UserID != access.UserID || tok.AuthVersion != access.AuthVersion {
		return false
	}
	var nodes, instances []uint
	var caps []string
	if tok.ScopedNodeIDs != "" && json.Unmarshal([]byte(tok.ScopedNodeIDs), &nodes) != nil ||
		tok.ScopedInstanceIDs != "" && json.Unmarshal([]byte(tok.ScopedInstanceIDs), &instances) != nil ||
		tok.Capabilities != "" && json.Unmarshal([]byte(tok.Capabilities), &caps) != nil ||
		!slices.Equal(nodes, principal.NodeIDs) || !slices.Equal(instances, principal.InstanceIDs) ||
		(len(caps) > 0) != principal.CapabilitiesRestricted {
		return false
	}
	for _, capability := range principal.Capabilities {
		if !slices.Contains(caps, capability) {
			return false
		}
	}
	return true
}

// 清单慢读、目标检查与回退单写入使用同一份可刷新的请求授权。不能覆盖为初次请求的组列表。
func rollbackWriteContext(c *gin.Context, authz *service.AuthzService, tokens *service.UserTokenService, creating, paired bool) (context.Context, func(uint) bool) {
	initial, principal := getAccess(c), middleware.GetUserTokenPrincipal(c)
	var access *service.UserAccess
	refresh := func() bool {
		access = nil
		if paired && (!jarHumanSession(c) || (creating && !canCreateArtifactLock(initial))) {
			return false
		}
		if authz == nil || !rollbackPermissions(initial, creating) || initial.UserID == 0 || initial.UserID != middleware.GetUserID(c) {
			return false
		}
		fresh, err := authz.LoadUserAccess(initial.UserID)
		if err != nil || fresh.AuthVersion != initial.AuthVersion || fresh.Role != initial.Role ||
			fresh.RoleKey != initial.RoleKey || fresh.IsPlatformAdmin != initial.IsPlatformAdmin ||
			!rollbackTokenCurrent(tokens, principal, fresh) {
			return false
		}
		middleware.NarrowAccessForUserToken(fresh, principal)
		if !rollbackPermissions(fresh, creating) || (paired && creating && !canCreateArtifactLock(fresh)) {
			return false
		}
		access = fresh
		return true
	}
	allowed := func(id uint) bool {
		return rollbackTarget(authz, access, id) && rollbackTarget(authz, initial, id)
	}
	refresh()
	ctx := gitops.WithManifestTargetAccess(c.Request.Context(), allowed)
	ctx = gitops.WithRollbackReviewer(ctx, allowed)
	ctx = gitops.WithArtifactLockRecheck(ctx, refresh)
	ctx = gitops.WithRollbackAuthorization(ctx, func(creator, approver uint, ids []uint) bool {
		if !refresh() || creator == approver && !jarHumanSession(c) {
			return false
		}
		for _, id := range ids {
			if !rollbackTarget(authz, initial, id) {
				return false
			}
		}
		if paired && (len(ids) != 1 || !JarApplicantAuthorized(authz, creator, ids[0])) {
			return false
		}
		return rollbackActorsAuthorized(authz, creator, approver, ids, access)
	})
	return ctx, allowed
}
