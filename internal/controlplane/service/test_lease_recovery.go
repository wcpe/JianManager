package service

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// TestLeaseRecoveryHeader 由任务私有的客户端注入，不能作为模型工具参数传递。
const TestLeaseRecoveryHeader = "X-JM-Test-Lease-Recovery"

func validLeaseID(id string) bool {
	u, err := uuid.Parse(id)
	return err == nil && u.String() == id
}

func validRecoveryKey(key string) bool {
	if len(key) != 64 {
		return false
	}
	raw, err := hex.DecodeString(key)
	return err == nil && hex.EncodeToString(raw) == key
}

// 将一次性凭证绑定到原申请。共享令牌、同区其他实例和公开编号都不能替代任务凭证。
func recoveryDigest(id string, p *AgentPrincipal, in TestLeaseInput) string {
	return testLeaseDigest(fmt.Sprintf("%s:%d:%d:%t:%s", id, p.ActAsUserID, in.ID, in.NamespaceWide, in.RecoveryKey))
}

func (s *TestLeaseService) checkRecovery(tx *gorm.DB, slot model.TestZoneLease, p *AgentPrincipal, in TestLeaseInput, source testScope, now time.Time) error {
	if slot.Released || slot.LeaseID != in.LeaseID || slot.TokenID != p.TokenID || !slot.ExpiresAt.After(now) ||
		in.RecoveryKey == "" || subtle.ConstantTimeCompare([]byte(slot.RecoveryHash), []byte(recoveryDigest(in.LeaseID, p, in))) != 1 {
		return ErrTestLeaseLost
	}
	if leaseBusy(slot, now) {
		return ErrTestLeaseBusy
	}

	// 申请后乃至等待范围锁期间，令牌可能已被撤销或收窄。保留入口校验并重新读取当前授权。
	fresh, err := NewAgentTokenService(tx.Clauses(clause.Locking{Strength: "UPDATE"})).PrincipalByID(p.TokenID)
	if err != nil || fresh.PolicyVersion != AgentPolicyVersionV2 || fresh.ActAsUserID != p.ActAsUserID {
		return ErrAgentForbidden
	}
	for _, action := range []string{AgentActionTestLeaseStatus, AgentActionTestLeaseRecover} {
		if err := s.checkLockedScope(tx, fresh, action, in.ID, source); err != nil {
			return err
		}
	}
	if in.NamespaceWide {
		return authorizeLeaseNamespace(tx, fresh, source.namespace, AgentActionTestLeaseRecover)
	}
	return nil
}

// 失败的状态变更已经回滚。单独保存拒绝记录，禁止把调用方任意文本写入审计。
func (s *TestLeaseService) auditLeaseDenial(ctx context.Context, scope testScope, id string, p *AgentPrincipal, action string, cause error) error {
	if !validLeaseID(id) {
		id = ""
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	slot := model.TestZoneLease{Namespace: scope.namespace, Zone: scope.zone, LeaseID: id}
	if err := leaseEvent(s.db.WithContext(ctx), slot, p, action); err != nil {
		return err
	}
	return cause
}
