package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

var (
	ErrTestLeaseRequired = errors.New("TEST_LEASE_REQUIRED")
	ErrTestLeaseBusy     = errors.New("TEST_LEASE_BUSY")
	ErrTestLeaseLost     = errors.New("TEST_LEASE_EXPIRED_OR_INVALID")
	ErrTestLeaseScope    = errors.New("TEST_LEASE_SCOPE_CONFLICT")
	ErrTestLeaseInput    = errors.New("TEST_LEASE_INVALID_INPUT")
)

const allTestZones = "*"

type TestLeaseService struct {
	endpoints map[string]string
	db        *gorm.DB
	now       func() time.Time
}

func NewTestLeaseService(db *gorm.DB) *TestLeaseService {
	return &TestLeaseService{db: db, now: time.Now}
}

type TestLeaseInput struct {
	ID            uint   `json:"id"`
	TTLSeconds    int    `json:"ttlSeconds,omitempty"`
	NamespaceWide bool   `json:"namespaceWide,omitempty"`
	LeaseID       string `json:"leaseId,omitempty"`
	RecoveryKey   string `json:"-"`
	Key           string `json:"-"`
}

// TestLeaseView 的 Key 仅在申请或恢复成功时返回一次，由当前会话持有。
type TestLeaseView struct {
	RemainingSeconds  int64      `json:"remainingSeconds,omitempty"`
	AdminRevokePath   string     `json:"adminRevokePath,omitempty"`
	ReconcileRequired bool       `json:"reconcileRequired,omitempty"`
	Namespace         string     `json:"namespace"`
	Zone              string     `json:"zone"`
	Occupied          bool       `json:"occupied"`
	InFlight          bool       `json:"inFlight"`
	LeaseID           string     `json:"leaseId,omitempty"`
	ExpiresAt         *time.Time `json:"expiresAt,omitempty"`
	Key               string     `json:"leaseKey,omitempty"`
}

type testScope struct {
	namespace, zone string
	pending         bool
}

func (scope testScope) overlaps(zone string) bool {
	return scope.zone == allTestZones || zone == allTestZones || scope.zone == zone
}

// 仅依据受控实例的标签和角色判定。代理和无小区的公共入口覆盖整个命名空间。
func testScopeOf(inst model.Instance) (testScope, error) {
	tags := model.ParseTags(inst.Tags)
	var env, ns, zone string
	// 兼容既有登录入口挂在首区的清单。只允许此约定扩大锁定范围。
	shared := inst.Role == model.InstanceRoleProxy || slices.Contains(tags, "lease:shared") || slices.Contains(tags, "role:login") ||
		slices.Contains(tags, "role:proxy") || slices.Contains(strings.FieldsFunc(strings.ToLower(inst.Name), func(r rune) bool { return r == '-' || r == '_' || r == '.' }), "login")
	var mixed, testing bool
	for _, tag := range tags {
		k, v, ok := strings.Cut(tag, ":")
		if !ok {
			continue
		}
		var field *string
		switch k {
		case "environment":
			field = &env
		case "namespace":
			field = &ns
		case "zone":
			field = &zone
		default:
			continue
		}
		if k != "zone" && (v == "test" || v == "dev") {
			testing = true
		}
		if (*field != "" && *field != v) || v == "" {
			mixed = true
		}
		*field = v
	}
	if !testing {
		return testScope{}, nil
	}
	if mixed || env != ns || len(zone) > 128 || zone == "*" || strings.TrimSpace(zone) != zone {
		return testScope{}, ErrTestLeaseScope
	}
	if shared || zone == "" {
		zone = allTestZones
	}
	return testScope{namespace: env, zone: zone}, nil
}

func (s *TestLeaseService) target(ctx context.Context, p *AgentPrincipal, id uint, action string) (testScope, error) {
	if p == nil || id == 0 || s == nil || s.db == nil {
		return testScope{}, ErrAgentForbidden
	}
	_, inst, err := NewAgentTokenService(s.db.WithContext(ctx)).AuthorizeInstanceAction(p, action, id)
	if err != nil {
		return testScope{}, ErrAgentForbidden
	}
	return s.resolveScope(s.db.WithContext(ctx), *inst)
}

