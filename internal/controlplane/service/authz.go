package service

import (
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// PermissionNode 权限节点。
// 平台管理员拥有全部权限；组管理员/组成员的权限受限于其所属用户组。
type PermissionNode string

const (
	// 用户管理（仅平台管理员）
	PermUserRead   PermissionNode = "user:read"
	PermUserManage PermissionNode = "user:manage"

	// 用户组管理
	PermGroupRead        PermissionNode = "group:read"
	PermGroupManage      PermissionNode = "group:manage"       // 创建/编辑/删除组（平台管理员）
	PermGroupMemberWrite PermissionNode = "group:member:write" // 管理组成员（组管理员/平台管理员）
	PermGroupQuotaWrite  PermissionNode = "group:quota:write"  // 管理组配额（平台管理员）
	PermGroupQuotaRead   PermissionNode = "group:quota:read"   // 查看组配额用量

	// 节点管理（仅平台管理员）
	PermNodeRead   PermissionNode = "node:read"
	PermNodeManage PermissionNode = "node:manage"

	// 实例管理（按所属组隔离）
	PermInstanceRead    PermissionNode = "instance:read"
	PermInstanceWrite   PermissionNode = "instance:write"
	PermInstanceOperate PermissionNode = "instance:operate"
	PermInstanceDelete  PermissionNode = "instance:delete"
	PermInstanceCreate  PermissionNode = "instance:create"
	// PermInstanceBusinessWrite 业务高危写（改余额/改背包等 manifest readOnly=false 动作）。
	// 与 instance:operate 同级（组管理员/组成员均可持有，具体实例由 CanAccessInstance 收敛）；
	// 与只读/低危业务动作分离，挡越权高危写。
	PermInstanceBusinessWrite PermissionNode = "instance:business:write"

	// 文件管理（按实例所属组隔离）
	PermFileRead  PermissionNode = "file:read"
	PermFileWrite PermissionNode = "file:write"

	// 终端访问（按实例所属组隔离）
	PermTerminalAccess PermissionNode = "terminal:access"

	// Bot 管理（按实例所属组隔离）
	PermBotRead   PermissionNode = "bot:read"
	PermBotManage PermissionNode = "bot:manage"
)

// UserAccess 当前用户的授权上下文，由 LoadUserAccess 构建。
// 平台管理员的 IsPlatformAdmin 为 true，权限检查全部放行；
// 其余用户 Nodes 为权限树有效集合。
type UserAccess struct {
	UserID           uint
	Role             model.UserRole
	AuthVersion      uint
	IsPlatformAdmin  bool
	RoleKey          string
	Nodes            map[string]struct{}
	AdminGroupIDs    map[uint]struct{} // 以组管理员身份管理的组 ID 集合
	MemberGroupIDs   map[uint]struct{} // 以普通成员身份所属的组 ID 集合
	AccessibleGroups map[uint]struct{} // AdminGroupIDs ∪ MemberGroupIDs，用于读权限
	// TokenScopedNodeIDs / TokenScopedInstanceIDs：用户令牌（jmut_）声明的资源
	// scope，nil 表示 JWT 主体或令牌未声明该档 scope（不额外收窄）。
	// 与 capabilities 收窄（LoadAccess 中收敛 Nodes）一起保证「越权返回 403」。
	TokenScopedNodeIDs     map[uint]struct{}
	TokenScopedInstanceIDs map[uint]struct{}
}

// AuthzService 授权服务，负责加载用户授权上下文并执行权限判断。
// 用户组替代多租户（基于用户组而非 tenant_id 做隔离）。
// 权限树节点。
type AuthzService struct {
	releaseDevMode bool
	deployment     *Deployment
	db             *gorm.DB
	perm           *PermissionService
}

// NewAuthzService 创建授权服务。
func NewAuthzService(db *gorm.DB) *AuthzService {
	s := &AuthzService{db: db}
	s.perm = NewPermissionService(db)
	return s
}

// Permissions 暴露权限服务（路由 / 中间件复用）。
func (s *AuthzService) Permissions() *PermissionService { return s.perm }

// LoadUserAccess 加载用户的全局角色、组成员关系与有效权限节点。
func (s *AuthzService) LoadUserAccess(userID uint) (*UserAccess, error) {
	var user model.User
	if err := s.db.First(&user, userID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("查询用户失败: %w", err)
	}
	if user.Status != model.UserStatusActive {
		return nil, ErrUserDisabled
	}

	nodes, roleKey, err := s.perm.EffectiveForUser(user.ID, user.Role)
	if err != nil {
		return nil, fmt.Errorf("加载权限节点失败: %w", err)
	}

	// role==10 **或** 绑定/映射 platform_admin 模板 均视为超级管理员短路。
	isSuper := user.Role == model.RolePlatformAdmin || roleKey == model.RoleKeyPlatformAdmin

	access := &UserAccess{
		UserID:           user.ID,
		Role:             user.Role,
		AuthVersion:      user.AuthVersion,
		IsPlatformAdmin:  isSuper,
		RoleKey:          roleKey,
		Nodes:            nodes,
		AdminGroupIDs:    map[uint]struct{}{},
		MemberGroupIDs:   map[uint]struct{}{},
		AccessibleGroups: map[uint]struct{}{},
	}
	if access.IsPlatformAdmin {
		return access, nil
	}

	var memberships []model.GroupMember
	if err := s.db.Where("user_id = ?", userID).Find(&memberships).Error; err != nil {
		return nil, fmt.Errorf("查询组成员关系失败: %w", err)
	}

	for _, m := range memberships {
		access.AccessibleGroups[m.GroupID] = struct{}{}
		if m.Role == model.GroupMemberRoleAdmin {
			access.AdminGroupIDs[m.GroupID] = struct{}{}
		} else {
			access.MemberGroupIDs[m.GroupID] = struct{}{}
		}
	}
	return access, nil
}

// HasPermission 判断用户是否拥有指定权限节点（不含资源级隔离）。
// 权限树 Nodes 非 nil 时：**只认树**（含冒号→点号兼容）；树中无节点即拒绝，
// 不再回退「属于用户组即可操作」的启发式——否则清空角色模板后 API 仍放行。
// Nodes 为 nil（未加载权限树，如纯单测桩）时保留历史组启发式。
func (a *UserAccess) HasPermission(node PermissionNode) bool {
	if a.IsPlatformAdmin {
		return true
	}
	raw := string(node)
	dotted := strings.ReplaceAll(raw, ":", ".")
	if a.Nodes != nil {
		if _, ok := a.Nodes[raw]; ok {
			return true
		}
		if _, ok := a.Nodes[dotted]; ok {
			return true
		}
		return false
	}
	switch node {
	case PermGroupRead, PermGroupQuotaRead,
		PermInstanceRead, PermFileRead, PermBotRead:
		return len(a.AccessibleGroups) > 0
	case PermGroupMemberWrite:
		return len(a.AdminGroupIDs) > 0
	case PermInstanceWrite, PermInstanceOperate, PermInstanceCreate,
		PermInstanceDelete, PermInstanceBusinessWrite, PermFileWrite, PermTerminalAccess, PermBotManage:
		return len(a.AccessibleGroups) > 0
	default:
		return false
	}
}

// HasNode 权限树节点检查。
func (a *UserAccess) HasNode(node string) bool {
	if a == nil {
		return false
	}
	if a.IsPlatformAdmin {
		return true
	}
	_, ok := a.Nodes[node]
	return ok
}

// Can 平台级能力检查：超级管理员或权限树授予该节点。
// handler 内替代「仅 IsPlatformAdmin」判断，使角色模板可配置平台能力。
func (a *UserAccess) Can(node string) bool {
	if a == nil {
		return false
	}
	return a.IsPlatformAdmin || a.HasNode(node)
}

// CanManageGroup 判断用户是否能管理指定组（平台管理员或该组的组管理员）。
func (a *UserAccess) CanManageGroup(groupID uint) bool {
	if a.IsPlatformAdmin {
		return true
	}
	_, ok := a.AdminGroupIDs[groupID]
	return ok
}

// CanAccessGroup 判断用户是否能访问指定组（管理或成员）。
func (a *UserAccess) CanAccessGroup(groupID uint) bool {
	if a.IsPlatformAdmin {
		return true
	}
	_, ok := a.AccessibleGroups[groupID]
	return ok
}

// CanReadInstanceEvent 按事件的 UUID 复用详情读取权限。资源范围内的令牌即使来自管理员也不能越界。
func (s *AuthzService) CanReadInstanceEvent(access *UserAccess, uuid string) (bool, error) {
	if access == nil || !access.HasPermission(PermInstanceRead) || uuid == "" {
		return false, nil
	}
	if access.IsPlatformAdmin && access.TokenScopedInstanceIDs == nil && access.TokenScopedNodeIDs == nil {
		return true, nil
	}
	var inst model.Instance
	if err := s.db.Select("id").Where("uuid = ?", uuid).Take(&inst).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	return s.CanAccessInstance(access, inst.ID)
}

// CanAccessInstance 判断用户是否能访问指定实例。
// 平台管理员全量放行；否则实例必须归属于其可访问的组。
func (s *AuthzService) CanAccessInstance(access *UserAccess, instanceID uint) (bool, error) {
	if ok, e := s.deploymentAccess(instanceID); !ok || e != nil {
		return false, e
	}
	// 令牌 scope 收窄优先于角色判定：管理员令牌同样受声明 scope 约束。
	if ok, err := s.withinTokenInstanceScope(access, instanceID); err != nil || !ok {
		return ok, err
	}
	if access.IsPlatformAdmin {
		return true, nil
	}
	groupID, err := s.getInstanceGroupID(instanceID)
	if err != nil {
		return false, err
	}
	if groupID == 0 {
		// 未分配组的实例仅平台管理员可访问
		return false, nil
	}
	return access.CanAccessGroup(groupID), nil
}

// CanManageInstance 判断用户是否能管理（写/删除）指定实例。
// 平台管理员全量放行；否则实例必须归属于其管理的组（组管理员）或所属组（成员对写操作的边界由调用方决定）。
func (s *AuthzService) CanManageInstance(access *UserAccess, instanceID uint) (bool, error) {
	if ok, e := s.deploymentAccess(instanceID); !ok || e != nil {
		return false, e
	}
	if ok, err := s.withinTokenInstanceScope(access, instanceID); err != nil || !ok {
		return ok, err
	}
	if access.IsPlatformAdmin {
		return true, nil
	}
	groupID, err := s.getInstanceGroupID(instanceID)
	if err != nil {
		return false, err
	}
	if groupID == 0 {
		return false, nil
	}
	return access.CanAccessGroup(groupID), nil
}

// CanManageInstanceLaunchSpec 判断用户是否能修改实例启动命令和环境变量等高风险启动规格。
// 这些字段会改变 Worker 创建进程时的执行上下文，故仅平台管理员或所属用户组管理员可修改。
func (s *AuthzService) CanManageInstanceLaunchSpec(access *UserAccess, instanceID uint) (bool, error) {
	if ok, e := s.deploymentAccess(instanceID); !ok || e != nil {
		return false, e
	}
	if ok, err := s.withinTokenInstanceScope(access, instanceID); err != nil || !ok {
		return ok, err
	}
	if access.IsPlatformAdmin {
		return true, nil
	}
	groupID, err := s.getInstanceGroupID(instanceID)
	if err != nil {
		return false, err
	}
	if groupID == 0 {
		return false, nil
	}
	return access.CanManageGroup(groupID), nil
}

// getInstanceGroupID 查询实例所属用户组 ID，未分配返回 0。
func (s *AuthzService) getInstanceGroupID(instanceID uint) (uint, error) {
	var gi model.GroupInstance
	err := s.db.Where("instance_id = ?", instanceID).First(&gi).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, nil
		}
		return 0, fmt.Errorf("查询实例组关联失败: %w", err)
	}
	return gi.GroupID, nil
}

