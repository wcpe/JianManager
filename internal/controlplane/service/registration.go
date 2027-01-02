package service

import (
	"errors"
	"fmt"
	"regexp"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// 注册关系相关错误。
var (
	ErrProxyNotFound        = errors.New("代理实例不存在")
	ErrBackendNotFound      = errors.New("后端实例不存在")
	ErrNotAProxy            = errors.New("目标实例不是代理")
	ErrNotABackend          = errors.New("目标实例不是后端")
	ErrAliasConflict        = errors.New("该代理内别名已占用")
	ErrAlreadyRegistered    = errors.New("该后端已注册进此代理")
	ErrRegistrationNotFound = errors.New("注册关系不存在")
	ErrInvalidAlias         = errors.New("别名非法：需匹配 [a-z0-9_-]{1,64}")
)

// aliasRe 校验代理内 server 别名（BungeeCord/Velocity 约定）。
var aliasRe = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)

// RegistrationSyncer 在注册关系变更后把它落到代理的实际配置（写 servers{}/priorities/forced-host
// 与 Velocity secret 下发）。只维护关系数据，syncer 为 nil注入真正实现。
type RegistrationSyncer interface {
	SyncProxy(proxyID uint) error
}

// RegistrationService 管理 proxy↔backend 的 M:N 注册关系。
type RegistrationService struct {
	db     *gorm.DB
	syncer RegistrationSyncer
}

// NewRegistrationService 创建注册服务。
func NewRegistrationService(db *gorm.DB) *RegistrationService {
	return &RegistrationService{db: db}
}

// SetSyncer 注入注册同步器（写代理配置）。在下保持 nil。
func (s *RegistrationService) SetSyncer(syncer RegistrationSyncer) {
	s.syncer = syncer
}

// BackendBrief 注册列表里附带的后端实例概要。
type BackendBrief struct {
	ID         uint                 `json:"id"`
	Name       string               `json:"name"`
	Role       model.InstanceRole   `json:"role"`
	NodeID     uint                 `json:"nodeId"`
	ServerPort int                  `json:"serverPort"`
	Status     model.InstanceStatus `json:"status"`
}

// RegistrationView 注册关系 + 后端概要（列表展示用）。
type RegistrationView struct {
	model.ServerRegistration
	Backend *BackendBrief `json:"backend,omitempty"`
}

// CreateRegistrationRequest 将后端注册进代理的请求。
type CreateRegistrationRequest struct {
	BackendID  uint   `json:"backendId" binding:"required"`
	Alias      string `json:"alias"`
	Priority   *int   `json:"priority"`
	ForcedHost string `json:"forcedHost"`
	Restricted *bool  `json:"restricted"`
	Enabled    *bool  `json:"enabled"`
}

// UpdateRegistrationRequest 更新注册的可选字段。
type UpdateRegistrationRequest struct {
	Alias      *string `json:"alias"`
	Priority   *int    `json:"priority"`
	ForcedHost *string `json:"forcedHost"`
	Restricted *bool   `json:"restricted"`
	Enabled    *bool   `json:"enabled"`
}

// ProxyTopology 单个代理及其注册关系（拓扑聚合单元）。
// 字段与 model.Instance 概要（proxy 侧）+ registrations（与 GET /proxies/:id/registrations 同构）对齐。
type ProxyTopology struct {
	ID            uint                 `json:"id"`
	Name          string               `json:"name"`
	Status        model.InstanceStatus `json:"status"`
	ServerPort    int                  `json:"serverPort"`
	NodeID        uint                 `json:"nodeId"`
	Registrations []RegistrationView   `json:"registrations"`
}

