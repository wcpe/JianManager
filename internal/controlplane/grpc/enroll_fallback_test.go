package grpc_test

import (
	"context"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func newEnrollFallbackHandler(t *testing.T, devMode bool) (*cpgrpc.ControlPlaneHandler, *gorm.DB) {
	t.Helper()
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Node{}, &model.NodeEnrollToken{}))
	h := cpgrpc.NewControlPlaneHandler(db, cpgrpc.NewClientPool())
	h.SetDevMode(devMode)
	return h, db
}

// TestRegister_NoEnrollValidator_DevModeAllowsSelfService 仅在 dev_mode=true 时允许
// 未注入 enrollment 校验器的退化自助注册（本地开发零配置）。
func TestRegister_NoEnrollValidator_DevModeAllowsSelfService(t *testing.T) {
	h, db := newEnrollFallbackHandler(t, true)
	req := &workerpb.RegisterRequest{Name: "dev-node", Host: "127.0.0.1", Os: "linux", Arch: "amd64", CpuCores: 1}
	resp, err := h.Register(context.Background(), req)
	require.NoError(t, err, "dev 模式未注入校验器应退化为自助注册")
	require.NotEmpty(t, resp.NodeUuid)
	require.NotEmpty(t, resp.NodeSecret)

	var count int64
	require.NoError(t, db.Model(&model.Node{}).Count(&count).Error)
	require.Equal(t, int64(1), count)
}

// TestRegister_NoEnrollValidator_ProductionFailsClosed 生产（dev_mode=false）未注入校验器时
// 新节点注册必须被拒（fail-closed）：装配漏注入不得静默变成开放注册。
func TestRegister_NoEnrollValidator_ProductionFailsClosed(t *testing.T) {
	h, db := newEnrollFallbackHandler(t, false)
	req := &workerpb.RegisterRequest{Name: "prod-node", Host: "127.0.0.1", Os: "linux", Arch: "amd64", CpuCores: 1}
	_, err := h.Register(context.Background(), req)
	require.Equal(t, codes.PermissionDenied, status.Code(err), "生产未注入校验器必须拒绝新节点注册")

	var count int64
	require.NoError(t, db.Model(&model.Node{}).Count(&count).Error)
	require.Zero(t, count, "被拒注册不得留下节点行")
}