// CanAccessBot 判断用户是否能访问指定 Bot（按其所属实例的组隔离）。
func (s *AuthzService) CanAccessBot(access *UserAccess, botID uint) (bool, error) {
	instanceID, err := s.getBotInstanceID(botID)
	if err != nil {
		return false, err
	}
	if instanceID == 0 {
		return false, nil
	}
	return s.CanAccessInstance(access, instanceID)
}

// AccessibleInstanceIDs 返回用户可访问（可读）的实例 ID 集合，用于将跨组隔离下沉为 SQL 谓词。
// 平台管理员返回 (nil, false)，表示不收敛（调用方不应附加实例 IN 过滤）；
// 非管理员返回 (ids, true)，ids 为其可访问组下的实例 ID（可能为空切片，表示无任何可见实例）。
// 万级 Bot 下不可用逐条 CanAccessInstance 循环，故以集合谓词替代（参见）。
func (s *AuthzService) AccessibleInstanceIDs(access *UserAccess) ([]uint, bool, error) {
	if access.IsPlatformAdmin && access.TokenScopedInstanceIDs == nil && access.TokenScopedNodeIDs == nil {
		return nil, false, nil
	}
	var instanceIDs []uint
	if access.IsPlatformAdmin {
		// 管理员带令牌 scope 时才有收敛需求：以实例全集为基数再与 scope 取交。
		if err := s.db.Model(&model.Instance{}).Distinct().Pluck("id", &instanceIDs).Error; err != nil {
			return nil, false, fmt.Errorf("查询实例集合失败: %w", err)
		}
	} else {
		if len(access.AccessibleGroups) == 0 {
			return []uint{}, true, nil
		}
		groupIDs := make([]uint, 0, len(access.AccessibleGroups))
		for gid := range access.AccessibleGroups {
			groupIDs = append(groupIDs, gid)
		}
		if err := s.db.Model(&model.GroupInstance{}).
			Where("group_id IN ?", groupIDs).
			Distinct().
			Pluck("instance_id", &instanceIDs).Error; err != nil {
			return nil, false, fmt.Errorf("查询可访问实例集合失败: %w", err)
		}
	}
	if access.TokenScopedInstanceIDs != nil {
		allowed := make([]uint, 0, len(access.TokenScopedInstanceIDs))
		for id := range access.TokenScopedInstanceIDs {
			allowed = append(allowed, id)
		}
		instanceIDs = intersectUintIDs(instanceIDs, allowed)
	}
	if access.TokenScopedNodeIDs != nil {
		nodeIDs := make([]uint, 0, len(access.TokenScopedNodeIDs))
		for id := range access.TokenScopedNodeIDs {
			nodeIDs = append(nodeIDs, id)
		}
		var scoped []uint
		if err := s.db.Model(&model.Instance{}).
			Where("id IN ? AND node_id IN ?", instanceIDs, nodeIDs).
			Distinct().
			Pluck("id", &scoped).Error; err != nil {
			return nil, false, fmt.Errorf("按节点 scope 收敛实例集合失败: %w", err)
		}
		instanceIDs = scoped
	}
	return instanceIDs, true, nil
}