func testLeaseDigest(key string) string {
	d := sha256.Sum256([]byte(key))
	return hex.EncodeToString(d[:])
}
func validTestKey(slot model.TestZoneLease, p *AgentPrincipal, key string) bool {
	return p != nil && p.TokenID != 0 && slot.TokenID == p.TokenID && len(key) == 64 && subtle.ConstantTimeCompare([]byte(slot.KeyHash), []byte(testLeaseDigest(key))) == 1
}
func leaseBusy(l model.TestZoneLease, now time.Time) bool {
	return l.InFlight != "" && l.BusyUntil != nil && l.BusyUntil.After(now)
}
func activeSlot(l model.TestZoneLease, now time.Time) bool {
	return !l.Released && (l.ExpiresAt.After(now) || leaseBusy(l, now))
}

func leaseEvent(tx *gorm.DB, slot model.TestZoneLease, p *AgentPrincipal, action string) error {
	return tx.Create(&model.TestLeaseEvent{Namespace: slot.Namespace, Zone: slot.Zone, LeaseID: slot.LeaseID, Action: action, ActorID: p.ActAsUserID, TokenID: p.TokenID}).Error
}

// 同一命名空间先锁同一行，避免两个进程同时成功认领空范围。锁内只操作本地数据库。
func (s *TestLeaseService) change(ctx context.Context, ns string, do func(*gorm.DB, []model.TestZoneLease, time.Time) error) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row := model.TestLeaseNamespace{Namespace: ns}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("namespace = ?", ns).Take(&row).Error; err != nil {
			return err
		}
		var slots []model.TestZoneLease
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("namespace = ?", ns).Order("zone").Find(&slots).Error; err != nil {
			return err
		}
		return do(tx, slots, s.now().UTC())
	})
}

func leaseView(scope testScope, slots []model.TestZoneLease, now time.Time) TestLeaseView {
	v := TestLeaseView{Namespace: scope.namespace, Zone: scope.zone, ReconcileRequired: scope.pending}
	for _, l := range slots {
		if !activeSlot(l, now) || !scope.overlaps(l.Zone) {
			continue
		}
		until := l.ExpiresAt
		if leaseBusy(l, now) && l.BusyUntil.After(until) {
			until = *l.BusyUntil
		}
		// 状态同时覆盖多个区时，按最后一个可能释放的范围估算等待时间。
		seconds := int64((until.Sub(now) + time.Second - 1) / time.Second)
		v.RemainingSeconds = max(v.RemainingSeconds, seconds)
		v.Occupied = true
		v.InFlight = v.InFlight || leaseBusy(l, now)
		if v.ExpiresAt == nil || l.ExpiresAt.After(*v.ExpiresAt) {
			at := l.ExpiresAt
			v.ExpiresAt = &at
			v.LeaseID = l.LeaseID
			v.AdminRevokePath = "/api/v1/gitops/test-leases/" + l.LeaseID + "/revoke"
		}
	}
	return v
}

// 显式申请全区时，单个实例的权限不能扩展到其他区。只读取归属和授权所需的列。
func authorizeLeaseNamespace(db *gorm.DB, p *AgentPrincipal, ns, action string) error {
	var instances []model.Instance
	if err := db.Select("id", "node_id", "tags", "role", "name").Find(&instances).Error; err != nil {
		return err
	}
	for _, inst := range instances {
		scope, err := testScopeOf(inst)
		if err != nil || scope.namespace != ns {
			continue
		}
		target := AgentTrustedTarget{ResourceType: AgentResourceInstance, InstanceID: inst.ID, NodeID: inst.NodeID}
		if _, err := Authorize(p, AgentActionTestLeaseStatus, target); err != nil {
			return ErrAgentForbidden
		}
		if _, err := Authorize(p, action, target); err != nil {
			return ErrAgentForbidden
		}
	}
	return nil
}

