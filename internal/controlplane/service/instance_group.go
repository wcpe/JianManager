package service

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// maxMarkerRunes 分组标记最大字符数（与 varchar(16) 对齐，按字符而非字节计）。
const maxMarkerRunes = 16

// 实例组织分组树相关错误。
var (
	ErrInstanceGroupNotFound       = errors.New("实例分组不存在")
	ErrInstanceGroupParentNotFound = errors.New("父分组不存在")
	ErrInstanceGroupOrder          = errors.New("仅能在同级分组之间调序，请刷新目录后重试")
	ErrInstanceGroupCycle          = errors.New("移动会形成环（不能移到自身或子孙下）")
	ErrInstanceGroupNotEmpty       = errors.New("分组非空，请先清空子分组与成员")
	ErrInstanceGroupMarkerTooLong  = errors.New("分组标记过长（最多 16 个字符）")
	ErrInstanceGroupMergeSame      = errors.New("源分组与目标分组不能相同")
	ErrInstanceGroupHasLayers      = errors.New("分组仍有配置层，请先迁移或移除对应配置层（含回收站中的配置）")
)

// InstanceGroupService 管理「实例组织分组树」：
// 自引用邻接表的多级嵌套分组 + 实例 M:N，仅供组织归类、折叠、批量运维，
// 与用户组（RBAC/配额）、网络群组（部署）三者正交，仅 CP 读写。
type InstanceGroupService struct {
	db *gorm.DB
}

// NewInstanceGroupService 创建实例组织分组服务。
func NewInstanceGroupService(db *gorm.DB) *InstanceGroupService {
	return &InstanceGroupService{db: db}
}

// InstanceGroupNodeView 树视图中的一个分组节点：基础字段 + 子树聚合（去重）实例数
// + 直接挂载的实例 ID（：供列表页 groupTree 维度一次取数做「实例→组」映射，避免 per-group N+1）。
type InstanceGroupNodeView struct {
	ID            uint   `json:"id"`
	UUID          string `json:"uuid"`
	Name          string `json:"name"`
	ParentID      *uint  `json:"parentId"`
	Sort          int    `json:"sort"`
	Marker        string `json:"marker"`
	InstanceCount int    `json:"instanceCount"`
	// MemberInstanceIDs 该组**直接**挂载（不含后代）的实例 ID；空组为 []。
	MemberInstanceIDs []uint `json:"memberInstanceIds"`
}

// InstanceGroupMemberView 分组成员实例概要。
type InstanceGroupMemberView struct {
	InstanceID uint                 `json:"instanceId"`
	Name       string               `json:"name"`
	Role       model.InstanceRole   `json:"role"`
	NodeID     uint                 `json:"nodeId"`
	Status     model.InstanceStatus `json:"status"`
}

// wouldCreateCycle 判断把 nodeID 的父设为 newParentID 是否会形成环。
// 成环条件：newParentID 等于 nodeID 自身，或 newParentID 在 nodeID 的子孙集合内。
// 纯函数（不查 DB），便于表驱动测试；newParentID==nil（移到根）恒不成环。
// 若 newParentID 指向不存在的节点，本函数按「不成环」返回，存在性由调用方单独校验。
func wouldCreateCycle(nodes []model.InstanceGroupNode, nodeID uint, newParentID *uint) bool {
	if newParentID == nil {
		return false
	}
	if *newParentID == nodeID {
		return true
	}
	// 收集 nodeID 的全部子孙（含自身），新父落在其中即成环。
	childrenOf := map[uint][]uint{}
	for _, n := range nodes {
		if n.ParentID != nil {
			childrenOf[*n.ParentID] = append(childrenOf[*n.ParentID], n.ID)
		}
	}
	descendants := map[uint]struct{}{nodeID: {}}
	stack := []uint{nodeID}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, child := range childrenOf[cur] {
			if _, seen := descendants[child]; seen {
				continue
			}
			descendants[child] = struct{}{}
			stack = append(stack, child)
		}
	}
	_, inSubtree := descendants[*newParentID]
	return inSubtree
}