// Topology 一次组装全量群组拓扑：所有 role=proxy 实例 + 各自注册（含后端概要）。
// service 层固定次数 IN 查询，无 per-proxy/per-registration 循环单查：
//  1. 一次取全部 proxy 概要；
//  2. 一次按 proxy_id IN 取全量注册（排序与 List 一致 priority asc, id asc）；
//  3. 一次按 distinct backendId IN 取后端概要（替代 per-registration backendBrief）。
//
// 同构性：每个 proxy 的 registrations 与对其单发 List(proxyID) 逐字段一致；
// 后端实例已删时 backend 为 nil（与 backendBrief 查不到返 nil 一致）。
// 第二返回值 existing 为「本次拓扑涉及的全部实例 ID 集合」（proxy + 有效 backend），
// 供上层（拓扑 handler）裁剪 network 成员归属中的悬空成员。
func (s *RegistrationService) Topology() ([]ProxyTopology, map[uint]bool, error) {
	// 1. 全部 proxy 概要（保序 id asc）。
	var proxies []model.Instance
	if err := s.db.Where("role = ?", model.InstanceRoleProxy).Order("id asc").Find(&proxies).Error; err != nil {
		return nil, nil, fmt.Errorf("查询代理实例失败: %w", err)
	}
	existing := make(map[uint]bool, len(proxies))
	proxyIDs := make([]uint, 0, len(proxies))
	for _, p := range proxies {
		existing[p.ID] = true
		proxyIDs = append(proxyIDs, p.ID)
	}

	// 2. 一次取全量注册（按 proxy_id IN），排序与 List 一致。
	var regs []model.ServerRegistration
	if len(proxyIDs) > 0 {
		if err := s.db.Where("proxy_id IN ?", proxyIDs).Order("priority asc, id asc").Find(&regs).Error; err != nil {
			return nil, nil, fmt.Errorf("查询注册关系失败: %w", err)
		}
	}

	// 3. 一次取后端概要（distinct backendId IN）。
	backendIDSet := make(map[uint]struct{})
	for _, r := range regs {
		backendIDSet[r.BackendID] = struct{}{}
	}
	backendIDs := make([]uint, 0, len(backendIDSet))
	for id := range backendIDSet {
		backendIDs = append(backendIDs, id)
	}
	briefs := make(map[uint]*BackendBrief, len(backendIDs))
	if len(backendIDs) > 0 {
		var insts []model.Instance
		if err := s.db.Where("id IN ?", backendIDs).Find(&insts).Error; err != nil {
			return nil, nil, fmt.Errorf("查询后端概要失败: %w", err)
		}
		for i := range insts {
			inst := insts[i]
			existing[inst.ID] = true
			briefs[inst.ID] = &BackendBrief{
				ID:         inst.ID,
				Name:       inst.Name,
				Role:       inst.Role,
				NodeID:     inst.NodeID,
				ServerPort: inst.ServerPort,
				Status:     inst.Status,
			}
		}
	}

	// 4. 内存组装（regs 已全局按 priority/id 排序，按 proxy 分桶保持局部有序）。
	byProxy := make(map[uint][]RegistrationView, len(proxies))
	for _, r := range regs {
		byProxy[r.ProxyID] = append(byProxy[r.ProxyID], RegistrationView{ServerRegistration: r, Backend: briefs[r.BackendID]})
	}
	out := make([]ProxyTopology, 0, len(proxies))
	for _, p := range proxies {
		views := byProxy[p.ID]
		if views == nil {
			views = []RegistrationView{}
		}
		out = append(out, ProxyTopology{
			ID:            p.ID,
			Name:          p.Name,
			Status:        p.Status,
			ServerPort:    p.ServerPort,
			NodeID:        p.NodeID,
			Registrations: views,
		})
	}
	return out, existing, nil
}

// List 列出某代理的注册关系（按 priority 升序），附后端概要。
func (s *RegistrationService) List(proxyID uint) ([]RegistrationView, error) {
	if _, err := s.requireProxy(proxyID); err != nil {
		return nil, err
	}
	var regs []model.ServerRegistration
	if err := s.db.Where("proxy_id = ?", proxyID).Order("priority asc, id asc").Find(&regs).Error; err != nil {
		return nil, fmt.Errorf("查询注册关系失败: %w", err)
	}
	views := make([]RegistrationView, 0, len(regs))
	for _, r := range regs {
		views = append(views, RegistrationView{ServerRegistration: r, Backend: s.backendBrief(r.BackendID)})
	}
	return views, nil
}