func (s *TestLeaseService) Manage(ctx context.Context, p *AgentPrincipal, op string, in TestLeaseInput) (out TestLeaseView, err error) {
	if p == nil || p.TokenID == 0 || p.PolicyVersion != AgentPolicyVersionV2 {
		return out, ErrAgentForbidden
	}
	var scope testScope
	if op == "recover" && s != nil && s.db != nil {
		defer func() {
			if err != nil {
				err = s.auditLeaseDenial(ctx, scope, in.LeaseID, p, "recover_denied", err)
			}
		}()
	}
	scope, err = s.target(ctx, p, in.ID, AgentActionTestLeaseStatus)
	if err != nil {
		return out, err
	}
	if scope.namespace == "" {
		return out, ErrTestLeaseScope
	}
	source := scope
	if in.NamespaceWide {
		scope.zone = allTestZones
	}
	if op == "status" {
		if in.NamespaceWide {
			if err := authorizeLeaseNamespace(s.db.WithContext(ctx), p, scope.namespace, AgentActionTestLeaseStatus); err != nil {
				return out, err
			}
		}
		var slots []model.TestZoneLease
		if err := s.db.WithContext(ctx).Where("namespace = ?", scope.namespace).Find(&slots).Error; err != nil {
			return out, err
		}
		return leaseView(scope, slots, s.now().UTC()), nil
	}
	if op != "acquire" && op != "release" && op != "renew" && op != "recover" {
		return out, ErrTestLeaseInput
	}
	action := "agent.test_lease_" + op
	if _, err = s.target(ctx, p, in.ID, action); err != nil {
		return out, err
	}
	if op == "recover" {
		if in.Key != "" || in.TTLSeconds != 0 || !validLeaseID(in.LeaseID) {
			return out, ErrTestLeaseInput
		}
	} else if in.LeaseID != "" {
		return out, ErrTestLeaseInput
	}
	if in.RecoveryKey != "" && (op != "acquire" && op != "recover" || !validRecoveryKey(in.RecoveryKey)) {
		return out, ErrTestLeaseInput
	}
	if in.TTLSeconds == 0 {
		in.TTLSeconds = 1800
	}
	if in.TTLSeconds < 60 || in.TTLSeconds > 7200 {
		return out, ErrTestLeaseInput
	}
	if op == "acquire" && in.Key != "" {
		return out, ErrTestLeaseInput
	}
	err = s.change(ctx, scope.namespace, func(tx *gorm.DB, slots []model.TestZoneLease, now time.Time) error {
		if err := s.checkLockedScope(tx, p, action, in.ID, source); err != nil {
			return err
		}
		if in.NamespaceWide && op != "release" {
			if err := authorizeLeaseNamespace(tx, p, scope.namespace, action); err != nil {
				return err
			}
		}
		if (op == "acquire" || op == "recover") && scope.pending && scope.zone != allTestZones {
			return ErrTestLeaseReconcile
		}
		var current model.TestZoneLease
		for _, slot := range slots {
			if slot.Zone == scope.zone {
				current = slot
			}
			if op == "acquire" && activeSlot(slot, now) && scope.overlaps(slot.Zone) {
				return ErrTestLeaseBusy
			}
		}
		expires := now.Add(time.Duration(in.TTLSeconds) * time.Second)
		if op == "recover" {
			if err := s.checkRecovery(tx, current, p, in, source, now); err != nil {
				return err
			}
			// 重新校验权限时可能等待令牌行锁，不能在等待期间过期后再换发。
			now = s.now().UTC()
			if !current.ExpiresAt.After(now) {
				return ErrTestLeaseLost
			}
			expires = current.ExpiresAt
			if err := leaseEvent(tx, current, p, "recover_from"); err != nil {
				return err
			}
		}
		if op == "acquire" || op == "recover" {
			raw := make([]byte, 32)
			if _, err := rand.Read(raw); err != nil {
				return err
			}
			key := hex.EncodeToString(raw)
			if op == "acquire" && current.ID != 0 && !current.Released {
				if err := leaseEvent(tx, current, &AgentPrincipal{TokenID: current.TokenID}, "expire"); err != nil {
					return err
				}
			}
			current = model.TestZoneLease{ID: current.ID, LeaseID: uuid.NewString(), Namespace: scope.namespace, Zone: scope.zone, KeyHash: testLeaseDigest(key), TokenID: p.TokenID, ExpiresAt: expires}
			if op == "acquire" && in.RecoveryKey != "" {
				current.RecoveryHash = recoveryDigest(current.LeaseID, p, in)
			}
			out.Key = key
		} else {
			if !activeSlot(current, now) || !current.ExpiresAt.After(now) || !validTestKey(current, p, in.Key) {
				return ErrTestLeaseLost
			}
			if op == "release" {
				if leaseBusy(current, now) {
					return ErrTestLeaseBusy
				}
				current.Released = true
				current.KeyHash = ""
				current.RecoveryHash = ""
			} else {
				current.ExpiresAt = expires
			}
		}
		if err := tx.Save(&current).Error; err != nil {
			return err
		}
		if err := leaseEvent(tx, current, p, op); err != nil {
			return err
		}
		key := out.Key
		out = leaseView(scope, []model.TestZoneLease{current}, now)
		out.Key = key
		return nil
	})
	if err != nil {
		return TestLeaseView{}, err
	}
	return out, nil
}