// withinTokenInstanceScope 判断令牌 scope 是否覆盖指定实例。
// scoped_instance_ids 非空时实例须在集合内；scoped_node_ids 非空时实例所在节点须在集合内。
// 未声明（nil）的档位不限制。
func (s *AuthzService) withinTokenInstanceScope(access *UserAccess, instanceID uint) (bool, error) {
	if access.TokenScopedInstanceIDs != nil {
		if _, ok := access.TokenScopedInstanceIDs[instanceID]; !ok {
			return false, nil
		}
	}
	if access.TokenScopedNodeIDs != nil {
		var inst model.Instance
		err := s.db.Select("node_id").First(&inst, instanceID).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return false, nil
			}
			return false, fmt.Errorf("查询实例节点失败: %w", err)
		}
		if _, ok := access.TokenScopedNodeIDs[inst.NodeID]; !ok {
			return false, nil
		}
	}
	return true, nil
}

// intersectUintIDs 返回 ids 中属于 allowed 的元素。
func intersectUintIDs(ids, allowed []uint) []uint {
	set := make(map[uint]struct{}, len(allowed))
	for _, id := range allowed {
		set[id] = struct{}{}
	}
	out := make([]uint, 0, len(ids))
	for _, id := range ids {
		if _, ok := set[id]; ok {
			out = append(out, id)
		}
	}
	return out
}

