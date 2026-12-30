package service

import (
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func newGroupTreeTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	// 关闭底层连接：共享内存库在最后一个连接关闭后才释放。不关就长期占着句柄，
	// 整包跑时累积数百个未释放的库，后续用例的 AutoMigrate（要写锁）会长时间等锁
	// ——表现为「单个用例秒过、整包随机卡住」，且每次卡住的用例都不一样。
	if sqlDB, derr := db.DB(); derr == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	require.NoError(t, db.AutoMigrate(
		&model.Instance{},
		&model.InstanceGroupNode{},
		&model.InstanceGroupMember{},
		&model.ConfigLayerVersion{},
	))
	return db
}

func TestInstanceGroup_TreeCRUD(t *testing.T) {
	db := newGroupTreeTestDB(t)
	svc := NewInstanceGroupService(db)

	// 建根组
	root, err := svc.Create("亚洲区", nil)
	require.NoError(t, err)
	require.NotEmpty(t, root.UUID)
	require.Nil(t, root.ParentID)

	// 嵌套子组
	child, err := svc.Create("生存", &root.ID)
	require.NoError(t, err)
	require.Equal(t, root.ID, *child.ParentID)

	// 父不存在 → 拒绝
	_, err = svc.Create("孤儿", uptr(9999))
	require.ErrorIs(t, err, ErrInstanceGroupParentNotFound)

	// 改名
	updated, err := svc.Update(child.ID, strptr("生存服"), nil)
	require.NoError(t, err)
	require.Equal(t, "生存服", updated.Name)

	// 树视图：两个节点，子树计数初始为 0
	tree, err := svc.Tree()
	require.NoError(t, err)
	require.Len(t, tree, 2)
}

func TestInstanceGroup_MoveCyclePrevention(t *testing.T) {
	db := newGroupTreeTestDB(t)
	svc := NewInstanceGroupService(db)

	a, err := svc.Create("A", nil)
	require.NoError(t, err)
	b, err := svc.Create("B", &a.ID)
	require.NoError(t, err)

	// 把 A 移到其子 B 下 = 成环 → 拒绝
	_, err = svc.Update(a.ID, nil, ptrParent(b.ID))
	require.ErrorIs(t, err, ErrInstanceGroupCycle)

	// 把 A 移到自身下 = 成环 → 拒绝
	_, err = svc.Update(a.ID, nil, ptrParent(a.ID))
	require.ErrorIs(t, err, ErrInstanceGroupCycle)

	// 合法移动：B 移到根（清空父）
	moved, err := svc.Update(b.ID, nil, ptrParent(0))
	require.NoError(t, err)
	require.Nil(t, moved.ParentID)
}

func TestInstanceGroup_DeleteNonEmptyRejected(t *testing.T) {
	db := newGroupTreeTestDB(t)
	svc := NewInstanceGroupService(db)

	root, err := svc.Create("根", nil)
	require.NoError(t, err)

	// 有子组 → 拒删
	child, err := svc.Create("子", &root.ID)
	require.NoError(t, err)
	require.ErrorIs(t, svc.Delete(root.ID), ErrInstanceGroupNotEmpty)

	// 删空子组成功
	require.NoError(t, svc.Delete(child.ID))

	// 有成员 → 拒删
	inst := mkRoleInstance(t, db, "srv-1", model.InstanceRoleBackend)
	_, _, err = svc.AddMembers(root.ID, []uint{inst.ID})
	require.NoError(t, err)
	require.ErrorIs(t, svc.Delete(root.ID), ErrInstanceGroupNotEmpty)

	// 清空成员后可删
	require.NoError(t, svc.RemoveMembers(root.ID, []uint{inst.ID}))
	require.NoError(t, svc.Delete(root.ID))

	// 删组不删实例
	var instCount int64
	db.Model(&model.Instance{}).Where("id = ?", inst.ID).Count(&instCount)
	require.Equal(t, int64(1), instCount)
}

func TestInstanceGroup_QueryResolvesScopeOnce(t *testing.T) {
	db := newGroupTreeTestDB(t)
	root, err := NewInstanceGroupService(db).Create("root", nil)
	require.NoError(t, err)
	reads := 0
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:count_group_reads", func(tx *gorm.DB) {
		if tx.Statement.Table == "instance_group_nodes" {
			reads++
		}
	}))
	svc := NewInstanceService(db, nil, nil)
	t.Cleanup(svc.Shutdown)
	filter := InstanceSearchParams{InstanceGroupID: &root.ID}
	_, err = svc.AggregateInstances(nil, filter)
	require.NoError(t, err)
	require.Equal(t, 1, reads)
	reads = 0
	_, _, err = svc.SearchInstances(nil, filter)
	require.NoError(t, err)
	require.Equal(t, 1, reads)
}