// TestLeaseClaim 锁定一次派发，避免恰在执行期间释放或换手。数据库事务在派发前即结束。
type TestLeaseClaim struct {
	service   *TestLeaseService
	ID        string
	operation string
	targets   []uint
	action    string
	stop      context.CancelFunc
}

func (c *TestLeaseClaim) Done() {
	if c == nil {
		return
	}
	c.stop()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c.service.db.WithContext(ctx).Model(&model.TestZoneLease{}).Where("lease_id = ? AND in_flight = ?", c.ID, c.operation).Update("in_flight", "")
}

func (s *TestLeaseService) Begin(ctx context.Context, p *AgentPrincipal, action string, ids []uint, key string) (*TestLeaseClaim, error) {
	return s.claim(ctx, p, action, ids, key, "")
}

func (s *TestLeaseService) claim(ctx context.Context, p *AgentPrincipal, action string, ids []uint, key, approvedID string) (*TestLeaseClaim, error) {
	if len(ids) == 0 {
		return nil, ErrTestLeaseInput
	}
	var scopes []testScope
	var ns string
	for _, id := range ids {
		scope, err := s.target(ctx, p, id, action)
		if err != nil {
			return nil, err
		}
		if len(scopes) > 0 && ns != scope.namespace {
			return nil, ErrTestLeaseScope
		}
		if scope.pending && action != AgentActionGitOpsTopologyApply {
			return nil, ErrTestLeaseReconcile
		}
		ns = scope.namespace
		scopes = append(scopes, scope)
	}
	if action == AgentActionGitOpsTopologyApply && ns == "" {
		return nil, ErrTestLeaseScope
	}
	if ns == "" {
		if approvedID != "" {
			return nil, ErrTestLeaseLost
		}
		return nil, nil
	}
	if key == "" && approvedID == "" {
		return nil, ErrTestLeaseRequired
	}
	if p.TokenID == 0 {
		return nil, ErrAgentForbidden
	}
	claim := &TestLeaseClaim{service: s, operation: uuid.NewString(), action: action, targets: slices.Clone(ids)}
	err := s.change(ctx, ns, func(tx *gorm.DB, slots []model.TestZoneLease, now time.Time) error {
		for i, id := range ids {
			if err := s.checkLockedScope(tx, p, action, id, scopes[i]); err != nil {
				return err
			}
		}
		for _, slot := range slots {
			if slot.TokenID != p.TokenID || slot.Released || !slot.ExpiresAt.After(now) {
				continue
			}
			if approvedID != "" {
				if slot.LeaseID != approvedID {
					continue
				}
			} else if !validTestKey(slot, p, key) {
				continue
			}
			if action == AgentActionGitOpsTopologyApply && slot.Zone != allTestZones {
				return ErrTestLeaseScope
			}
			for _, sc := range scopes {
				if slot.Zone != allTestZones && slot.Zone != sc.zone {
					return ErrTestLeaseScope
				}
			}
			if leaseBusy(slot, now) {
				return ErrTestLeaseBusy
			}
			claim.ID = slot.LeaseID
			if err := tx.Model(&slot).Updates(map[string]any{"in_flight": claim.operation, "busy_until": now.Add(10 * time.Minute)}).Error; err != nil {
				return err
			}
			return leaseEvent(tx, slot, p, "dispatch."+strings.TrimPrefix(action, "agent."))
		}
		return ErrTestLeaseLost
	})
	if err != nil {
		return nil, err
	}
	// 长上传保持互斥。进程异常退出后不再续期，等待宽限期结束自动回收。
	ctxBusy, cancel := context.WithCancel(context.Background())
	claim.stop = cancel
	go claim.keepBusy(ctxBusy)
	return claim, nil
}

func (c *TestLeaseClaim) keepBusy(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tx := c.service.db.WithContext(ctx).Model(&model.TestZoneLease{}).
				Where("lease_id = ? AND in_flight = ?", c.ID, c.operation).
				Update("busy_until", c.service.now().UTC().Add(10*time.Minute))
			if tx.Error == nil && tx.RowsAffected == 0 {
				return
			}
		}
	}
}

func TestLeaseMessage(err error) string {
	for _, kind := range []error{ErrTestLeaseReconcile, ErrTestLeaseRequired, ErrTestLeaseBusy, ErrTestLeaseLost, ErrTestLeaseScope, ErrTestLeaseInput, ErrAgentForbidden} {
		if errors.Is(err, kind) {
			if errors.Is(kind, ErrAgentForbidden) {
				return "FORBIDDEN"
			}
			return kind.Error()
		}
	}
	return "TEST_LEASE_UNAVAILABLE"
}

