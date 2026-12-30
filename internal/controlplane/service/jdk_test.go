package service

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func newJDKTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := openTestSQLite(t)
	require.NoError(t, db.AutoMigrate(&model.Node{}, &model.NodeJDK{}, &model.Instance{}))
	return db
}

// 占用的实例不会阻拦 JDK 删除；未占用应直接删除并返回 nil。
func TestJDKService_Delete_OK(t *testing.T) {
	db := newJDKTestDB(t)
	svc := NewJDKService(db, nil)

	node := &model.Node{Name: "n1", Host: "127.0.0.1", GRPCPort: 1, WSPort: 2, Secret: "s", Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(node).Error)
	jdk := &model.NodeJDK{NodeID: node.ID, Vendor: "Temurin", MajorVersion: 21, Version: "21.0.4", Arch: "x64", Path: "/opt/jdk"}
	require.NoError(t, db.Create(jdk).Error)

	used, err := svc.Delete(node.ID, jdk.ID)
	require.NoError(t, err)
	require.Empty(t, used)

	var n int64
	db.Model(&model.NodeJDK{}).Where("id = ?", jdk.ID).Count(&n)
	require.Zero(t, n)
}

// 有实例占用时返回 ErrJDKInUse 和占用实例列表，不删除 JDK。
func TestJDKService_Delete_InUse(t *testing.T) {
	db := newJDKTestDB(t)
	svc := NewJDKService(db, nil)

	node := &model.Node{Name: "n1", Host: "127.0.0.1", GRPCPort: 1, WSPort: 2, Secret: "s", Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(node).Error)
	jdk := &model.NodeJDK{NodeID: node.ID, Vendor: "Temurin", MajorVersion: 21, Version: "21.0.4", Arch: "x64", Path: "/opt/jdk"}
	require.NoError(t, db.Create(jdk).Error)
	inst := &model.Instance{NodeID: node.ID, Name: "i1", Type: model.InstanceTypeGeneric, ProcessType: model.ProcessTypeDirect, JDKID: jdk.ID}
	require.NoError(t, db.Create(inst).Error)

	used, err := svc.Delete(node.ID, jdk.ID)
	require.ErrorIs(t, err, ErrJDKInUse)
	require.Len(t, used, 1)
	require.Equal(t, inst.ID, used[0].ID)

	var n int64
	db.Model(&model.NodeJDK{}).Where("id = ?", jdk.ID).Count(&n)
	require.Equal(t, int64(1), n, "占用时不应删除 JDK")
}

// ResolveForInstance：优先按 jdkId 匹配，否则按大版本倒序。
func TestJDKService_ResolveForInstance(t *testing.T) {
	db := newJDKTestDB(t)
	svc := NewJDKService(db, nil)

	node := &model.Node{Name: "n1", Host: "127.0.0.1", GRPCPort: 1, WSPort: 2, Secret: "s", Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(node).Error)
	a := &model.NodeJDK{NodeID: node.ID, Vendor: "Temurin", MajorVersion: 17, Version: "17.0.12", Arch: "x64", Path: "/opt/jdk-17"}
	b := &model.NodeJDK{NodeID: node.ID, Vendor: "Temurin", MajorVersion: 21, Version: "21.0.4", Arch: "x64", Path: "/opt/jdk-21"}
	require.NoError(t, db.Create(a).Error)
	require.NoError(t, db.Create(b).Error)

	got, err := svc.ResolveForInstance(node.ID, 0, 21)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, b.Path, got.Path)
}

func TestJDK_EditKeepsInstallSourceAndManagedPath(t *testing.T) {
	db := newJDKTestDB(t)
	svc := NewJDKService(db, nil)
	node := newTestNode(t, db, "jdk-example")
	jdk := model.NodeJDK{NodeID: node.ID, Vendor: "Temurin", MajorVersion: 17, Version: "17.0.1", Arch: "x64", Path: "/opt/jdks/managed", Managed: true}
	require.NoError(t, db.Create(&jdk).Error)
	change := CreateJDKRequest{Vendor: "Temurin", MajorVersion: 17, Version: "17.0.2", Arch: "x64", Path: jdk.Path}
	updated, err := svc.Update(node.ID, jdk.ID, change)
	require.NoError(t, err)
	require.True(t, updated.Managed)
	require.Equal(t, "17.0.2", updated.Version)
	change.Path = "/opt/jdks/external"
	_, err = svc.Update(node.ID, jdk.ID, change)
	require.Error(t, err)
	_, err = svc.Delete(node.ID, jdk.ID)
	require.ErrorIs(t, err, ErrNodeOffline)
	var stored model.NodeJDK
	require.NoError(t, db.First(&stored, jdk.ID).Error)
	require.Equal(t, jdk.Path, stored.Path)
	change.Managed = true
	_, err = svc.Create(node.ID, change)
	require.Error(t, err)
}

func TestJDK_ExternalUniqueAndValidated(t *testing.T) {
	db := newJDKTestDB(t)
	svc := NewJDKService(db, nil)
	node := newTestNode(t, db, "jdk-example")
	req := CreateJDKRequest{Vendor: "Temurin", MajorVersion: 17, Version: "17.0.1", Arch: "x64", Path: "/opt/jdks/external"}
	jdk, err := svc.Create(node.ID, req)
	require.NoError(t, err)
	_, err = svc.Create(node.ID, req)
	require.Error(t, err)
	req.Managed = true
	_, err = svc.Update(node.ID, jdk.ID, req)
	require.Error(t, err)
	for _, edit := range []func(*CreateJDKRequest){
		func(r *CreateJDKRequest) { r.MajorVersion = -1 },
		func(r *CreateJDKRequest) { r.Path = "  " },
		func(r *CreateJDKRequest) { r.Version = "  " },
	} {
		next := req
		next.Managed = false
		edit(&next)
		_, err = svc.Update(node.ID, jdk.ID, next)
		require.Error(t, err)
	}
}
