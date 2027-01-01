package router

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// InstanceHandler 实例路由处理器。
type InstanceHandler struct {
	instanceSvc *service.InstanceService
	authz       *service.AuthzService
}

// NewInstanceHandler 创建实例路由处理器。
func NewInstanceHandler(instanceSvc *service.InstanceService, authz *service.AuthzService) *InstanceHandler {
	return &InstanceHandler{instanceSvc: instanceSvc, authz: authz}
}

// List 实例列表。
// 平台管理员返回全部；组管理员/成员仅返回其可访问组下的实例。
func (h *InstanceHandler) List(c *gin.Context) {
	access := getAccess(c)
	if access == nil {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}
	if !access.HasPermission(service.PermInstanceRead) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}

	params, ok := parseInstanceSearchParams(c, access.IsPlatformAdmin)
	if !ok {
		return
	}
	filter := params.InstanceFilter
	// 非平台管理员强制按其可访问组过滤，忽略前端传入的 groupId
	if !access.IsPlatformAdmin {
		groupIDs := accessibleGroupIDs(access)
		if len(groupIDs) == 0 {
			c.JSON(http.StatusOK, []interface{}{})
			return
		}
		instances, err := h.instanceSvc.ListByGroups(groupIDs, filter)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询实例列表失败"})
			return
		}
		c.JSON(http.StatusOK, instances)
		return
	}

	instances, err := h.instanceSvc.List(filter)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询实例列表失败"})
		return
	}

	c.JSON(http.StatusOK, instances)
}

// Search 分页搜索实例：q 名称子串 + 多维筛选 + 排序 + 分页，返回 {items,total,page,pageSize}。
func (h *InstanceHandler) Search(c *gin.Context) {
	p, scope, ok := authorizedInstanceQuery(c)
	if !ok {
		return
	}
	p.Normalize()
	items, total, err := h.instanceSvc.SearchInstances(scope, p)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询实例列表失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "total": total, "page": p.Page, "pageSize": p.PageSize})
}

// Aggregate 实例维度计数：同筛选下按状态/节点/角色分组计数，供前端筛选 chip / 分组头。
func (h *InstanceHandler) Aggregate(c *gin.Context) {
	p, scope, ok := authorizedInstanceQuery(c)
	if !ok {
		return
	}
	agg, err := h.instanceSvc.AggregateInstances(scope, p)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "聚合实例计数失败"})
		return
	}
	c.JSON(http.StatusOK, agg)
}

// FilterOptions 按当前用户的可见范围返回跨页的环境和标签，不重复查询状态计数。
func (h *InstanceHandler) FilterOptions(c *gin.Context) {
	p, scope, ok := authorizedInstanceQuery(c)
	if !ok {
		return
	}
	options, err := h.instanceSvc.FilterOptions(scope, p)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询实例筛选候选失败"})
		return
	}
	c.JSON(http.StatusOK, options)
}

// parseInstanceSearchParams 从 query 解析搜索/筛选/分页参数。
// 非平台管理员忽略 groupId（其作用域由 instanceQueryScope 强制，与 List 一致）。
func parseInstanceSearchParams(c *gin.Context, isAdmin bool) (service.InstanceSearchParams, bool) {
	p := service.InstanceSearchParams{
		Query: c.Query("q"),
		Sort:  c.Query("sort"),
		Order: c.Query("order"),
	}
	p.Env = c.Query("env")
	p.Tag = c.Query("tag")
	if v := c.Query("uuid"); v != "" {
		p.UUID = &v
	}
	// 查询入口使用相同的 ID 规则，不能将无效条件悄悄丢弃或当成 0。
	for _, key := range []string{"nodeId", "networkId", "groupId"} {
		if key == "groupId" && !isAdmin {
			continue
		}
		raw, provided := c.GetQuery(key)
		if !provided {
			continue
		}
		id, err := parseResourceID(raw)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": key + " 须为正整数"})
			return p, false
		}
		value := uint(id)
		switch key {
		case "nodeId":
			p.NodeID = &value
		case "networkId":
			p.NetworkID = &value
		case "groupId":
			p.GroupID = &value
		}
	}
	if v := c.Query("status"); v != "" {
		st := model.InstanceStatus(v)
		p.Status = &st
	}
	if v := c.Query("role"); v != "" {
		r := model.InstanceRole(v)
		p.Role = &r
	}
	if v := c.Query("page"); v != "" {
		p.Page = parseIntDefault(v, 0)
	}
	if v := c.Query("pageSize"); v != "" {
		p.PageSize = parseIntDefault(v, 0)
	}
	return p, true
}