func TestInstanceGroup_AddMembersRollsBackOnError(t *testing.T) {
	db := newGroupTreeTestDB(t)
	svc := NewInstanceGroupService(db)
	group, err := svc.Create("test", nil)
	require.NoError(t, err)
	a := mkRoleInstance(t, db, "srv-a", model.InstanceRoleBackend)
	b := mkRoleInstance(t, db, "srv-b", model.InstanceRoleBackend)

	require.NoError(t, db.Exec(`CREATE TRIGGER reject_pair BEFORE INSERT ON instance_group_members
		WHEN NEW.instance_id = 2 BEGIN SELECT RAISE(ABORT, 'test storage failure'); END`).Error)
	require.Equal(t, uint(2), b.ID)
	added, members, err := svc.AddMembers(group.ID, []uint{a.ID, b.ID})
	require.ErrorContains(t, err, "test storage failure")
	require.Zero(t, added)
	require.Empty(t, members)
	remaining, err := svc.Members(group.ID)
	require.NoError(t, err)
	require.Empty(t, remaining)
}

func TestInstanceGroup_MembersMNAndDedupCount(t *testing.T) {
	db := newGroupTreeTestDB(t)
	svc := NewInstanceGroupService(db)

	root, err := svc.Create("根", nil)
	require.NoError(t, err)
	leaf, err := svc.Create("叶", &root.ID)
	require.NoError(t, err)

	i1 := mkRoleInstance(t, db, "s1", model.InstanceRoleBackend)
	i2 := mkRoleInstance(t, db, "s2", model.InstanceRoleBackend)

	// 加成员：去重 + 跳过不存在实例
	added, _, err := svc.AddMembers(leaf.ID, []uint{i1.ID, i2.ID, i1.ID, 9999})
	require.NoError(t, err)
	require.Equal(t, 2, added)

	// 一实例可属多组（M:N）：i1 也加入 root
	added, _, err = svc.AddMembers(root.ID, []uint{i1.ID})
	require.NoError(t, err)
	require.Equal(t, 1, added)

	// 子树聚合去重：root 子树含 {i1(root), i1+i2(leaf)} → 去重后 2；leaf 自身 2
	tree, err := svc.Tree()
	require.NoError(t, err)
	counts := map[uint]int{}
	direct := map[uint][]uint{}
	for _, n := range tree {
		counts[n.ID] = n.InstanceCount
		direct[n.ID] = n.MemberInstanceIDs
	}
	require.Equal(t, 2, counts[root.ID])
	require.Equal(t, 2, counts[leaf.ID])

	// 树视图同时透出「直接挂载」成员 id（非子树），供列表页 groupTree 维度一次取数。
	require.ElementsMatch(t, []uint{i1.ID}, direct[root.ID])
	require.ElementsMatch(t, []uint{i1.ID, i2.ID}, direct[leaf.ID])

	// 移除成员
	require.NoError(t, svc.RemoveMembers(leaf.ID, []uint{i2.ID}))
	members, err := svc.Members(leaf.ID)
	require.NoError(t, err)
	require.Len(t, members, 1)
}

// TestInstanceGroup_UpdateGroupMarker 覆盖 marker 设置/清除/超长校验、
// 与改名/移动的组合语义，以及旧 Update 签名兼容与防环不回写。
func TestInstanceGroup_UpdateGroupMarker(t *testing.T) {
	db := newGroupTreeTestDB(t)
	svc := NewInstanceGroupService(db)

	root, err := svc.Create("亚洲区", nil)
	require.NoError(t, err)
	child, err := svc.Create("生存", &root.ID)
	require.NoError(t, err)

	// 设置标记，树视图透出；未设置节点默认为空串
	got, err := svc.UpdateGroup(child.ID, nil, nil, strptr("star"))
	require.NoError(t, err)
	require.Equal(t, "star", got.Marker)
	tree, err := svc.Tree()
	require.NoError(t, err)
	markers := map[uint]string{}
	for _, n := range tree {
		markers[n.ID] = n.Marker
	}
	require.Equal(t, "star", markers[child.ID])
	require.Equal(t, "", markers[root.ID])

	// 改名但 marker=nil：标记保持不变
	got, err = svc.UpdateGroup(child.ID, strptr("生存服"), nil, nil)
	require.NoError(t, err)
	require.Equal(t, "生存服", got.Name)
	require.Equal(t, "star", got.Marker)

	// 旧 Update 签名仍可用且不覆盖 marker
	got, err = svc.Update(child.ID, strptr("生存服2"), nil)
	require.NoError(t, err)
	require.Equal(t, "生存服2", got.Name)
	require.Equal(t, "star", got.Marker)

	// 超长标记（17 字符）拒绝；16 字符允许
	_, err = svc.UpdateGroup(child.ID, nil, nil, strptr(strings.Repeat("a", 17)))
	require.ErrorIs(t, err, ErrInstanceGroupMarkerTooLong)
	got, err = svc.UpdateGroup(child.ID, nil, nil, strptr(strings.Repeat("a", 16)))
	require.NoError(t, err)
	require.Equal(t, strings.Repeat("a", 16), got.Marker)

	// 空字符串（含纯空白）清除标记
	got, err = svc.UpdateGroup(child.ID, nil, nil, strptr("   "))
	require.NoError(t, err)
	require.Equal(t, "", got.Marker)

	// 移动 + 设置标记一次完成；成环拒绝时不得写入标记
	_, err = svc.UpdateGroup(root.ID, nil, ptrParent(child.ID), strptr("x"))
	require.ErrorIs(t, err, ErrInstanceGroupCycle)
	reloaded, err := svc.Get(root.ID)
	require.NoError(t, err)
	require.Equal(t, "", reloaded.Marker)

	// 合法移动并设置标记：移到根后 sort 仍按新同级末尾规则分配
	moved, err := svc.UpdateGroup(child.ID, nil, ptrParent(0), strptr("icon"))
	require.NoError(t, err)
	require.Nil(t, moved.ParentID)
	require.Equal(t, "icon", moved.Marker)
}