// Create 把后端注册进代理。alias 缺省时取后端名 slug；priority 缺省追加到末尾。
// 落库后若已注入 syncer，同步写代理配置；同步失败返回 view + 包装错误（关系已持久化）。
func (s *RegistrationService) Create(proxyID uint, req CreateRegistrationRequest) (*RegistrationView, error) {
	return s.create(proxyID, req, true)
}

// 搭建时先收齐注册关系，避免每插入一条就对尚未生成的配置做一次同步。
func (s *RegistrationService) create(proxyID uint, req CreateRegistrationRequest, syncNow bool) (*RegistrationView, error) {
	if _, err := s.requireProxy(proxyID); err != nil {
		return nil, err
	}
	if opHold(s.db, proxyID) || opHold(s.db, req.BackendID) {
		return nil, ErrDeskBlocked
	}
	backend, err := s.requireBackend(req.BackendID)
	if err != nil {
		return nil, err
	}

	alias := req.Alias
	if alias == "" {
		alias = slugify(backend.Name)
	}
	if !aliasRe.MatchString(alias) {
		return nil, ErrInvalidAlias
	}

	// 同一代理内别名唯一、同一后端不重复注册。
	var conflict int64
	s.db.Model(&model.ServerRegistration{}).Where("proxy_id = ? AND alias = ?", proxyID, alias).Count(&conflict)
	if conflict > 0 {
		return nil, ErrAliasConflict
	}
	var dup int64
	s.db.Model(&model.ServerRegistration{}).Where("proxy_id = ? AND backend_id = ?", proxyID, req.BackendID).Count(&dup)
	if dup > 0 {
		return nil, ErrAlreadyRegistered
	}

	priority := 0
	if req.Priority != nil {
		priority = *req.Priority
	} else {
		var existing int64
		s.db.Model(&model.ServerRegistration{}).Where("proxy_id = ?", proxyID).Count(&existing)
		priority = int(existing)
	}
	reg := model.ServerRegistration{
		ProxyID:    proxyID,
		BackendID:  req.BackendID,
		Alias:      alias,
		Priority:   priority,
		ForcedHost: req.ForcedHost,
		Restricted: boolOr(req.Restricted, false),
		Enabled:    boolOr(req.Enabled, true),
	}
	if err := s.db.Create(&reg).Error; err != nil {
		return nil, fmt.Errorf("创建注册关系失败: %w", err)
	}

	view := &RegistrationView{ServerRegistration: reg, Backend: s.backendBrief(reg.BackendID)}
	if !syncNow {
		return view, nil
	}
	if err := s.sync(proxyID); err != nil {
		return view, fmt.Errorf("注册已保存但同步到代理配置失败: %w", err)
	}
	return view, nil
}

// Update 更新注册关系。alias 变更时校验唯一。
func (s *RegistrationService) Update(proxyID, rid uint, req UpdateRegistrationRequest) (*RegistrationView, error) {
	reg, err := s.getRegistration(proxyID, rid)
	if err != nil {
		return nil, err
	}

	if opHold(s.db, proxyID) || opHold(s.db, reg.BackendID) {
		return nil, ErrDeskBlocked
	}
	if req.Alias != nil {
		alias := *req.Alias
		if !aliasRe.MatchString(alias) {
			return nil, ErrInvalidAlias
		}
		if alias != reg.Alias {
			var conflict int64
			s.db.Model(&model.ServerRegistration{}).Where("proxy_id = ? AND alias = ? AND id <> ?", proxyID, alias, rid).Count(&conflict)
			if conflict > 0 {
				return nil, ErrAliasConflict
			}
		}
		reg.Alias = alias
	}
	if req.Priority != nil {
		reg.Priority = *req.Priority
	}
	if req.ForcedHost != nil {
		reg.ForcedHost = *req.ForcedHost
	}
	if req.Restricted != nil {
		reg.Restricted = *req.Restricted
	}
	if req.Enabled != nil {
		reg.Enabled = *req.Enabled
	}
	if err := s.db.Save(reg).Error; err != nil {
		return nil, fmt.Errorf("更新注册关系失败: %w", err)
	}

	view := &RegistrationView{ServerRegistration: *reg, Backend: s.backendBrief(reg.BackendID)}
	if err := s.sync(proxyID); err != nil {
		return view, fmt.Errorf("注册已更新但同步到代理配置失败: %w", err)
	}
	return view, nil
}

