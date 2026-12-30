package service

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/topology"
)

var ErrTestLeaseReconcile = errors.New("TEST_LEASE_RECONCILE_REQUIRED")

// SetTestLeases 只在控制面启动时装配。未启用拓扑发布的环境继续按原有实例标签互斥。
func (s *TopologyReleaseService) SetTestLeases(leases *TestLeaseService) {
	s.testLeases = leases
	if leases == nil || s.client == nil {
		return
	}
	leases.endpoints = map[string]string{}
	for _, ns := range []string{"test", "dev"} {
		if s.AllowsNamespace(ns) {
			leases.endpoints[ns] = s.client.EndpointDigest()
		}
	}
}

// 独立小区使用稳定编号，合区后共享一个槽。公共入口永远取全区范围。
// 映射只保存互斥所需的信息，不覆盖实例标签、路由或游戏数据主键。
func publishedLeaseScopes(m topology.Manifest) map[string]string {
	zones := map[string]string{}
	for _, cluster := range m.Spec.Physical.Clusters {
		for _, region := range cluster.Regions {
			for _, zone := range region.Zones {
				zones[zone.Code] = zone.StableID
			}
		}
	}
	for _, group := range m.Spec.Virtual.RouteGroups {
		if len(group.ZoneRefs) < 2 {
			continue
		}
		for _, ref := range group.ZoneRefs {
			zones[ref] = "route:" + group.Code
		}
	}
	out := make(map[string]string, len(m.Spec.Servers))
	for _, server := range m.Spec.Servers {
		scope := zones[server.ZoneRef]
		if scope == "" || server.ServiceRole == "login" || server.Kind == "proxy" || server.LobbyClusterID != 0 || len(server.RouteGroupRefs) > 1 {
			scope = allTestZones
		}
		out[server.InstanceRef] = scope
	}
	return out
}

func (s *TestLeaseService) resolveScope(db *gorm.DB, inst model.Instance) (testScope, error) {
	scope, err := testScopeOf(inst)
	endpoint := s.endpoints[scope.namespace]
	if err != nil || endpoint == "" {
		return scope, err
	}
	var row model.TestLeaseNamespace
	if err := db.Where("namespace = ?", scope.namespace).Limit(1).Find(&row).Error; err != nil {
		return testScope{}, err
	}
	scope.pending = row.PublishingID != ""
	if row.ScopeJSON == "" {
		// 升级旧控制面不能假设以前发布的拓扑没有合区。只读与全区重新对账仍可用。
		var n int64
		if err := db.Model(&model.TopologyPublication{}).Where("namespace = ? AND endpoint_digest = ?", scope.namespace, endpoint).Count(&n).Error; err != nil {
			return testScope{}, err
		}
		scope.pending = scope.pending || n > 0
		return scope, nil
	}
	var scopes map[string]string
	if row.EndpointDigest != endpoint || json.Unmarshal([]byte(row.ScopeJSON), &scopes) != nil || len(scopes) == 0 {
		scope.pending = true
		return scope, nil
	}
	if scope.zone != allTestZones {
		scope.zone = scopes[inst.Name]
		if scope.zone == "" {
			scope.zone = allTestZones
		}
	}
	return scope, nil
}

type leaseClaimKey struct{}

// DispatchContext 仅携带服务端的在途操作，不传递持有人凭证。
func (c *TestLeaseClaim) DispatchContext(ctx context.Context) context.Context {
	if c == nil || c.action != AgentActionGitOpsTopologyApply {
		return ctx
	}
	return context.WithValue(ctx, leaseClaimKey{}, c)
}

type leaseRoutingChange struct {
	service                             *TestLeaseService
	namespace, endpoint, marker, scopes string
}

// 实际发起发布前短暂锁住数据库行，网络请求期间只保留持久化标记。
// 人工发布需等小区空闲，Agent 发布必须是已通过校验的当前全区操作。
func (s *TestLeaseService) prepareRouting(ctx context.Context, p TopologyPlan, m topology.Manifest, agent *AgentPrincipal) (*leaseRoutingChange, error) {
	if s == nil || s.endpoints[p.Namespace] == "" {
		return nil, nil
	}
	if m.Metadata.Namespace != p.Namespace || s.endpoints[p.Namespace] != p.EndpointDigest {
		return nil, ErrTestLeaseScope
	}
	data, err := json.Marshal(publishedLeaseScopes(m))
	if err != nil {
		return nil, err
	}
	op := &leaseRoutingChange{service: s, namespace: p.Namespace, endpoint: p.EndpointDigest, marker: uuid.NewString(), scopes: string(data)}
	claim, _ := ctx.Value(leaseClaimKey{}).(*TestLeaseClaim)
	err = s.change(ctx, p.Namespace, func(tx *gorm.DB, slots []model.TestZoneLease, now time.Time) error {
		var row model.TestLeaseNamespace
		if err := tx.Where("namespace = ?", p.Namespace).Take(&row).Error; err != nil {
			return err
		}
		if row.PublishingUntil != nil && row.PublishingUntil.After(now) {
			return ErrTestLeaseBusy
		}
		authorized := agent == nil
		for _, slot := range slots {
			if !activeSlot(slot, now) {
				continue
			}
			if agent == nil || claim == nil || claim.service != s || slot.Zone != allTestZones || slot.TokenID != agent.TokenID ||
				!leaseBusy(slot, now) || slot.InFlight != claim.operation || slot.LeaseID != claim.ID {
				return ErrTestLeaseBusy
			}
			authorized = true
		}
		if !authorized {
			return ErrTestLeaseRequired
		}
		return tx.Model(&row).Updates(map[string]any{"publishing_id": op.marker, "publishing_until": now.Add(2 * time.Minute)}).Error
	})
	if err != nil {
		return nil, err
	}
	return op, nil
}

// 任何无法确定远端结果的错误都保留标记。只有完整回读和本地回执同时落库才能恢复分区写入。
func (op *leaseRoutingChange) finish(tx *gorm.DB) error {
	if op == nil {
		return nil
	}
	result := tx.Model(&model.TestLeaseNamespace{}).Where("namespace = ? AND publishing_id = ?", op.namespace, op.marker).
		Updates(map[string]any{"scope_json": op.scopes, "endpoint_digest": op.endpoint, "publishing_id": "", "publishing_until": nil})
	if result.Error != nil || result.RowsAffected != 1 {
		return ErrTestLeaseReconcile
	}
	return nil
}

func (op *leaseRoutingChange) allowRetry() {
	if op == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	op.service.db.WithContext(ctx).Model(&model.TestLeaseNamespace{}).
		Where("namespace = ? AND publishing_id = ?", op.namespace, op.marker).Update("publishing_until", nil)
}