// TestInstanceGroup_Merge_MembersChildrenAndCounts 覆盖成员并入（幂等去重）、
// 子分组挂到目标末尾并重排 sort、软删源组、子树计数与实例保留。
func TestInstanceGroup_Merge_MembersChildrenAndCounts(t *testing.T) {
	db := newGroupTreeTestDB(t)
	svc := NewInstanceGroupService(db)

	target, err := svc.Create("目标", nil)
	require.NoError(t, err)
	source, err := svc.Create("源", nil)
	require.NoError(t, err)

	// 目标已有子分组 t1 及直接成员 i2、i3
	t1, err := svc.Create("目标子1", &target.ID)
	require.NoError(t, err)
	i1 := mkRoleInstance(t, db, "m-1", model.InstanceRoleBackend)
	i2 := mkRoleInstance(t, db, "m-2", model.InstanceRoleBackend)
	i3 := mkRoleInstance(t, db, "m-3", model.InstanceRoleBackend)
	i4 := mkRoleInstance(t, db, "m-4", model.InstanceRoleBackend)
	_, _, err = svc.AddMembers(target.ID, []uint{i2.ID, i3.ID})
	require.NoError(t, err)

	// 源直接成员 i1、i2（i2 与目标重复，须去重）；再挂两个子分组 c1、c2，c2 下有孙分组
	_, _, err = svc.AddMembers(source.ID, []uint{i1.ID, i2.ID})
	require.NoError(t, err)
	c1, err := svc.Create("源子1", &source.ID)
	require.NoError(t, err)
	c2, err := svc.Create("源子2", &source.ID)
	require.NoError(t, err)
	gc, err := svc.Create("源孙", &c2.ID)
	require.NoError(t, err)
	_, _, err = svc.AddMembers(gc.ID, []uint{i4.ID})
	require.NoError(t, err)

	res, err := svc.Merge(source.ID, target.ID)
	require.NoError(t, err)
	require.Equal(t, source.ID, res.SourceGroupID)
	require.Equal(t, target.ID, res.TargetGroupID)
	require.Equal(t, 1, res.MovedMembers, "i1 应真正新增到目标")
	require.Equal(t, 1, res.DuplicateMembers, "i2 与目标重复应被去重")
	require.Equal(t, 2, res.MovedChildren)

	// 源组已软删，按 ID 查不到，树中不再出现
	_, err = svc.Get(source.ID)
	require.ErrorIs(t, err, ErrInstanceGroupNotFound)
	tree, err := svc.Tree()
	require.NoError(t, err)
	byID := map[uint]InstanceGroupNodeView{}
	for _, n := range tree {
		byID[n.ID] = n
	}
	_, sourceExists := byID[source.ID]
	require.False(t, sourceExists, "源分组应已从树中消失")

	// 目标直接成员 = 原有 i2、i3 + 迁移来的 i1，且无重复
	require.ElementsMatch(t, []uint{i1.ID, i2.ID, i3.ID}, byID[target.ID].MemberInstanceIDs)
	// 源组不再残留成员关系
	var leftover int64
	require.NoError(t, db.Model(&model.InstanceGroupMember{}).Where("group_id = ?", source.ID).Count(&leftover).Error)
	require.Equal(t, int64(0), leftover)

	// 子分组挂在目标末尾：位于 t1 之后且 sort 连续递增
	require.Equal(t, target.ID, *byID[c1.ID].ParentID)
	require.Equal(t, target.ID, *byID[c2.ID].ParentID)
	require.Equal(t, byID[t1.ID].Sort+1, byID[c1.ID].Sort)
	require.Equal(t, byID[t1.ID].Sort+2, byID[c2.ID].Sort)
	// 孙分组仍跟随 c2，成员随子树整体迁移
	require.Equal(t, c2.ID, *byID[gc.ID].ParentID)

	// 子树聚合计数：目标子树去重后含 i1..i4 共 4 个；c2 子树含 i4
	require.Equal(t, 4, byID[target.ID].InstanceCount)
	require.Equal(t, 1, byID[c2.ID].InstanceCount)

	// 实例本身保留，不被删除
	var instCount int64
	require.NoError(t, db.Model(&model.Instance{}).Where("id IN ?", []uint{i1.ID, i2.ID, i3.ID, i4.ID}).Count(&instCount).Error)
	require.Equal(t, int64(4), instCount)
}