// 令牌指定的节点与实例范围取交集，和用户组限制同时生效。不能用 nil 表示空授权。
func authorizedInstanceQuery(c *gin.Context) (service.InstanceSearchParams, []uint, bool) {
	access := getAccess(c)
	if access == nil || !access.HasPermission(service.PermInstanceRead) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return service.InstanceSearchParams{}, nil, false
	}
	p, ok := parseInstanceSearchParams(c, access.IsPlatformAdmin)
	if !ok {
		return p, nil, false
	}
	ids := func(scope map[uint]struct{}) []uint {
		if scope == nil {
			return nil
		}
		out := make([]uint, 0, len(scope))
		for id := range scope {
			out = append(out, id)
		}
		return out
	}
	if raw, provided := c.GetQuery("instanceGroupId"); provided {
		id, err := parseResourceID(raw)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "instanceGroupId 须为正整数"})
			return p, nil, false
		}
		group := uint(id)
		p.InstanceGroupID = &group
	}
	switch value := model.ProcessType(c.Query("processType")); value {
	case "", model.ProcessTypeDaemon, model.ProcessTypeDirect, model.ProcessTypeDocker, model.ProcessTypeRCON:
		p.ProcessType = value
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "启动方式无效"})
		return p, nil, false
	}
	p.SearchNodes = access.HasPermission(service.PermNodeRead)
	p.AllowedInstanceIDs = ids(access.TokenScopedInstanceIDs)
	p.AllowedNodeIDs = ids(access.TokenScopedNodeIDs)
	return p, instanceQueryScope(access), true
}

// instanceQueryScope 返回查询作用域：平台管理员 nil（不限组）；否则其可访问组（空集=无可见实例）。
func instanceQueryScope(access *service.UserAccess) []uint {
	if access.IsPlatformAdmin {
		return nil
	}
	return accessibleGroupIDs(access)
}