// CanManageBot 判断用户是否能管理指定 Bot。
func (s *AuthzService) CanManageBot(access *UserAccess, botID uint) (bool, error) {
	instanceID, err := s.getBotInstanceID(botID)
	if err != nil {
		return false, err
	}
	if instanceID == 0 {
		return false, nil
	}
	return s.CanManageInstance(access, instanceID)
}

// getBotInstanceID 查询 Bot 所属实例 ID。
func (s *AuthzService) getBotInstanceID(botID uint) (uint, error) {
	var bot model.Bot
	if err := s.db.First(&bot, botID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, nil
		}
		return 0, fmt.Errorf("查询 Bot 失败: %w", err)
	}
	return bot.InstanceID, nil
}

// QuotaUsage 组配额用量。
type QuotaUsage struct {
	GroupID       uint `json:"groupId"`
	MaxInstances  int  `json:"maxInstances"`
	MaxBots       int  `json:"maxBots"`
	MaxStorageMB  int  `json:"maxStorageMb"`
	UsedInstances int  `json:"usedInstances"`
	UsedBots      int  `json:"usedBots"`
	UsedStorageMB int  `json:"usedStorageMb"`
	// EnforceMode 组级运行期配额强制档位：alert | throttle | stop；
	// 空串表示继承平台默认 quota.enforce_mode。
	EnforceMode string `json:"enforceMode"`
}