// Delete 删除注册关系并同步代理配置。
func (s *RegistrationService) Delete(proxyID, rid uint) error {
	reg, err := s.getRegistration(proxyID, rid)
	if err != nil {
		return err
	}
	if opHold(s.db, proxyID) || opHold(s.db, reg.BackendID) {
		return ErrDeskBlocked
	}
	if err := s.db.Delete(&model.ServerRegistration{}, reg.ID).Error; err != nil {
		return fmt.Errorf("删除注册关系失败: %w", err)
	}
	if err := s.sync(proxyID); err != nil {
		return fmt.Errorf("注册已删除但同步到代理配置失败: %w", err)
	}
	return nil
}

// ListByBackend 返回某后端注册进的所有代理 ID（供 Velocity secret 一致性校验/下发复用）。
func (s *RegistrationService) ListByBackend(backendID uint) ([]model.ServerRegistration, error) {
	var regs []model.ServerRegistration
	if err := s.db.Where("backend_id = ?", backendID).Find(&regs).Error; err != nil {
		return nil, fmt.Errorf("查询后端注册失败: %w", err)
	}
	return regs, nil
}

func (s *RegistrationService) requireProxy(id uint) (*model.Instance, error) {
	var inst model.Instance
	if err := s.db.First(&inst, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrProxyNotFound
		}
		return nil, fmt.Errorf("查询代理实例失败: %w", err)
	}
	if inst.Role != model.InstanceRoleProxy {
		return nil, ErrNotAProxy
	}
	return &inst, nil
}

func (s *RegistrationService) requireBackend(id uint) (*model.Instance, error) {
	var inst model.Instance
	if err := s.db.First(&inst, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrBackendNotFound
		}
		return nil, fmt.Errorf("查询后端实例失败: %w", err)
	}
	if inst.Role != model.InstanceRoleBackend {
		return nil, ErrNotABackend
	}
	return &inst, nil
}

func (s *RegistrationService) getRegistration(proxyID, rid uint) (*model.ServerRegistration, error) {
	var reg model.ServerRegistration
	if err := s.db.Where("id = ? AND proxy_id = ?", rid, proxyID).First(&reg).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrRegistrationNotFound
		}
		return nil, fmt.Errorf("查询注册关系失败: %w", err)
	}
	return &reg, nil
}

// backendBrief 加载后端概要；查不到返回 nil（不阻断列表）。
func (s *RegistrationService) backendBrief(backendID uint) *BackendBrief {
	var inst model.Instance
	if err := s.db.First(&inst, backendID).Error; err != nil {
		return nil
	}
	return &BackendBrief{
		ID:         inst.ID,
		Name:       inst.Name,
		Role:       inst.Role,
		NodeID:     inst.NodeID,
		ServerPort: inst.ServerPort,
		Status:     inst.Status,
	}
}

func (s *RegistrationService) sync(proxyID uint) error {
	if s.syncer == nil {
		return nil
	}
	return s.syncer.SyncProxy(proxyID)
}

// boolOr 返回 *b 或缺省值。
func boolOr(b *bool, def bool) bool {
	if b == nil {
		return def
	}
	return *b
}