func (s *TestLeaseService) Revoke(ctx context.Context, actor uint, ns, id string) error {
	if actor == 0 || (ns != "test" && ns != "dev") || id == "" {
		return ErrTestLeaseInput
	}
	p := &AgentPrincipal{ActAsUserID: actor}
	scope := testScope{namespace: ns}
	err := s.change(ctx, ns, func(tx *gorm.DB, slots []model.TestZoneLease, now time.Time) error {
		for _, slot := range slots {
			if slot.LeaseID != id || !activeSlot(slot, now) {
				continue
			}
			scope.zone = slot.Zone
			if leaseBusy(slot, now) {
				return ErrTestLeaseBusy
			}
			if err := tx.Model(&slot).Updates(map[string]any{"released": true, "key_hash": "", "recovery_hash": ""}).Error; err != nil {
				return err
			}
			return leaseEvent(tx, slot, p, "revoke")
		}
		return ErrTestLeaseLost
	})
	if err != nil {
		return s.auditLeaseDenial(ctx, scope, id, p, "revoke_denied", err)
	}
	return nil
}

// 进程等待命名空间锁时，目标可能已被移动。只信任事务内重新授权后的记录。
func (s *TestLeaseService) checkLockedScope(tx *gorm.DB, p *AgentPrincipal, action string, id uint, want testScope) error {
	var inst model.Instance
	if tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&inst, id).Error != nil {
		return ErrAgentForbidden
	}
	if _, err := Authorize(p, action, AgentTrustedTarget{ResourceType: AgentResourceInstance, InstanceID: inst.ID, NodeID: inst.NodeID}); err != nil {
		return ErrAgentForbidden
	}
	if actual, err := s.resolveScope(tx, inst); err != nil || actual != want {
		return ErrTestLeaseScope
	}
	return nil
}

// CheckLeaseUpdate 允许一般标签编辑，禁止 Agent 自行删除、缩小或切换租约身份。
func (s *TestLeaseService) CheckLeaseUpdate(ctx context.Context, p *AgentPrincipal, action string, id uint, fields UpdateInstanceFields) error {
	_, inst, err := NewAgentTokenService(s.db.WithContext(ctx)).AuthorizeInstanceAction(p, action, id)
	if err != nil {
		return ErrAgentForbidden
	}
	oldName := inst.Name
	before, err := testScopeOf(*inst)
	if err != nil {
		return err
	}
	if fields.Name != nil {
		inst.Name = *fields.Name
	}
	if fields.Role != nil {
		inst.Role = *fields.Role
	}
	if fields.Tags != nil {
		raw, err := json.Marshal(model.NormalizeTags(*fields.Tags))
		if err != nil {
			return ErrTestLeaseInput
		}
		inst.Tags = string(raw)
	}
	if s.endpoints[before.namespace] != "" && oldName != inst.Name {
		return ErrTestLeaseScope
	}
	if next, err := testScopeOf(*inst); err != nil || next != before {
		return ErrTestLeaseScope
	}
	return nil
}

// CheckDrain 节点排空不能表达多个实例的凭证。受保护节点请改为逐区批量操作。
func (s *TestLeaseService) CheckDrain(ctx context.Context, p *AgentPrincipal, id uint) error {
	if _, err := NewAgentTokenService(s.db).AuthorizeNodeAction(p, AgentActionNodeDrain, id); err != nil {
		return ErrAgentForbidden
	}
	var insts []model.Instance
	if err := s.db.WithContext(ctx).Where("node_id = ?", id).Find(&insts).Error; err != nil {
		return err
	}
	for _, inst := range insts {
		if sc, err := testScopeOf(inst); err != nil || sc.namespace != "" {
			return ErrTestLeaseScope
		}
	}
	return nil
}

func (s *TestLeaseService) Active(ctx context.Context) ([]TestLeaseView, error) {
	var slots []model.TestZoneLease
	if err := s.db.WithContext(ctx).Where("namespace IN ?", []string{"dev", "test"}).Order("namespace, zone").Find(&slots).Error; err != nil {
		return nil, err
	}
	out := make([]TestLeaseView, 0, len(slots))
	now := s.now().UTC()
	for _, l := range slots {
		if activeSlot(l, now) {
			out = append(out, leaseView(testScope{namespace: l.Namespace, zone: l.Zone}, []model.TestZoneLease{l}, now))
		}
	}
	return out, nil
}