// Get 实例详情。
func (h *InstanceHandler) Get(c *gin.Context) {
	id, err := parseID(c)
	if err != nil {
		return
	}

	if !canAccessInstance(c, h.authz, id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}

	instance, err := h.instanceSvc.GetByID(id)
	if err != nil {
		if errors.Is(err, service.ErrInstanceNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询失败"})
		return
	}

	c.JSON(http.StatusOK, instance)
}

type createInstanceRequest struct {
	NodeID           uint               `json:"nodeId" binding:"required"`
	Name             string             `json:"name" binding:"required,max=128"`
	Type             model.InstanceType `json:"type" binding:"required,oneof=minecraft_java generic"`
	Role             model.InstanceRole `json:"role" binding:"omitempty,oneof=backend proxy universal beacon"`
	ProcessType      model.ProcessType  `json:"processType" binding:"required,oneof=direct daemon docker rcon"`
	StartCommand     string             `json:"startCommand"`
	JDKID            uint               `json:"jdkId"`
	JavaMajorVersion int                `json:"javaMajorVersion"`
	LaunchSpec       string             `json:"launchSpec"`
	WorkDir          string             `json:"workDir"`
	EnvVars          map[string]string  `json:"envVars"`
	// Image 是 docker 模式的容器镜像引用；仅 processType=docker 时使用。
	Image string `json:"image"`
	// CPULimit/MemLimitMB/DiskLimitMB 是 docker 模式资源限额；仅 docker 模式使用，0=不限制。
	CPULimit    float64 `json:"cpuLimit"`
	MemLimitMB  int64   `json:"memLimitMb"`
	DiskLimitMB int64   `json:"diskLimitMb"`
	AutoStart   bool    `json:"autoStart"`
	// AutoRestart 指针以区分「未提供」（默认开）与「显式关闭」——
	// 非指针 bool 无法区分两者，省掉指针会把显式关闭静默吞掉。
	AutoRestart *bool `json:"autoRestart"`
	// ConsoleEncoding 控制台编码显式配置：""/auto=自动+类型记忆，utf8/gbk=钉死。
	ConsoleEncoding string `json:"consoleEncoding"`
	GroupID         uint   `json:"groupId"`
	// ServerPort/QueryPort/ProbePort 是 MC 实例的宿主监听端口（真机验收抓到：
	// 此前缺这三个字段导致 gin 绑定静默丢弃、创建后恒为 0，ServerProbe 插件桥上联 Worker 失败）。
	ServerPort int `json:"serverPort"`
	QueryPort  int `json:"queryPort"`
	ProbePort  int `json:"probePort"`
}

// Create 创建实例。
// 平台管理员可创建并指定任意组；组管理员仅可创建并分配到自己管理的组。
func (h *InstanceHandler) Create(c *gin.Context) {
	access := getAccess(c)
	if access == nil {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}
	if !access.HasPermission(service.PermInstanceCreate) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}

	var req createInstanceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "请求参数错误"})
		return
	}

	// 非平台管理员：必须分配到自己可管理的组
	if !access.IsPlatformAdmin {
		if req.GroupID == 0 || !access.CanManageGroup(req.GroupID) {
			c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "无权向该用户组分配实例"})
			return
		}
	}

	// 缺省开崩溃自动重启：与历史行为一致（原靠 GORM default:true 隐式兜底，
	// 显式传 false 时反被吞掉——GORM 对带 default 标签的字段跳过零值写入）。
	autoRestart := true
	if req.AutoRestart != nil {
		autoRestart = *req.AutoRestart
	}

	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "实例名称不能为空"})
		return
	}
	instance, err := h.instanceSvc.CreateManual(service.CreateInstanceRequest{
		NodeID:           req.NodeID,
		Name:             req.Name,
		Type:             req.Type,
		Role:             req.Role,
		ProcessType:      req.ProcessType,
		StartCommand:     req.StartCommand,
		JDKID:            req.JDKID,
		JavaMajorVersion: req.JavaMajorVersion,
		LaunchSpec:       req.LaunchSpec,
		WorkDir:          req.WorkDir,
		EnvVars:          req.EnvVars,
		Image:            req.Image,
		CPULimit:         req.CPULimit,
		MemLimitMB:       req.MemLimitMB,
		DiskLimitMB:      req.DiskLimitMB,
		AutoStart:        req.AutoStart,
		AutoRestart:      autoRestart,
		ConsoleEncoding:  req.ConsoleEncoding,
		GroupID:          req.GroupID,
		ServerPort:       req.ServerPort,
		QueryPort:        req.QueryPort,
		ProbePort:        req.ProbePort,
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrNodeNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "NODE_NOT_FOUND", "message": "目标节点不存在，请重新选择"})
			return
		case errors.Is(err, service.ErrInvalidInstancePort):
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_PORT", "message": err.Error()})
			return
		case errors.Is(err, service.ErrInstancePortConflict):
			c.JSON(http.StatusConflict, gin.H{"error": "PORT_CONFLICT", "message": err.Error()})
			return
		case errors.Is(err, service.ErrInvalidLaunchSpec):
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": err.Error()})
			return
		}
		if errors.Is(err, service.ErrQuotaExceeded) {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "QUOTA_EXCEEDED", "message": err.Error()})
			return
		}
		// 调度拦截：目标节点维护中拒绝接纳新实例。
		if errors.Is(err, service.ErrNodeInMaintenance) {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "NODE_MAINTENANCE", "message": err.Error()})
			return
		}
		// 非 docker 实例缺启动命令：docker 可空、其它必填。
		if errors.Is(err, service.ErrStartCommandRequired) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "START_COMMAND_REQUIRED", "message": err.Error()})
			return
		}
		if errors.Is(err, service.ErrInvalidConsoleEncoding) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "创建实例失败"})
		return
	}

	c.JSON(http.StatusCreated, instance)
}