// subtreeCounts 计算每个节点的「子树聚合（去重）实例数」。
// memberInstanceIDs 为「节点直接挂载的实例 ID 列表」；返回每个节点子树（含自身及所有后代）
// 去重后的实例总数。同一实例在同一子树内（无论挂在祖先还是后代、是否重复）只计一次。
// 纯函数（不查 DB），便于表驱动测试。
func subtreeCounts(nodes []model.InstanceGroupNode, memberInstanceIDs map[uint][]uint) map[uint]int {
	childrenOf := map[uint][]uint{}
	idSet := map[uint]struct{}{}
	for _, n := range nodes {
		idSet[n.ID] = struct{}{}
		if n.ParentID != nil {
			childrenOf[*n.ParentID] = append(childrenOf[*n.ParentID], n.ID)
		}
	}

	// 后序累积每个子树的去重实例集合。用显式栈避免深树递归。
	subtreeSet := map[uint]map[uint]struct{}{}
	var build func(id uint) map[uint]struct{}
	build = func(id uint) map[uint]struct{} {
		if s, ok := subtreeSet[id]; ok {
			return s
		}
		s := map[uint]struct{}{}
		for _, iid := range memberInstanceIDs[id] {
			s[iid] = struct{}{}
		}
		for _, child := range childrenOf[id] {
			for iid := range build(child) {
				s[iid] = struct{}{}
			}
		}
		subtreeSet[id] = s
		return s
	}

	counts := make(map[uint]int, len(nodes))
	for id := range idSet {
		counts[id] = len(build(id))
	}
	return counts
}

// loadNodes 加载全部分组节点（未软删），用于纯函数树运算。
func (s *InstanceGroupService) loadNodes() ([]model.InstanceGroupNode, error) {
	var nodes []model.InstanceGroupNode
	if err := s.db.Order("sort asc, id asc").Find(&nodes).Error; err != nil {
		return nil, fmt.Errorf("查询实例分组失败: %w", err)
	}
	return nodes, nil
}

// memberIDsByGroup 返回 group_id → 该组直接挂载的实例 ID 列表（仅含仍存在的实例）。
func (s *InstanceGroupService) memberIDsByGroup() (map[uint][]uint, error) {
	type row struct {
		GroupID    uint
		InstanceID uint
	}
	var rows []row
	// JOIN instances 过滤悬空成员（实例已删但成员关系残留），保证计数不虚高。
	if err := s.db.Model(&model.InstanceGroupMember{}).
		Select("instance_group_members.group_id, instance_group_members.instance_id").
		Joins("JOIN instances ON instances.id = instance_group_members.instance_id AND instances.deleted_at IS NULL").
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("查询分组成员失败: %w", err)
	}
	out := map[uint][]uint{}
	for _, r := range rows {
		out[r.GroupID] = append(out[r.GroupID], r.InstanceID)
	}
	return out, nil
}

// Tree 返回分组树（扁平节点列表，含每节点子树聚合去重实例数）。
// 前端据 parentId 自行重建层级；排序按 sort,id。
func (s *InstanceGroupService) Tree() ([]InstanceGroupNodeView, error) {
	nodes, err := s.loadNodes()
	if err != nil {
		return nil, err
	}
	members, err := s.memberIDsByGroup()
	if err != nil {
		return nil, err
	}
	counts := subtreeCounts(nodes, members)
	out := make([]InstanceGroupNodeView, 0, len(nodes))
	for _, n := range nodes {
		direct := members[n.ID]
		if direct == nil {
			direct = []uint{}
		}
		out = append(out, InstanceGroupNodeView{
			ID:                n.ID,
			UUID:              n.UUID,
			Name:              n.Name,
			ParentID:          n.ParentID,
			Sort:              n.Sort,
			Marker:            n.Marker,
			InstanceCount:     counts[n.ID],
			MemberInstanceIDs: direct,
		})
	}
	return out, nil
}

// Create 新建分组节点。parentID 为 nil 建根分组，非 nil 时父必须存在。
// 新节点 sort 取同级末尾（现有同级最大 sort + 1），追加在末尾。
func (s *InstanceGroupService) Create(name string, parentID *uint) (*model.InstanceGroupNode, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("分组名不能为空")
	}
	if parentID != nil {
		if _, err := s.get(*parentID); err != nil {
			if errors.Is(err, ErrInstanceGroupNotFound) {
				return nil, ErrInstanceGroupParentNotFound
			}
			return nil, err
		}
	}
	node := &model.InstanceGroupNode{Name: name, ParentID: parentID, Sort: s.nextSort(parentID)}
	if err := s.db.Create(node).Error; err != nil {
		return nil, fmt.Errorf("创建分组失败: %w", err)
	}
	return node, nil
}

