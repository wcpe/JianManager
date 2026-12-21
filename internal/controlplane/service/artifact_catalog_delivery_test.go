package service

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jhump/grpctunnel"
	"github.com/jhump/grpctunnel/tunnelpb"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/worker/artifactcache"
	workergrpc "github.com/wcpe/JianManager/internal/worker/grpc"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 在进程内运行真实反向隧道、节点缓存接收端和独立缓存根，不要求开放监听端口。
func catalogTunnel(t *testing.T, db *gorm.DB, legacy bool) (*NodeRuntimeService, uint, *artifactcache.Cache) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&model.Node{}))
	n := model.Node{Name: uuid.NewString(), UUID: uuid.NewString(), Secret: uuid.NewString()}
	require.NoError(t, db.Create(&n).Error)
	reg := cpgrpc.NewTunnelRegistry(db)
	server := grpc.NewServer(grpc.ChainStreamInterceptor(reg.StreamAuthInterceptor()))
	tunnelpb.RegisterTunnelServiceServer(server, reg.Service())
	lis := bufconn.Listen(1 << 20)
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///catalog", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	tunnel := grpctunnel.NewReverseTunnelServer(tunnelpb.NewTunnelServiceClient(conn))
	cache := artifactcache.New(t.TempDir())
	if !legacy {
		workerpb.RegisterArtifactCacheServiceServer(tunnel, workergrpc.NewArtifactCacheReceiver(cache))
	} else {
		workerpb.RegisterWorkerServiceServer(tunnel, &workerpb.UnimplementedWorkerServiceServer{})
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ctx = metadata.AppendToOutgoingContext(ctx, "node-uuid", n.UUID, "node-secret", n.Secret)
	go func() { _, _ = tunnel.Serve(ctx) }()
	require.Eventually(t, func() bool { return reg.Connected(n.UUID) }, 5*time.Second, 10*time.Millisecond)
	pool := cpgrpc.NewClientPool()
	pool.SetTunnelProvider(reg)
	return NewNodeRuntimeService(db, pool), n.ID, cache
}

func TestCatalogDeliveryAndIntegrity(t *testing.T) {
	assets, catalog := newCatalogTest(t)
	nodes, nodeID, cache := catalogTunnel(t, assets.db, false)
	old, oldID, _ := catalogTunnel(t, assets.db, true)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	data := bytes.Repeat([]byte("sample"), 128<<10)
	a, err := assets.Ingest(bytes.NewReader(data), IngestParams{Type: model.AssetTypePlugin, Filename: "app.jar"})
	require.NoError(t, err)
	entry, _, err := catalog.Register(ctx, catalogRequest(a, "v1"), 1)
	require.NoError(t, err)
	_, err = catalog.Distribute(ctx, old, *entry.ID, oldID)
	require.ErrorIs(t, err, ErrCatalogNodeUnsupported)
	receipt, err := catalog.Distribute(ctx, nodes, *entry.ID, nodeID)
	require.NoError(t, err)
	require.Equal(t, a.SHA256, receipt.SHA256)
	// 绕开控制面直接向节点送入错误摘要，必须拒绝且原条目可用。
	client, err := nodes.nodeClient(nodeID)
	require.NoError(t, err)
	stream, err := client.ArtifactCache.Store(ctx)
	require.NoError(t, err)
	require.NoError(t, stream.Send(&workerpb.ArtifactCacheChunk{Part: &workerpb.ArtifactCacheChunk_Header{Header: &workerpb.ArtifactCacheHeader{Type: "plugin", PackageKey: "sample", Version: "v1", Size: 3, Sha256: a.SHA256}}}))
	require.NoError(t, stream.Send(&workerpb.ArtifactCacheChunk{Part: &workerpb.ArtifactCacheChunk_Data{Data: []byte("bad")}}))
	_, err = stream.CloseAndRecv()
	require.Equal(t, codes.DataLoss, status.Code(err))
	require.NoError(t, os.WriteFile(assets.AbsPath(a), bytes.Repeat([]byte{'?'}, len(data)), 0o600))
	_, err = catalog.Distribute(ctx, nodes, *entry.ID, nodeID)
	require.ErrorIs(t, err, ErrChecksumMismatch)
	path := filepath.Join(t.TempDir(), "copy.jar")
	hit, err := cache.GetTo(a.SHA256, path)
	require.NoError(t, err)
	require.True(t, hit)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, data, got)
}