type updateInstanceRequest struct {
	ServerPort   *int    `json:"serverPort"`
	QueryPort    *int    `json:"queryPort"`
	Name         *string `json:"name" binding:"omitempty,max=128"`
	StartCommand *string `json:"startCommand"`
	// LaunchSpec 结构化启动规格 JSON（MC 实例的 memoryMb/coreJar/jvmArgs）。
	//
	// 为什么必须有这个字段：service.Update 早就有 `f.LaunchSpec` 分支，但 handler
	// 从未把请求里的 launchSpec 传下去，也没有这个绑定字段——于是「改内存」只能改
	// startCommand（自由文本），持久化的 launchSpec 永远停在建实例时的值。
	// 两者一旦不一致，下次重启就会变回旧内存，症状是「改了内存重启后没生效」。
	LaunchSpec  *string            `json:"launchSpec"`
	AutoStart   *bool              `json:"autoStart"`
	AutoRestart *bool              `json:"autoRestart"`
	JDKID       *uint              `json:"jdkId"`
	EnvVars     *map[string]string `json:"envVars"`
	// Tags 环境/标签维度：传 null/缺省不变，传数组（含空数组）覆盖。
	Tags         *[]string `json:"tags"`
	ExpectedTags *[]string `json:"expectedTags"`
	// Role 实例角色（backend/proxy/universal/beacon）：传 null/缺省不变，传值覆盖（非法值 400）。
	Role *model.InstanceRole `json:"role"`
	// Type 实例类型（minecraft_java/generic）：传 null/缺省不变，传值覆盖（非法值 400）。
	// 与 role 独立——改 role 不会替调用方猜 type；把 beacon 实例恢复为可加载探针的 MC 服务端需显式传
	// type=minecraft_java。role=beacon 时该字段被忽略并强制归一为 generic。
	Type *model.InstanceType `json:"type"`
	// CPULimit/MemLimitMB/DiskLimitMB docker 资源限额：传 null/缺省不变，传值（含 0）覆盖。
	CPULimit    *float64 `json:"cpuLimit"`
	MemLimitMB  *int64   `json:"memLimitMb"`
	DiskLimitMB *int64   `json:"diskLimitMb"`
	// ConsoleEncoding 控制台编码显式配置：传 null/缺省不变，传值覆盖（非法值 400）。
	ConsoleEncoding *string `json:"consoleEncoding"`
}