// normalizeMarker 规范化分组标记：去首尾空白后校验长度；空串表示清除标记。
func normalizeMarker(marker string) (string, error) {
	m := strings.TrimSpace(marker)
	if utf8.RuneCountInString(m) > maxMarkerRunes {
		return "", ErrInstanceGroupMarkerTooLong
	}
	return m, nil
}

// UpdateGroup 统一更新分组：改名、移动父节点（防环）与设置/清除标记。
//   - name != nil：改名（去空白后不能为空）。
//   - parentID != nil：本次要改父；*parentID == nil 表示移到根，*parentID != nil 表示移到该父下。
//     parentID == nil（外层）表示「不改父」；移动后按新同级末尾规则重排 sort。
//   - marker != nil：设置标记；去空白后为空串表示清除标记；超过 16 个字符拒绝。
func (s *InstanceGroupService) UpdateGroup(id uint, name *string, parentID **uint, marker *string) (*model.InstanceGroupNode, error) {
	if _, err := s.get(id); err != nil {
		return nil, err
	}

	updates := map[string]interface{}{}
	if name != nil {
		nm := strings.TrimSpace(*name)
		if nm == "" {
			return nil, fmt.Errorf("分组名不能为空")
		}
		updates["name"] = nm
	}
	if marker != nil {
		m, err := normalizeMarker(*marker)
		if err != nil {
			return nil, err
		}
		updates["marker"] = m
	}
	if parentID != nil {
		newParent := *parentID // 可能为 nil（移到根）
		if newParent != nil {
			// 目标父必须存在
			if _, err := s.get(*newParent); err != nil {
				if errors.Is(err, ErrInstanceGroupNotFound) {
					return nil, ErrInstanceGroupParentNotFound
				}
				return nil, err
			}
		}
		nodes, err := s.loadNodes()
		if err != nil {
			return nil, err
		}
		if wouldCreateCycle(nodes, id, newParent) {
			return nil, ErrInstanceGroupCycle
		}
		// gorm Updates(map) 对 nil 值会跳过，故移到根需显式写 NULL。
		updates["parent_id"] = newParent
		updates["sort"] = s.nextSort(newParent)
	}

	if len(updates) > 0 {
		if err := s.db.Model(&model.InstanceGroupNode{}).Where("id = ?", id).Updates(updates).Error; err != nil {
			return nil, fmt.Errorf("更新分组失败: %w", err)
		}
	}
	return s.get(id)
}

// Update 改名和/或移动父节点（保留旧签名，供 MCP 与既有调用方使用；标记改动走 UpdateGroup）。
func (s *InstanceGroupService) Update(id uint, name *string, parentID **uint) (*model.InstanceGroupNode, error) {
	return s.UpdateGroup(id, name, parentID, nil)
}

// InstanceGroupMergeResult 分组归并结果摘要。
type InstanceGroupMergeResult struct {
	SourceGroupID    uint `json:"sourceGroupId"`
	TargetGroupID    uint `json:"targetGroupId"`
	MovedMembers     int  `json:"movedMembers"`     // 源直接成员中真正新增到目标的实例数（目标已有则去重跳过）
	DuplicateMembers int  `json:"duplicateMembers"` // 源与目标重复、合并时去重的成员数
	MovedChildren    int  `json:"movedChildren"`    // 迁移到目标末尾的源子分组数
}

