package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func newSidebarFreeLayoutTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := "file:sidebar_free_layout_" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	if sqlDB, derr := db.DB(); derr == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	require.NoError(t, db.AutoMigrate(&model.SidebarFreeLayout{}))
	return db
}

func TestSidebarFreeLayout_DefaultEmpty(t *testing.T) {
	db := newSidebarFreeLayoutTestDB(t)
	svc := NewSidebarFreeLayoutService(db)

	layout, err := svc.GetFreeLayout(1001)
	require.NoError(t, err)
	require.Equal(t, FreeLayoutVersion, layout.Version)
	require.NotNil(t, layout.Root)
	require.Empty(t, layout.Root)

	raw, err := json.Marshal(layout)
	require.NoError(t, err)
	require.JSONEq(t, `{"version":1,"root":[]}`, string(raw))
}

func TestSidebarFreeLayout_SaveGetAndOverwrite(t *testing.T) {
	db := newSidebarFreeLayoutTestDB(t)
	svc := NewSidebarFreeLayoutService(db)

	input := &FreeLayout{
		Version: 1,
		Root: []FreeLayoutNode{
			{Type: FreeLayoutNodeTypeInstance, InstanceID: 3},
			{Type: FreeLayoutNodeTypeFolder, ID: " f_common ", Name: " 常用服 ", Items: []uint{1, 2}, Pinned: []uint{1}},
			{Type: FreeLayoutNodeTypeFolder, ID: "f_empty", Name: "空文件夹"},
		},
	}
	saved, err := svc.SaveFreeLayout(7, input)
	require.NoError(t, err)
	require.Equal(t, 1, saved.Version)
	require.Len(t, saved.Root, 3)
	require.Equal(t, "f_common", saved.Root[1].ID)
	require.Equal(t, "常用服", saved.Root[1].Name)
	require.NotNil(t, saved.Root[2].Items)
	require.NotNil(t, saved.Root[2].Pinned)
	require.Empty(t, saved.Root[2].Items)
	require.Empty(t, saved.Root[2].Pinned)

	raw, err := json.Marshal(saved)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"items":[]`)
	require.Contains(t, string(raw), `"pinned":[]`)

	got, err := svc.GetFreeLayout(7)
	require.NoError(t, err)
	require.Equal(t, saved.Version, got.Version)
	require.Equal(t, saved.Root, got.Root)

	// 再次保存覆盖旧布局，且不产生第二行。
	replacement := &FreeLayout{
		Version: 1,
		Root: []FreeLayoutNode{
			{Type: FreeLayoutNodeTypeInstance, InstanceID: 9},
		},
	}
	saved2, err := svc.SaveFreeLayout(7, replacement)
	require.NoError(t, err)
	require.Len(t, saved2.Root, 1)
	require.Equal(t, uint(9), saved2.Root[0].InstanceID)

	got2, err := svc.GetFreeLayout(7)
	require.NoError(t, err)
	require.Equal(t, saved2.Root, got2.Root)

	var count int64
	require.NoError(t, db.Model(&model.SidebarFreeLayout{}).Where("user_id = ?", 7).Count(&count).Error)
	require.Equal(t, int64(1), count)
}

func TestSidebarFreeLayout_FolderPinned(t *testing.T) {
	db := newSidebarFreeLayoutTestDB(t)
	svc := NewSidebarFreeLayoutService(db)

	// JSON 解析天然支持 folderPinned；instance 节点传入时被规范化清空。
	var parsed FreeLayout
	require.NoError(t, json.Unmarshal([]byte(`{
		"version": 1,
		"root": [
			{"type":"instance","instanceId":1,"folderPinned":true},
			{"type":"folder","id":"f_pin","name":"置顶组","folderPinned":true},
			{"type":"folder","id":"f_no","name":"普通组","folderPinned":false}
		]
	}`), &parsed))
	require.NoError(t, ValidateFreeLayout(&parsed))
	require.False(t, parsed.Root[0].FolderPinned, "instance 节点的 folderPinned 必须被清除")
	require.True(t, parsed.Root[1].FolderPinned)
	require.False(t, parsed.Root[2].FolderPinned)

	saved, err := svc.SaveFreeLayout(21, &parsed)
	require.NoError(t, err)
	require.False(t, saved.Root[0].FolderPinned)
	require.True(t, saved.Root[1].FolderPinned)
	require.False(t, saved.Root[2].FolderPinned)

	got, err := svc.GetFreeLayout(21)
	require.NoError(t, err)
	require.False(t, got.Root[0].FolderPinned)
	require.True(t, got.Root[1].FolderPinned)
	require.False(t, got.Root[2].FolderPinned)

	raw, err := json.Marshal(got)
	require.NoError(t, err)
	want := `{"version":1,"root":[` +
		`{"type":"instance","instanceId":1},` +
		`{"type":"folder","id":"f_pin","name":"置顶组","items":[],"pinned":[],"folderPinned":true},` +
		`{"type":"folder","id":"f_no","name":"普通组","items":[],"pinned":[]}` +
		`]}`
	require.JSONEq(t, want, string(raw))
}

func TestSidebarFreeLayout_UserIsolation(t *testing.T) {
	db := newSidebarFreeLayoutTestDB(t)
	svc := NewSidebarFreeLayoutService(db)

	layoutA := &FreeLayout{Version: 1, Root: []FreeLayoutNode{
		{Type: FreeLayoutNodeTypeInstance, InstanceID: 1},
	}}
	layoutB := &FreeLayout{Version: 1, Root: []FreeLayoutNode{
		{Type: FreeLayoutNodeTypeInstance, InstanceID: 2},
	}}
	_, err := svc.SaveFreeLayout(11, layoutA)
	require.NoError(t, err)

	// 用户 12 尚未保存，应得到默认空布局，不受用户 11 影响。
	gotB, err := svc.GetFreeLayout(12)
	require.NoError(t, err)
	require.NotNil(t, gotB.Root)
	require.Empty(t, gotB.Root)

	_, err = svc.SaveFreeLayout(12, layoutB)
	require.NoError(t, err)

	gotA, err := svc.GetFreeLayout(11)
	require.NoError(t, err)
	require.Len(t, gotA.Root, 1)
	require.Equal(t, uint(1), gotA.Root[0].InstanceID)

	gotB, err = svc.GetFreeLayout(12)
	require.NoError(t, err)
	require.Len(t, gotB.Root, 1)
	require.Equal(t, uint(2), gotB.Root[0].InstanceID)
}

func TestSidebarFreeLayout_InvalidInputsRejected(t *testing.T) {
	db := newSidebarFreeLayoutTestDB(t)
	svc := NewSidebarFreeLayoutService(db)

	manyInstances := func(n int) []FreeLayoutNode {
		nodes := make([]FreeLayoutNode, 0, n)
		for i := 1; i <= n; i++ {
			nodes = append(nodes, FreeLayoutNode{Type: FreeLayoutNodeTypeInstance, InstanceID: uint(i)})
		}
		return nodes
	}
	manyFolders := func(n int) []FreeLayoutNode {
		nodes := make([]FreeLayoutNode, 0, n)
		for i := 0; i < n; i++ {
			nodes = append(nodes, FreeLayoutNode{Type: FreeLayoutNodeTypeFolder, ID: fmt.Sprintf("f_%d", i), Name: "组"})
		}
		return nodes
	}
	manyRefs := func() []FreeLayoutNode {
		nodes := make([]FreeLayoutNode, 0, 5)
		instanceID := uint(1)
		for i := 0; i < 5; i++ {
			items := make([]uint, 0, 1001)
			for j := 0; j < 1001; j++ {
				items = append(items, instanceID)
				instanceID++
			}
			nodes = append(nodes, FreeLayoutNode{
				Type:  FreeLayoutNodeTypeFolder,
				ID:    fmt.Sprintf("f_ref_%d", i),
				Name:  "引用组",
				Items: items,
			})
		}
		return nodes
	}

	cases := []struct {
		name  string
		build func() *FreeLayout
	}{
		{name: "nil layout", build: func() *FreeLayout { return nil }},
		{name: "version zero", build: func() *FreeLayout {
			return &FreeLayout{Version: 0, Root: []FreeLayoutNode{}}
		}},
		{name: "version unsupported", build: func() *FreeLayout {
			return &FreeLayout{Version: 2, Root: []FreeLayoutNode{}}
		}},
		{name: "too many root nodes", build: func() *FreeLayout {
			return &FreeLayout{Version: 1, Root: manyInstances(2001)}
		}},
		{name: "too many folders", build: func() *FreeLayout {
			return &FreeLayout{Version: 1, Root: manyFolders(501)}
		}},
		{name: "too many instance refs", build: func() *FreeLayout {
			return &FreeLayout{Version: 1, Root: manyRefs()}
		}},
		{name: "duplicate instance in root", build: func() *FreeLayout {
			return &FreeLayout{Version: 1, Root: []FreeLayoutNode{
				{Type: FreeLayoutNodeTypeInstance, InstanceID: 1},
				{Type: FreeLayoutNodeTypeInstance, InstanceID: 1},
			}}
		}},
		{name: "duplicate instance across root and folder", build: func() *FreeLayout {
			return &FreeLayout{Version: 1, Root: []FreeLayoutNode{
				{Type: FreeLayoutNodeTypeInstance, InstanceID: 1},
				{Type: FreeLayoutNodeTypeFolder, ID: "f1", Name: "组", Items: []uint{1}},
			}}
		}},
		{name: "duplicate instance across folders", build: func() *FreeLayout {
			return &FreeLayout{Version: 1, Root: []FreeLayoutNode{
				{Type: FreeLayoutNodeTypeFolder, ID: "f1", Name: "组1", Items: []uint{1}},
				{Type: FreeLayoutNodeTypeFolder, ID: "f2", Name: "组2", Items: []uint{1}},
			}}
		}},
		{name: "duplicate item within folder", build: func() *FreeLayout {
			return &FreeLayout{Version: 1, Root: []FreeLayoutNode{
				{Type: FreeLayoutNodeTypeFolder, ID: "f1", Name: "组", Items: []uint{1, 1}},
			}}
		}},
		{name: "duplicate pinned", build: func() *FreeLayout {
			return &FreeLayout{Version: 1, Root: []FreeLayoutNode{
				{Type: FreeLayoutNodeTypeFolder, ID: "f1", Name: "组", Items: []uint{1, 2}, Pinned: []uint{1, 1}},
			}}
		}},
		{name: "pinned not subset of items", build: func() *FreeLayout {
			return &FreeLayout{Version: 1, Root: []FreeLayoutNode{
				{Type: FreeLayoutNodeTypeFolder, ID: "f1", Name: "组", Items: []uint{1}, Pinned: []uint{2}},
			}}
		}},
		{name: "empty folder name", build: func() *FreeLayout {
			return &FreeLayout{Version: 1, Root: []FreeLayoutNode{
				{Type: FreeLayoutNodeTypeFolder, ID: "f1", Name: "   "},
			}}
		}},
		{name: "folder name too long", build: func() *FreeLayout {
			return &FreeLayout{Version: 1, Root: []FreeLayoutNode{
				{Type: FreeLayoutNodeTypeFolder, ID: "f1", Name: strings.Repeat("名", 129)},
			}}
		}},
		{name: "empty folder id", build: func() *FreeLayout {
			return &FreeLayout{Version: 1, Root: []FreeLayoutNode{
				{Type: FreeLayoutNodeTypeFolder, ID: "", Name: "组"},
			}}
		}},
		{name: "blank folder id", build: func() *FreeLayout {
			return &FreeLayout{Version: 1, Root: []FreeLayoutNode{
				{Type: FreeLayoutNodeTypeFolder, ID: "   ", Name: "组"},
			}}
		}},
		{name: "folder id too long", build: func() *FreeLayout {
			return &FreeLayout{Version: 1, Root: []FreeLayoutNode{
				{Type: FreeLayoutNodeTypeFolder, ID: strings.Repeat("a", 65), Name: "组"},
			}}
		}},
		{name: "folder id control char", build: func() *FreeLayout {
			return &FreeLayout{Version: 1, Root: []FreeLayoutNode{
				{Type: FreeLayoutNodeTypeFolder, ID: "f\n1", Name: "组"},
			}}
		}},
		{name: "duplicate folder id after trim", build: func() *FreeLayout {
			return &FreeLayout{Version: 1, Root: []FreeLayoutNode{
				{Type: FreeLayoutNodeTypeFolder, ID: "f1", Name: "组1"},
				{Type: FreeLayoutNodeTypeFolder, ID: " f1 ", Name: "组2"},
			}}
		}},
		{name: "invalid node type", build: func() *FreeLayout {
			return &FreeLayout{Version: 1, Root: []FreeLayoutNode{
				{Type: "group"},
			}}
		}},
		{name: "empty node type", build: func() *FreeLayout {
			return &FreeLayout{Version: 1, Root: []FreeLayoutNode{
				{InstanceID: 1},
			}}
		}},
		{name: "instance id zero", build: func() *FreeLayout {
			return &FreeLayout{Version: 1, Root: []FreeLayoutNode{
				{Type: FreeLayoutNodeTypeInstance, InstanceID: 0},
			}}
		}},
		{name: "folder item zero", build: func() *FreeLayout {
			return &FreeLayout{Version: 1, Root: []FreeLayoutNode{
				{Type: FreeLayoutNodeTypeFolder, ID: "f1", Name: "组", Items: []uint{0}},
			}}
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			layout := tc.build()
			err := ValidateFreeLayout(layout)
			require.Error(t, err)
			require.True(t, errors.Is(err, ErrSidebarFreeLayoutInvalid), "err=%v", err)

			_, err = svc.SaveFreeLayout(42, tc.build())
			require.Error(t, err)
			require.True(t, errors.Is(err, ErrSidebarFreeLayoutInvalid), "err=%v", err)
		})
	}

	// 所有非法保存都不应落库。
	got, err := svc.GetFreeLayout(42)
	require.NoError(t, err)
	require.NotNil(t, got.Root)
	require.Empty(t, got.Root)
}

func TestSidebarFreeLayout_Normalization(t *testing.T) {
	// nil root 规范化为空数组。
	nilRoot := &FreeLayout{Version: 1}
	require.NoError(t, ValidateFreeLayout(nilRoot))
	require.NotNil(t, nilRoot.Root)
	raw, err := json.Marshal(nilRoot)
	require.NoError(t, err)
	require.JSONEq(t, `{"version":1,"root":[]}`, string(raw))

	// folder 字段 trim，nil items/pinned 规范化为空数组；instance 不携带 folder 字段。
	layout := &FreeLayout{
		Version: 1,
		Root: []FreeLayoutNode{
			{
				Type:       FreeLayoutNodeTypeInstance,
				InstanceID: 5,
				ID:         "ignored",
				Name:       "ignored",
				Items:      []uint{9},
				Pinned:     []uint{9},
			},
			{
				Type: FreeLayoutNodeTypeFolder,
				ID:   "  f_space  ",
				Name: "  常用服  ",
			},
		},
	}
	require.NoError(t, ValidateFreeLayout(layout))
	require.Equal(t, "", layout.Root[0].ID)
	require.Equal(t, "", layout.Root[0].Name)
	require.Nil(t, layout.Root[0].Items)
	require.Nil(t, layout.Root[0].Pinned)

	// instance 携带 folderPinned 同样被规范化清空。
	instancePinned := &FreeLayout{Version: 1, Root: []FreeLayoutNode{
		{Type: FreeLayoutNodeTypeInstance, InstanceID: 2, FolderPinned: true},
	}}
	require.NoError(t, ValidateFreeLayout(instancePinned))
	require.False(t, instancePinned.Root[0].FolderPinned)
	require.Equal(t, "f_space", layout.Root[1].ID)
	require.Equal(t, "常用服", layout.Root[1].Name)
	require.NotNil(t, layout.Root[1].Items)
	require.NotNil(t, layout.Root[1].Pinned)
	require.Empty(t, layout.Root[1].Items)
	require.Empty(t, layout.Root[1].Pinned)

	raw, err = json.Marshal(layout)
	require.NoError(t, err)
	want := `{"version":1,"root":[{"type":"instance","instanceId":5},{"type":"folder","id":"f_space","name":"常用服","items":[],"pinned":[]}]}`
	require.JSONEq(t, want, string(raw))

	// 经过服务保存后读取，规范化结果保持一致。
	db := newSidebarFreeLayoutTestDB(t)
	svc := NewSidebarFreeLayoutService(db)
	_, err = svc.SaveFreeLayout(3, layout)
	require.NoError(t, err)
	got, err := svc.GetFreeLayout(3)
	require.NoError(t, err)
	raw, err = json.Marshal(got)
	require.NoError(t, err)
	require.JSONEq(t, want, string(raw))
}