// Update 更新实例配置。
func (h *InstanceHandler) Update(c *gin.Context) {
	if !requireNodes(c, "instance.write") {
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}

	if !canManageInstance(c, h.authz, id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}

	var req updateInstanceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "请求参数错误"})
		return
	}
	if req.Name != nil {
		*req.Name = strings.TrimSpace(*req.Name)
		if *req.Name == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "实例名称不能为空"})
			return
		}
	}
	if req.StartCommand != nil || req.EnvVars != nil || req.LaunchSpec != nil {
		if !canManageInstanceLaunchSpec(c, h.authz, id) {
			c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
			return
		}
	}

	instance, err := h.instanceSvc.Update(id, service.UpdateInstanceFields{
		ServerPort:      req.ServerPort,
		QueryPort:       req.QueryPort,
		Name:            req.Name,
		StartCommand:    req.StartCommand,
		LaunchSpec:      req.LaunchSpec,
		AutoStart:       req.AutoStart,
		AutoRestart:     req.AutoRestart,
		JDKID:           req.JDKID,
		EnvVars:         req.EnvVars,
		Tags:            req.Tags,
		ExpectedTags:    req.ExpectedTags,
		Role:            req.Role,
		Type:            req.Type,
		CPULimit:        req.CPULimit,
		MemLimitMB:      req.MemLimitMB,
		DiskLimitMB:     req.DiskLimitMB,
		ConsoleEncoding: req.ConsoleEncoding,
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrInstanceTagsChanged):
			c.JSON(http.StatusConflict, gin.H{"error": "TAGS_CHANGED", "message": err.Error()})
			return
		case errors.Is(err, service.ErrPlaneMismatch), errors.Is(err, service.ErrProductionConfirmation):
			c.JSON(http.StatusConflict, gin.H{"error": "PROTECTED_LABELS", "message": "标签与面板或已接管的路由不符"})
			return
		case errors.Is(err, service.ErrInvalidInstancePort):
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_PORT", "message": err.Error()})
			return
		case errors.Is(err, service.ErrImportNotReady):
			c.JSON(http.StatusConflict, gin.H{"error": "IMPORT_NOT_READY", "message": err.Error()})
			return
		case errors.Is(err, service.ErrInstancePortBusy), errors.Is(err, service.ErrInstancePortConflict):
			c.JSON(http.StatusConflict, gin.H{"error": "PORT_CONFLICT", "message": err.Error()})
			return
		}

		if errors.Is(err, service.ErrInstanceNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
			return
		}
		if errors.Is(err, service.ErrInvalidLaunchSpec) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": err.Error()})
			return
		}
		if errors.Is(err, service.ErrInvalidInstanceRole) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": err.Error()})
			return
		}
		if errors.Is(err, service.ErrInvalidInstanceType) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": err.Error()})
			return
		}
		if errors.Is(err, service.ErrInvalidConsoleEncoding) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "更新失败"})
		return
	}

	c.JSON(http.StatusOK, instance)
}

// Delete 删除实例。
func (h *InstanceHandler) Delete(c *gin.Context) {
	if !requireNodes(c, "instance.delete") {
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}

	if !canManageInstance(c, h.authz, id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}

	if err := h.instanceSvc.Delete(id); err != nil {
		if errors.Is(err, service.ErrProvisionInFlight) {
			c.JSON(http.StatusConflict, gin.H{"error": "PROVISION_PENDING", "message": err.Error()})
			return
		}
		if errors.Is(err, service.ErrImportPending) {
			c.JSON(http.StatusConflict, gin.H{"error": "IMPORT_PENDING", "message": err.Error()})
			return
		}
		// 后运行中实例删除由 CP 编排「先停再删」，仅在无法停止（节点未连接等）时
		// 返回 INSTANCE_RUNNING——透传具体原因与指引，而非笼统「需先停止」。
		if errors.Is(err, service.ErrInstanceRunning) {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "INSTANCE_RUNNING", "message": err.Error()})
			return
		}
		// 透传失败原因（如 Worker 侧「实例进程仍在运行」「删除工作目录失败」「删除前停止失败」），
		// 让用户知道删除为何中止、可否重试，而非笼统「删除失败」。
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "已删除"})
}

// Recheck 只核对事实，不派发启停或强杀。
func (h *InstanceHandler) Recheck(c *gin.Context) {
	if !requireNodes(c, "instance.operate") {
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}
	if !canAccessInstance(c, h.authz, id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}
	instance, err := h.instanceSvc.RecheckLifecycle(c.Request.Context(), id)
	if errors.Is(err, service.ErrInstanceNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "复核失败"})
		return
	}
	c.JSON(http.StatusOK, instance)
}

// Start 启动实例。
func (h *InstanceHandler) Start(c *gin.Context) {
	if !requireNodes(c, "instance.operate") {
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}

	if !canAccessInstance(c, h.authz, id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}

	if err := h.instanceSvc.Start(id); err != nil {
		var pfErr *service.PreflightError
		switch {
		case errors.Is(err, service.ErrNodeOffline):
			// 节点未连接：预检无法执行，返回 409。
			c.JSON(http.StatusConflict, gin.H{"error": "NODE_OFFLINE", "message": err.Error()})
		case errors.As(err, &pfErr):
			// 启动预检未通过：422 带具体原因，前端弹错并可在控制台横幅回显。
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "PREFLIGHT_FAILED", "message": pfErr.Reason})
		default:
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "INVALID_TRANSITION", "message": err.Error()})
		}
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "启动中"})
}