func (s *TestLeaseService) BeginUpload(ctx context.Context, c *AgentTransferClaims, key string) (*TestLeaseClaim, error) {
	p, err := NewAgentTokenService(s.db.WithContext(ctx)).PrincipalByID(c.TokenID)
	if err != nil {
		return nil, ErrAgentForbidden
	}
	return s.Begin(ctx, p, AgentActionFileIssueTransferTicket, []uint{c.InstanceID}, key)
}

func (s *TestLeaseService) BeginTopology(ctx context.Context, p *AgentPrincipal, manifestID uint, ns, key string) (*TestLeaseClaim, error) {
	if ns != "test" && ns != "dev" {
		return nil, ErrTestLeaseScope
	}
	var ids []uint
	if err := s.db.WithContext(ctx).Model(&model.ReleaseManifestTargetSnapshot{}).Where("manifest_id = ?", manifestID).Pluck("target_id", &ids).Error; err != nil || len(ids) == 0 {
		return nil, ErrAgentForbidden
	}
	first, err := s.target(ctx, p, ids[0], AgentActionGitOpsTopologyApply)
	if err != nil || first.namespace != ns {
		return nil, ErrAgentForbidden
	}
	return s.Begin(ctx, p, AgentActionGitOpsTopologyApply, ids, key)
}

// TestLeaseReference 只接受服务端派生的非秘密编号和目标，用于审批执行阶段重验。
const TestLeaseReference = "_testLease"

type approvalLease struct {
	ID      string `json:"id"`
	Action  string `json:"action"`
	Targets []uint `json:"targets"`
}

func (c *TestLeaseClaim) BindApproval(payload map[string]any) map[string]any {
	if c == nil {
		return payload
	}
	out := maps.Clone(payload)
	// 使用 map 保持与冻结参数从 JSON 读回后相同的字段顺序。
	out[TestLeaseReference] = map[string]any{"id": c.ID, "action": c.action, "targets": slices.Clone(c.targets)}
	return out
}

func (s *TestLeaseService) beginApproved(ctx context.Context, t *model.ApprovalTicket, payload map[string]any) (*TestLeaseClaim, error) {
	raw, present := payload[TestLeaseReference]
	if !present {
		if s != nil && t.ApplicantKind == model.ApprovalApplicantAgent {
			return nil, s.checkUnboundApproval(ctx, t, payload)
		}
		return nil, nil
	}
	if s == nil || t.ApplicantKind != model.ApprovalApplicantAgent {
		return nil, ErrTestLeaseLost
	}
	b, err := json.Marshal(raw)
	var ref approvalLease
	if err != nil || json.Unmarshal(b, &ref) != nil || ref.ID == "" || ref.Action != "agent."+t.Action || len(ref.Targets) == 0 {
		return nil, ErrTestLeaseLost
	}
	tokenID, err := strconv.ParseUint(t.TokenID, 10, 64)
	if err != nil || tokenID == 0 {
		return nil, ErrTestLeaseLost
	}
	p, err := NewAgentTokenService(s.db.WithContext(ctx)).PrincipalByID(uint(tokenID))
	if err != nil {
		return nil, ErrTestLeaseLost
	}
	return s.claim(ctx, p, ref.Action, ref.Targets, "", ref.ID)
}

// 升级前提交的审批或出票后新纳管的实例，不能凭旧单跳过占用检查。
func (s *TestLeaseService) checkUnboundApproval(ctx context.Context, t *model.ApprovalTicket, payload map[string]any) error {
	if t.Action == "file_issue_transfer_ticket" && payload["direction"] == AgentTransferDirectionDownload {
		return nil
	}
	if t.Action != "node_drain" && t.TargetType != AgentResourceInstance {
		return nil
	}
	id, err := strconv.ParseUint(t.TargetID, 10, 64)
	if err != nil || id == 0 {
		return ErrTestLeaseInput
	}
	q := s.db.WithContext(ctx)
	if t.Action == "node_drain" {
		q = q.Where("node_id = ?", id)
	} else {
		ids := []uint{uint(id)}
		if t.Action == "instance_batch" {
			b, err := json.Marshal(payload["ids"])
			if err != nil || json.Unmarshal(b, &ids) != nil || len(ids) == 0 {
				return ErrTestLeaseInput
			}
		}
		q = q.Where("id IN ?", ids)
	}
	var instances []model.Instance
	if err := q.Find(&instances).Error; err != nil {
		return err
	}
	for _, inst := range instances {
		if sc, err := testScopeOf(inst); err != nil || sc.namespace != "" {
			return ErrTestLeaseRequired
		}
	}
	return nil
}