// Merge 把源分组整体归并进目标分组：源直接成员加入目标（幂等去重）、
// 源子分组挂到目标末尾并按 sort,id 重排 sort、最后软删源组；实例本身不受影响。
// 校验：源与目标都必须存在且不同；目标不能位于源子树内（否则形成环）。
// 整个过程在单个事务内完成，任一步失败全部回滚。
func (s *InstanceGroupService) Merge(sourceID, targetID uint) (*InstanceGroupMergeResult, error) {
	if sourceID == targetID {
		return nil, ErrInstanceGroupMergeSame
	}
	res := &InstanceGroupMergeResult{SourceGroupID: sourceID, TargetGroupID: targetID}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		// 源与目标都必须存在（未软删）。
		var source model.InstanceGroupNode
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&source, sourceID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrInstanceGroupNotFound
			}
			return fmt.Errorf("查询源分组失败: %w", err)
		}
		var target model.InstanceGroupNode
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&target, targetID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrInstanceGroupNotFound
			}
			return fmt.Errorf("查询目标分组失败: %w", err)
		}

		// 防环：目标不能在源子树内（目标为源自身已在上方拦截）。
		var nodes []model.InstanceGroupNode
		if err := tx.Order("sort asc, id asc").Find(&nodes).Error; err != nil {
			return fmt.Errorf("查询实例分组失败: %w", err)
		}
		targetIDCopy := targetID
		if wouldCreateCycle(nodes, sourceID, &targetIDCopy) {
			return fmt.Errorf("%w: 目标分组不能位于源分组的子树内", ErrInstanceGroupCycle)
		}

		// 层历史绑定源组，强行改挂会与目标组的覆盖顺序、版本号产生歧义。
		if err := checkGroupLayers(tx, sourceID); err != nil {
			return err
		}

		// 1) 源直接成员迁移到目标：目标已有同实例则去重（删除源侧关系），否则改挂目标。
		var sourceMembers []model.InstanceGroupMember
		if err := tx.Where("group_id = ?", sourceID).Order("id asc").Find(&sourceMembers).Error; err != nil {
			return fmt.Errorf("查询源分组成员失败: %w", err)
		}
		var targetInstanceIDs []uint
		if err := tx.Model(&model.InstanceGroupMember{}).Where("group_id = ?", targetID).
			Pluck("instance_id", &targetInstanceIDs).Error; err != nil {
			return fmt.Errorf("查询目标分组成员失败: %w", err)
		}
		existing := make(map[uint]struct{}, len(targetInstanceIDs))
		for _, iid := range targetInstanceIDs {
			existing[iid] = struct{}{}
		}
		for _, m := range sourceMembers {
			if _, dup := existing[m.InstanceID]; dup {
				if err := tx.Delete(&model.InstanceGroupMember{}, m.ID).Error; err != nil {
					return fmt.Errorf("清理重复分组成员失败: %w", err)
				}
				res.DuplicateMembers++
				continue
			}
			if err := tx.Model(&model.InstanceGroupMember{}).Where("id = ?", m.ID).
				Update("group_id", targetID).Error; err != nil {
				return fmt.Errorf("迁移分组成员失败: %w", err)
			}
			existing[m.InstanceID] = struct{}{}
			res.MovedMembers++
		}

		// 2) 源子分组挂到目标末尾：按源内 sort,id 顺序排列，紧接目标现有子分组之后重排 sort。
		var sourceChildren []model.InstanceGroupNode
		if err := tx.Where("parent_id = ?", sourceID).Order("sort asc, id asc").Find(&sourceChildren).Error; err != nil {
			return fmt.Errorf("查询源子分组失败: %w", err)
		}
		if len(sourceChildren) > 0 {
			var maxSort *int
			// 若源本身是目标的直接子分组，计算目标末尾时排除即将软删的源节点。
			if err := tx.Model(&model.InstanceGroupNode{}).Select("MAX(sort)").
				Where("parent_id = ? AND id <> ?", targetID, sourceID).Scan(&maxSort).Error; err != nil {
				return fmt.Errorf("计算目标子分组排序失败: %w", err)
			}
			baseSort := 0
			if maxSort != nil {
				baseSort = *maxSort + 1
			}
			for i := range sourceChildren {
				if err := tx.Model(&model.InstanceGroupNode{}).Where("id = ?", sourceChildren[i].ID).
					Updates(map[string]interface{}{"parent_id": targetID, "sort": baseSort + i}).Error; err != nil {
					return fmt.Errorf("迁移子分组失败: %w", err)
				}
			}
			res.MovedChildren = len(sourceChildren)
		}

		// 3) 软删源组（成员与子分组已迁走，实例本身不受影响）。
		if err := tx.Delete(&model.InstanceGroupNode{}, sourceID).Error; err != nil {
			return fmt.Errorf("删除源分组失败: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// checkGroupLayers 同时保护活动配置和回收站中将来仍可还原的配置。
func checkGroupLayers(tx *gorm.DB, id uint) error {
	var count int64
	if err := tx.Model(&model.ConfigLayerVersion{}).
		Where("scope_level = ? AND scope_ref_id = ?", model.ConfigScopeGroup, id).
		Count(&count).Error; err != nil {
		return fmt.Errorf("检查分组配置层失败: %w", err)
	}
	if count > 0 {
		return ErrInstanceGroupHasLayers
	}
	return nil
}

// Delete 仅软删没有成员、子节点或配置层的分组。
func (s *InstanceGroupService) Delete(id uint) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&model.InstanceGroupNode{}, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrInstanceGroupNotFound
			}
			return err
		}
		var childCount int64
		if err := tx.Model(&model.InstanceGroupNode{}).Where("parent_id = ?", id).Count(&childCount).Error; err != nil {
			return fmt.Errorf("检查子分组失败: %w", err)
		}
		if childCount > 0 {
			return ErrInstanceGroupNotEmpty
		}
		var memberCount int64
		if err := tx.Model(&model.InstanceGroupMember{}).Where("group_id = ?", id).Count(&memberCount).Error; err != nil {
			return fmt.Errorf("检查分组成员失败: %w", err)
		}
		if memberCount > 0 {
			return ErrInstanceGroupNotEmpty
		}
		if err := checkGroupLayers(tx, id); err != nil {
			return err
		}
		return tx.Delete(&model.InstanceGroupNode{}, id).Error
	})
}