// Stop 停止实例。
func (h *InstanceHandler) Stop(c *gin.Context) {
	if !requireNodes(c, "instance.operate") {
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}

	if !canAccessInstance(c, h.authz, id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}

	if err := h.instanceSvc.Stop(id); err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "INVALID_TRANSITION", "message": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "停止中"})
}

// Restart 重启实例。
func (h *InstanceHandler) Restart(c *gin.Context) {
	if !requireNodes(c, "instance.operate") {
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}

	if !canAccessInstance(c, h.authz, id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}

	if err := h.instanceSvc.Restart(id); err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "INVALID_TRANSITION", "message": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "重启中"})
}

// Kill 强制终止实例。
func (h *InstanceHandler) Kill(c *gin.Context) {
	if !requireNodes(c, "instance.operate") {
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}

	if !canAccessInstance(c, h.authz, id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}

	if err := h.instanceSvc.Kill(id); err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "INVALID_TRANSITION", "message": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "强制终止中"})
}

// AdoptRuntime 接管实例工作目录下的外来活进程。
// 权限对齐同文件 Start/Stop：requireNodes 校验实例写权限 + canAccessInstance 校验实例可见性。
func (h *InstanceHandler) AdoptRuntime(c *gin.Context) {
	if !requireNodes(c, "instance.operate") {
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}

	if !canAccessInstance(c, h.authz, id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}

	if err := h.instanceSvc.AdoptForeignRuntime(id); err != nil {
		switch {
		case errors.Is(err, service.ErrNodeOffline):
			// 节点未连接：无法下发接管，409 供前端提示节点离线（与 Start 同口径）。
			c.JSON(http.StatusConflict, gin.H{"error": "NODE_OFFLINE", "message": err.Error()})
		case errors.Is(err, service.ErrInstanceNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": err.Error()})
		default:
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "ADOPT_FAILED", "message": err.Error()})
		}
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "已接管"})
}

// AdoptInPlaceRuntime 收养实例目录下**已在运行**的外部进程：只登记，不重启。
//
// 与 AdoptRuntime 的差别就是“会不会重启”：
//   - adopt-runtime：停掉外来进程，再由平台按启动规格拉起一份（适合清理残留、统一到受管方式）；
//   - adopt-inplace：不动进程，只把现有 PID 登记为平台运行态（适合就地导入、不能断服的场景）。
//
// 目录下无活进程时返回 200 + adopted=false + 说明：那是**正常结果**而非错误，
// 前端应提示“目录里没有在跑的进程，可直接启动”，而不是报红。
func (h *InstanceHandler) AdoptInPlaceRuntime(c *gin.Context) {
	if !requireNodes(c, "instance.operate") {
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}

	if !canAccessInstance(c, h.authz, id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}

	pid, err := h.instanceSvc.AdoptInPlaceRuntime(id)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrAdoptInPlaceNoRuntime):
			// 没有可收养的进程：这是正常结果，不报错。
			c.JSON(http.StatusOK, gin.H{
				"adopted": false,
				"message": "工作目录下没有正在运行的进程，可直接启动",
			})
		case errors.Is(err, service.ErrNodeOffline):
			c.JSON(http.StatusConflict, gin.H{"error": "NODE_OFFLINE", "message": err.Error()})
		case errors.Is(err, service.ErrInstanceNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": err.Error()})
		default:
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "ADOPT_INPLACE_FAILED", "message": err.Error()})
		}
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"adopted": true,
		"pid":     pid,
		"message": "已收养目录中的运行进程（未重启）",
	})
}

// ProcessDetail 探查受管实例进程树内的单个 PID。
func (h *InstanceHandler) ProcessDetail(c *gin.Context) {
	id, err := parseID(c)
	if err != nil {
		return
	}
	pid, ok := parseProcessPID(c)
	if !ok {
		return
	}
	if !canAccessInstance(c, h.authz, id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}
	detail, err := h.instanceSvc.InspectManagedProcess(id, pid)
	if err != nil {
		h.writeManagedProcessError(c, err)
		return
	}
	c.JSON(http.StatusOK, detail)
}