// TestInstanceGroup_Merge_SourceChildOfTarget 源是目标的直接子分组时归并合法：
// 源自身从目标子列表移除，源子分组接在其余子分组之后。
func TestInstanceGroup_Merge_SourceChildOfTarget(t *testing.T) {
	db := newGroupTreeTestDB(t)
	svc := NewInstanceGroupService(db)

	target, err := svc.Create("目标", nil)
	require.NoError(t, err)
	t1, err := svc.Create("目标子1", &target.ID) // sort 0
	require.NoError(t, err)
	source, err := svc.Create("源", &target.ID) // sort 1
	require.NoError(t, err)
	c1, err := svc.Create("源子1", &source.ID) // sort 0
	require.NoError(t, err)
	c2, err := svc.Create("源子2", &source.ID) // sort 1
	require.NoError(t, err)

	res, err := svc.Merge(source.ID, target.ID)
	require.NoError(t, err)
	require.Equal(t, 2, res.MovedChildren)

	tree, err := svc.Tree()
	require.NoError(t, err)
	byID := map[uint]InstanceGroupNodeView{}
	for _, n := range tree {
		byID[n.ID] = n
	}
	_, sourceExists := byID[source.ID]
	require.False(t, sourceExists)
	require.Equal(t, byID[t1.ID].Sort+1, byID[c1.ID].Sort)
	require.Equal(t, byID[t1.ID].Sort+2, byID[c2.ID].Sort)
	require.Equal(t, target.ID, *byID[c1.ID].ParentID)
	require.Equal(t, target.ID, *byID[c2.ID].ParentID)
}

// TestInstanceGroup_Merge_RejectsInvalid 校验同组、目标在源子树内、任一方不存在均拒绝，
// 且拒绝后不产生任何结构或成员变更。
func TestInstanceGroup_Merge_RejectsInvalid(t *testing.T) {
	db := newGroupTreeTestDB(t)
	svc := NewInstanceGroupService(db)

	a, err := svc.Create("A", nil)
	require.NoError(t, err)
	b, err := svc.Create("B", &a.ID)
	require.NoError(t, err)
	c, err := svc.Create("C", &b.ID)
	require.NoError(t, err)
	other, err := svc.Create("Other", nil)
	require.NoError(t, err)
	inst := mkRoleInstance(t, db, "keep-1", model.InstanceRoleBackend)
	_, _, err = svc.AddMembers(a.ID, []uint{inst.ID})
	require.NoError(t, err)

	// 源与目标相同
	_, err = svc.Merge(a.ID, a.ID)
	require.ErrorIs(t, err, ErrInstanceGroupMergeSame)

	// 目标是源的直接子 / 孙：拒绝（环）
	_, err = svc.Merge(a.ID, b.ID)
	require.ErrorIs(t, err, ErrInstanceGroupCycle)
	_, err = svc.Merge(a.ID, c.ID)
	require.ErrorIs(t, err, ErrInstanceGroupCycle)

	// 源不存在 / 目标不存在
	_, err = svc.Merge(9999, other.ID)
	require.ErrorIs(t, err, ErrInstanceGroupNotFound)
	_, err = svc.Merge(other.ID, 9999)
	require.ErrorIs(t, err, ErrInstanceGroupNotFound)

	// 拒绝后结构、成员关系与实例均未变化
	tree, err := svc.Tree()
	require.NoError(t, err)
	require.Len(t, tree, 4)
	members, err := svc.Members(a.ID)
	require.NoError(t, err)
	require.Len(t, members, 1)
	require.Equal(t, inst.ID, members[0].InstanceID)
	var instCount int64
	require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", inst.ID).Count(&instCount).Error)
	require.Equal(t, int64(1), instCount)
}

func strptr(s string) *string { return &s }

// ptrParent 把「目标父 ID」包装为 service.Update 的 parentId 入参语义：
// 0 表示移到根（清空父），非 0 表示移到该父下。返回 **uint：外层非 nil=本次要改父。
func ptrParent(id uint) **uint {
	if id == 0 {
		var nilParent *uint
		return &nilParent
	}
	p := &id
	return &p
}