// GetQuotaUsage 查询组配额及当前用量。
// 用量统计：实例数按 group_instances 计数；Bot 数按组内实例关联的 bots 计数；
// 存储用量取组内各实例的真实工作目录占用（逐实例回退备份大小，
// 与运行期强制共用 groupUsedStorageMB 同一口径）。
func (s *AuthzService) GetQuotaUsage(groupID uint) (*QuotaUsage, error) {
	var quota model.GroupQuota
	if err := s.db.Where("group_id = ?", groupID).First(&quota).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrGroupNotFound
		}
		return nil, fmt.Errorf("查询组配额失败: %w", err)
	}

	usage := &QuotaUsage{
		GroupID:      groupID,
		MaxInstances: quota.MaxInstances,
		MaxBots:      quota.MaxBots,
		MaxStorageMB: quota.MaxStorageMB,
		EnforceMode:  quota.EnforceMode,
	}

	// 实例数
	var instanceCount int64
	if err := s.db.Model(&model.GroupInstance{}).
		Where("group_id = ?", groupID).
		Count(&instanceCount).Error; err != nil {
		return nil, fmt.Errorf("统计组实例数失败: %w", err)
	}
	usage.UsedInstances = int(instanceCount)

	// Bot 数：组内实例关联的 Bot 总数
	var botCount int64
	if err := s.db.Model(&model.Bot{}).
		Joins("JOIN group_instances ON group_instances.instance_id = bots.instance_id").
		Where("group_instances.group_id = ?", groupID).
		Count(&botCount).Error; err != nil {
		return nil, fmt.Errorf("统计组 Bot 数失败: %w", err)
	}
	usage.UsedBots = int(botCount)

	// 存储用量：优先取组内各实例的**真实工作目录占用**，逐实例回退到备份大小。
	//
	// 口径必须与运行期强制同源，否则「创建/展示时通过、运行期立刻超限」——
	// 唯一实现见 groupUsedStorageMB（group_storage.go），此处禁止另写一份 SUM。
	usedMB, err := groupUsedStorageMB(s.db, groupID)
	if err != nil {
		return nil, fmt.Errorf("统计组存储用量失败: %w", err)
	}
	usage.UsedStorageMB = int(usedMB)

	return usage, nil
}

// DeliveryScope 按当前面板和实例授权取交集，防止历史批次泄露已迁移或标签冲突的目标。
func (s *AuthzService) DeliveryScope(access *UserAccess) ([]uint, bool, error) {
	ids, restricted, err := s.AccessibleInstanceIDs(access)
	if err != nil || s.deployment == nil || restricted && len(ids) == 0 {
		return ids, restricted, err
	}
	q := s.db.Select("id,uuid,tags,name")
	if restricted {
		q = q.Where("id IN ?", ids)
	}
	var rows []model.Instance
	if e := q.Find(&rows).Error; e != nil {
		return nil, true, e
	}
	allowed := make([]uint, 0, len(rows))
	for _, i := range rows {
		if s.deployment.accepts(&i) {
			allowed = append(allowed, i.ID)
		}
	}
	return allowed, true, nil
}

// SetReleaseDevMode 只由启动配置装配。管理权限本身不能打开开发模式。
func (s *AuthzService) SetReleaseDevMode(enabled bool) { s.releaseDevMode = enabled }

// CanReviewOwnRelease 只允许所属面板内的明确发布目标。正式面板独立于开发开关，不能跨面板、混合环境或套用模拟生产标签。
func (s *AuthzService) CanReviewOwnRelease(uid uint, ids []uint) bool {
	if s == nil || s.deployment == nil || (s.deployment.Role != ProductionPlane && (!s.releaseDevMode || s.deployment.Role != DevelopmentPlane)) || uid == 0 || len(ids) == 0 {
		return false
	}
	access, e := s.LoadUserAccess(uid)
	if e != nil || !access.IsPlatformAdmin || !access.Can("approval.decide") {
		return false
	}
	var rows []model.Instance
	if s.db.Select("id,uuid,tags").Where("id IN ?", ids).Find(&rows).Error != nil || len(rows) != len(ids) {
		return false
	}
	env := ""
	for _, i := range rows {
		labels := classifyTarget(&i)
		if !s.deployment.accepts(&i) || !s.deployment.permits(labels.environment) || labels.namespace != labels.environment || (env != "" && env != labels.environment) {
			return false
		}
		env = labels.environment
		if env == "" {
			return false
		}
	}
	return true
}

// 普通配置交付仍走原有环境边界。正式发布只能由发布工作台验证签名与来源。
func (s *AuthzService) CanReviewOwnDeliveryTargets(uid uint, ids []uint) bool {
	if !s.CanReviewOwnRelease(uid, ids) {
		return false
	}
	var rows []model.Instance
	if s.db.Select("id,uuid,tags").Where("id IN ?", ids).Find(&rows).Error != nil || len(rows) != len(ids) {
		return false
	}
	for _, i := range rows {
		if s.deployment.protects(&i) {
			return false
		}
	}
	return true
}