type managedProcessActionRequest struct {
	Action  string `json:"action" binding:"required"`
	Confirm bool   `json:"confirm"`
}

// ProcessAction 处置受管实例进程树内的非根 PID。
func (h *InstanceHandler) ProcessAction(c *gin.Context) {
	if !requireNodes(c, "instance.operate") {
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}
	pid, ok := parseProcessPID(c)
	if !ok {
		return
	}
	if !canManageInstance(c, h.authz, id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}
	var req managedProcessActionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "请求参数错误"})
		return
	}
	if c.Query("confirm") != "true" || !req.Confirm {
		c.JSON(http.StatusConflict, gin.H{"error": "CONFIRM_REQUIRED", "message": "破坏性操作需二次确认（confirm=true）"})
		return
	}
	result, err := h.instanceSvc.TerminateManagedProcess(id, pid, req.Action)
	if err != nil {
		h.writeManagedProcessError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func parseProcessPID(c *gin.Context) (int32, bool) {
	pid, err := strconv.ParseInt(c.Param("pid"), 10, 32)
	if err != nil || pid <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_PID", "message": "pid 必须为正整数"})
		return 0, false
	}
	return int32(pid), true
}

func (h *InstanceHandler) writeManagedProcessError(c *gin.Context, err error) {
	var mpErr *service.ManagedProcessError
	if errors.As(err, &mpErr) {
		switch mpErr.Code {
		case "INVALID_PID", "INVALID_REQUEST":
			c.JSON(http.StatusBadRequest, gin.H{"error": mpErr.Code, "message": mpErr.Error()})
		case "INSTANCE_NOT_FOUND":
			c.JSON(http.StatusNotFound, gin.H{"error": mpErr.Code, "message": mpErr.Error()})
		case "INSTANCE_NOT_RUNNING", "PID_NOT_MANAGED", "ROOT_PROCESS_ACTION_DENIED", "PROCESS_ACTION_FAILED":
			c.JSON(http.StatusConflict, gin.H{"error": mpErr.Code, "message": mpErr.Error()})
		default:
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": mpErr.Code, "message": mpErr.Error()})
		}
		return
	}
	if errors.Is(err, service.ErrNodeOffline) {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "NODE_OFFLINE", "message": err.Error()})
		return
	}
	c.JSON(http.StatusServiceUnavailable, gin.H{"error": "PROCESS_UNAVAILABLE", "message": err.Error()})
}

type instanceCommandRequest struct {
	Command string `json:"command" binding:"required"`
}

// Command 向运行中的实例下发控制台命令。
// 仅对 RUNNING 实例生效，复用既有 SendCommand 委托；命令不改变实例状态。
func (h *InstanceHandler) Command(c *gin.Context) {
	if !requireNodes(c, "terminal.access", "instance.operate") || !requireUserTokenCapability(c, service.AgentCapabilityInstanceCommand) {
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}

	if !canAccessInstance(c, h.authz, id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}

	var req instanceCommandRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "请求参数错误"})
		return
	}

	if err := h.instanceSvc.SendCommand(id, req.Command); err != nil {
		switch {
		case errors.Is(err, service.ErrInstanceNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		case errors.Is(err, service.ErrInstanceNotRunning):
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "INSTANCE_NOT_RUNNING", "message": err.Error()})
		default:
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "COMMAND_FAILED", "message": err.Error()})
		}
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "已发送"})
}

// Metrics 获取实例指标。
func (h *InstanceHandler) Metrics(c *gin.Context) {
	id, err := parseID(c)
	if err != nil {
		return
	}

	if !canAccessInstance(c, h.authz, id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}

	metrics, err := h.instanceSvc.GetMetricsWithObservedRegions(c.Request.Context(), id, c.Query("observedRegions") == "true")
	if err != nil {
		// 切换到其他实例或页签时，浏览器会撤销未完成的指标请求。
		// 区分客户端离开和节点超时，仍在等待的客户端应收到真实的错误。
		if c.Request.Context().Err() == context.Canceled {
			c.AbortWithStatus(middleware.StatusClientClosedRequest)
			return
		}
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "METRICS_UNAVAILABLE", "message": "无法获取指标"})
		return
	}

	c.JSON(http.StatusOK, metrics)
}

