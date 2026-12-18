package grpc_test

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"context"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	cpembed "github.com/wcpe/JianManager/internal/controlplane/embed"
	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
	"gorm.io/gorm"
)

// newBotDistHandler 建 handler 与一个已注册节点（uuid/secret 已知）。
func newBotDistHandler(t *testing.T) (*cpgrpc.ControlPlaneHandler, *model.Node) {
	t.Helper()
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Node{}))
	node := &model.Node{UUID: "node-uuid-1", Name: "n1", Secret: "s3cret", Host: "127.0.0.1"}
	require.NoError(t, db.Create(node).Error)
	return cpgrpc.NewControlPlaneHandler(db, cpgrpc.NewClientPool()), node
}

// TestFetchBotWorkerArchive_AuthRejects 身份校验由 UnaryNodeAuthInterceptor 统一完成
// （缺身份 Unauthenticated / 错 secret 或未知 uuid PermissionDenied，见 node_auth_test.go）；
// 本用例守 handler 的「无身份上下文即拒绝」兜底与合法身份可服务。
func TestFetchBotWorkerArchive_AuthRejects(t *testing.T) {
	h, node := newBotDistHandler(t)

	_, err := h.FetchBotWorkerArchive(context.Background(), &workerpb.FetchBotWorkerArchiveRequest{})
	require.Equal(t, codes.Unauthenticated, status.Code(err), "无身份上下文应 Unauthenticated（拦截器写入前）")

	// 已认证身份下：正常服务（或降级分支由 ServeOrDegrade 覆盖）。
	_, err = h.FetchBotWorkerArchive(
		cpgrpc.WithNodeIdentity(context.Background(), &cpgrpc.NodeIdentity{NodeID: node.ID, UUID: node.UUID, Name: node.Name}),
		&workerpb.FetchBotWorkerArchiveRequest{KnownSha256: "x"})
	require.NoError(t, err)
}

// TestFetchBotWorkerArchive_ServeOrDegrade 合法身份按测试二进制的实际嵌入态分支断言：
// 已注入（本地跑过 make embed-botworker）→ 下发字节且指纹自洽、known_sha256 命中省流；
// 未注入（干净 checkout）→ Success=false + 可读原因（Worker 据此回退本地），而非 gRPC error。
func TestFetchBotWorkerArchive_ServeOrDegrade(t *testing.T) {
	h, node := newBotDistHandler(t)
	resp, err := h.FetchBotWorkerArchive(botDistCtx(node), &workerpb.FetchBotWorkerArchiveRequest{})
	require.NoError(t, err)

	m, embedded := cpembed.EmbeddedBotWorkerManifest()
	if !embedded {
		require.False(t, resp.Success)
		require.Contains(t, resp.Error, "未内嵌")
		return
	}
	require.True(t, resp.Success)
	require.Equal(t, m.SHA256, resp.Sha256)
	sum := sha256.Sum256(resp.Archive)
	require.Equal(t, resp.Sha256, hex.EncodeToString(sum[:]), "下发字节与宣称指纹应自洽")

	// known_sha256 命中：不回字节（省流语义）。
	resp2, err := h.FetchBotWorkerArchive(botDistCtx(node), &workerpb.FetchBotWorkerArchiveRequest{KnownSha256: m.SHA256})
	require.NoError(t, err)
	require.True(t, resp2.Success)
	require.Empty(t, resp2.Archive)
}

// botDistCtx 直调 handler 时模拟「拦截器已认证」。
func botDistCtx(node *model.Node) context.Context {
	return cpgrpc.WithNodeIdentity(context.Background(), &cpgrpc.NodeIdentity{
		NodeID: node.ID, UUID: node.UUID, Name: node.Name,
	})
}