// PlaceBefore 只调整同级次序。锚点为零表示末尾。按原有 sort,id 排序后重新编号，
// 可同时处理老数据中间断或重复的序号。所有写入在同一个事务中完成。
func (s *InstanceGroupService) PlaceBefore(id, before uint) (*model.InstanceGroupNode, error) {
	if id == before {
		return nil, ErrInstanceGroupOrder
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var current model.InstanceGroupNode
		if err := tx.First(&current, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrInstanceGroupNotFound
			}
			return err
		}
		group := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Order("sort,id")
		if current.ParentID == nil {
			group = group.Where("parent_id IS NULL")
		} else {
			group = group.Where("parent_id = ?", *current.ParentID)
		}
		var items []model.InstanceGroupNode
		if err := group.Find(&items).Error; err != nil {
			return err
		}
		order := make([]model.InstanceGroupNode, 0, len(items))
		found := false
		pos := -1
		for _, item := range items {
			if item.ID == id {
				current = item
				found = true
				continue
			}
			if item.ID == before {
				pos = len(order)
			}
			order = append(order, item)
		}
		if !found || (pos < 0 && before != 0) {
			return ErrInstanceGroupOrder
		}
		if pos < 0 {
			pos = len(order)
		}
		order = append(order, current)
		copy(order[pos+1:], order[pos:len(order)-1])
		order[pos] = current
		for index, item := range order {
			if item.Sort == index {
				continue
			}
			if err := tx.Model(&model.InstanceGroupNode{}).Where("id = ?", item.ID).Update("sort", index).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.get(id)
}

// AddMembers 将实例批量加入分组（幂等：已存在或不存在的实例跳过）。返回新增数与最新成员视图。
func (s *InstanceGroupService) AddMembers(id uint, instanceIDs []uint) (int, []InstanceGroupMemberView, error) {
	var members []InstanceGroupMemberView
	var added int
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if _, err := NewInstanceGroupService(tx.Clauses(clause.Locking{Strength: "UPDATE"})).get(id); err != nil {
			return err
		}
		// 按请求顺序去重。单次查出可加入的实例，避免每个目标都单独查实例和成员表。
		var ids []uint
		if len(instanceIDs) > 0 {
			existing := tx.Model(&model.InstanceGroupMember{}).Select("instance_id").Where("group_id = ?", id)
			if err := tx.Model(&model.Instance{}).Where("id IN ? AND id NOT IN (?)", instanceIDs, existing).
				Pluck("id", &ids).Error; err != nil {
				return fmt.Errorf("查询待加入实例失败: %w", err)
			}
		}
		available := make(map[uint]bool, len(ids))
		for _, iid := range ids {
			available[iid] = true
		}
		rows := make([]model.InstanceGroupMember, 0, len(ids))
		for _, iid := range instanceIDs {
			if available[iid] {
				rows = append(rows, model.InstanceGroupMember{GroupID: id, InstanceID: iid})
				delete(available, iid)
			}
		}
		if len(rows) > 0 {
			result := tx.CreateInBatches(&rows, 200)
			if result.Error != nil {
				return fmt.Errorf("加入分组失败: %w", result.Error)
			}
			added = int(result.RowsAffected)
		}
		var err error
		members, err = NewInstanceGroupService(tx).directMembers(id)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return added, members, nil
}

// RemoveMembers 从分组批量移除实例（不影响实例本身）。返回最新成员视图前先校验组存在。
func (s *InstanceGroupService) RemoveMembers(id uint, instanceIDs []uint) error {
	if _, err := s.get(id); err != nil {
		return err
	}
	if len(instanceIDs) == 0 {
		return nil
	}
	return s.db.Where("group_id = ? AND instance_id IN ?", id, instanceIDs).
		Delete(&model.InstanceGroupMember{}).Error
}

// Members 返回某分组直接挂载的成员实例概要（不含子组成员；悬空成员跳过）。
func (s *InstanceGroupService) Members(id uint) ([]InstanceGroupMemberView, error) {
	if _, err := s.get(id); err != nil {
		return nil, err
	}
	return s.directMembers(id)
}

func (s *InstanceGroupService) directMembers(id uint) ([]InstanceGroupMemberView, error) {
	views := make([]InstanceGroupMemberView, 0)
	err := s.db.Model(&model.InstanceGroupMember{}).
		Select("instance_group_members.instance_id, instances.name, instances.role, instances.node_id, instances.status").
		Joins("JOIN instances ON instances.id = instance_group_members.instance_id AND instances.deleted_at IS NULL").
		Where("instance_group_members.group_id = ?", id).
		Order("instance_group_members.id ASC").Scan(&views).Error
	if err != nil {
		return nil, fmt.Errorf("查询分组成员失败: %w", err)
	}
	return views, nil
}

// SubtreeInstanceIDs 返回某分组「子树（含自身及所有后代）去重后的实例 ID 集合」，
// 供按组（含子树）筛选实例用。组不存在返回错误。
func (s *InstanceGroupService) SubtreeInstanceIDs(id uint) ([]uint, error) {
	groupIDs, err := s.subtreeGroupIDs(id)
	if err != nil {
		return nil, err
	}
	var instanceIDs []uint
	if err := s.db.Model(&model.InstanceGroupMember{}).
		Joins("JOIN instances ON instances.id = instance_group_members.instance_id AND instances.deleted_at IS NULL").
		Where("instance_group_members.group_id IN ?", groupIDs).
		Distinct().
		Pluck("instance_group_members.instance_id", &instanceIDs).Error; err != nil {
		return nil, fmt.Errorf("查询子树实例集合失败: %w", err)
	}
	return instanceIDs, nil
}

func (s *InstanceGroupService) subtreeGroupIDs(id uint) ([]uint, error) {
	var nodes []model.InstanceGroupNode
	if err := s.db.Select("id", "parent_id").Find(&nodes).Error; err != nil {
		return nil, fmt.Errorf("查询分组目录失败: %w", err)
	}
	found := false
	childrenOf := make(map[uint][]uint)
	for _, node := range nodes {
		if node.ID == id {
			found = true
		}
		if node.ParentID != nil {
			childrenOf[*node.ParentID] = append(childrenOf[*node.ParentID], node.ID)
		}
	}
	if !found {
		return nil, ErrInstanceGroupNotFound
	}
	inSubtree := map[uint]struct{}{id: {}}
	stack := []uint{id}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, child := range childrenOf[cur] {
			if _, seen := inSubtree[child]; seen {
				continue
			}
			inSubtree[child] = struct{}{}
			stack = append(stack, child)
		}
	}
	groupIDs := make([]uint, 0, len(inSubtree))
	for gid := range inSubtree {
		groupIDs = append(groupIDs, gid)
	}
	return groupIDs, nil
}

// nextSort 返回某父下新增节点的排序权重（同级最大 sort + 1，空级从 0 起）。
func (s *InstanceGroupService) nextSort(parentID *uint) int {
	var maxSort *int
	q := s.db.Model(&model.InstanceGroupNode{}).Select("MAX(sort)")
	if parentID == nil {
		q = q.Where("parent_id IS NULL")
	} else {
		q = q.Where("parent_id = ?", *parentID)
	}
	if err := q.Scan(&maxSort).Error; err != nil || maxSort == nil {
		return 0
	}
	return *maxSort + 1
}

// get 按 ID 取分组节点，不存在返回 ErrInstanceGroupNotFound。
func (s *InstanceGroupService) get(id uint) (*model.InstanceGroupNode, error) {
	var node model.InstanceGroupNode
	if err := s.db.First(&node, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrInstanceGroupNotFound
		}
		return nil, fmt.Errorf("查询分组失败: %w", err)
	}
	return &node, nil
}

// Get 按 ID 取分组节点（只读）；供上层解析目标名称等用途，例如 MCP destructive 精确确认。
func (s *InstanceGroupService) Get(id uint) (*model.InstanceGroupNode, error) {
	return s.get(id)
}