// Env 获取实例运行时进程实际环境（环境变量下区）。
func (h *InstanceHandler) Env(c *gin.Context) {
	id, err := parseID(c)
	if err != nil {
		return
	}
	if !canAccessInstance(c, h.authz, id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}
	data, err := h.instanceSvc.GetInstanceEnv(id)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "ENV_UNAVAILABLE", "message": "无法获取运行时环境"})
		return
	}
	c.JSON(http.StatusOK, data)
}

// RegisterRoutes 注册实例路由。
func (h *InstanceHandler) RegisterRoutes(rg *gin.RouterGroup) {
	instances := rg.Group("/instances")
	{
		instances.GET("", h.List)
		// 静态段与 /:id 同级共存（gin v1.12 支持）：分页搜索 + 维度聚合。
		instances.GET("/search", h.Search)
		instances.GET("/aggregate", h.Aggregate)
		instances.GET("/filter-options", h.FilterOptions)
		instances.POST("", h.Create)
		instances.GET("/:id", h.Get)
		instances.PUT("/:id", h.Update)
		instances.DELETE("/:id", h.Delete)
		instances.POST("/:id/start", h.Start)
		instances.POST("/:id/stop", h.Stop)
		instances.POST("/:id/restart", h.Restart)
		instances.POST("/:id/kill", h.Kill)
		instances.POST("/:id/recheck", h.Recheck)
		instances.POST("/:id/adopt-runtime", h.AdoptRuntime)
		// adopt-inplace：只登记现有进程，**不重启**（就地导入的服已在 tmux/systemd 下跑着）。
		// 与 adopt-runtime（先停后启）是两个语义，不能混为一个端点。
		instances.POST("/:id/adopt-inplace", h.AdoptInPlaceRuntime)
		instances.GET("/:id/processes/:pid", h.ProcessDetail)
		instances.POST("/:id/processes/:pid/actions", h.ProcessAction)
		instances.POST("/:id/command", h.Command)
		instances.GET("/:id/metrics", h.Metrics)
		instances.GET("/:id/env", h.Env)
		// 开服时刻采集：读实例内 VariableManager 的 config.yml。
		// 「开服第 N 天」类活动要靠它才能换算成公历日期。
	}
}

// canAccessInstance 校验当前用户能否访问指定实例，失败或出错均返回 false。
func canAccessInstance(c *gin.Context, authz *service.AuthzService, instanceID uint) bool {
	access := getAccess(c)
	if access == nil {
		return false
	}
	ok, err := authz.CanAccessInstance(access, instanceID)
	if err != nil {
		return false
	}
	return ok
}

// canManageInstance 校验当前用户能否管理（写/删除）指定实例。
func canManageInstance(c *gin.Context, authz *service.AuthzService, instanceID uint) bool {
	access := getAccess(c)
	if access == nil {
		return false
	}
	ok, err := authz.CanManageInstance(access, instanceID)
	if err != nil {
		return false
	}
	return ok
}

// canManageInstanceLaunchSpec 校验当前用户可修改实例的启动命令和环境变量等高风险启动规格。
func canManageInstanceLaunchSpec(c *gin.Context, authz *service.AuthzService, instanceID uint) bool {
	access := getAccess(c)
	if access == nil {
		return false
	}
	ok, err := authz.CanManageInstanceLaunchSpec(access, instanceID)
	if err != nil {
		return false
	}
	return ok
}

// accessibleGroupIDs 将授权上下文中的可访问组集合转为切片。
func accessibleGroupIDs(access *service.UserAccess) []uint {
	ids := make([]uint, 0, len(access.AccessibleGroups))
	for id := range access.AccessibleGroups {
		ids = append(ids, id)
	}
	return ids
}
