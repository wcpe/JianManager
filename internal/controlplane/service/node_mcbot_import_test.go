package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/glebarez/sqlite"
	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"gorm.io/gorm"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/wcpe/JianManager/internal/platform/mcbotartifact"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type uploadMcbotClient struct {
	workerpb.WorkerServiceClient
	stream *uploadMcbotStream
	err    error
}

func (c uploadMcbotClient) InstallMcbot(context.Context, ...grpc.CallOption) (workerpb.WorkerService_InstallMcbotClient, error) {
	return c.stream, c.err
}

type uploadMcbotStream struct {
	workerpb.WorkerService_InstallMcbotClient
	frames []*workerpb.InstallMcbotRequest
	reply  *workerpb.InstallMcbotResponse
	err    error
}

func (s *uploadMcbotStream) Send(frame *workerpb.InstallMcbotRequest) error {
	if s.err != nil {
		return io.EOF
	}
	s.frames = append(s.frames, frame)
	return nil
}
func (s *uploadMcbotStream) CloseAndRecv() (*workerpb.InstallMcbotResponse, error) {
	return s.reply, s.err
}

func TestMcbotImportSource(t *testing.T) {
	dir := t.TempDir()
	s := NewNodeService(nil)
	for _, disabled := range []string{"", ".", "artifacts", filepath.VolumeName(dir) + string(os.PathSeparator)} {
		s.SetMcbotImportDir(disabled)
		require.False(t, s.McbotImportEnabled())
		_, err := s.ImportMcbot(t.Context(), 1, "", "")
		require.ErrorIs(t, err, ErrMcbotImportDisabled)
	}
	s.SetMcbotImportDir(dir)
	require.True(t, s.McbotImportEnabled())
	data := []byte("approved")
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	path := filepath.Join(dir, digest+".bin")
	require.NoError(t, os.WriteFile(path, data, 0600))
	f, n, err := openMcbotArtifact(dir, digest)
	require.NoError(t, err)
	require.EqualValues(t, len(data), n)
	got, err := io.ReadAll(f)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	require.Equal(t, data, got)
	for _, bad := range []string{strings.ToUpper(digest), "../file", "", digest + "x"} {
		_, _, err = openMcbotArtifact(dir, bad)
		require.ErrorIs(t, err, ErrMcbotArtifact)
	}
	require.NoError(t, os.WriteFile(path, []byte("different"), 0600))
	_, _, err = openMcbotArtifact(dir, digest)
	require.ErrorIs(t, err, ErrMcbotArtifact)
	require.NoError(t, os.Remove(path))
	alternate := filepath.Join(dir, "actual")
	require.NoError(t, os.WriteFile(alternate, data, 0600))
	if os.Symlink(alternate, path) == nil {
		_, _, err = openMcbotArtifact(dir, digest)
		require.ErrorIs(t, err, ErrMcbotArtifact)
	}
}

func TestMcbotImportStreamAndReceipt(t *testing.T) {
	data := bytes.Repeat([]byte{1}, mcbotartifact.ChunkBytes+1)
	header := &workerpb.McbotArtifact{Version: "v1.0.2", Sha256: fmt.Sprintf("%x", sha256.Sum256(data)), Size: int64(len(data))}
	for _, changed := range []bool{true, false} {
		stream := &uploadMcbotStream{reply: &workerpb.InstallMcbotResponse{Installed: header, Changed: changed}}
		actual, err := sendMcbotArtifact(t.Context(), uploadMcbotClient{stream: stream}, header, bytes.NewReader(data))
		require.NoError(t, err)
		require.Equal(t, changed, actual.Changed)
		require.Equal(t, header.Sha256, actual.InstalledSHA256)
		require.Len(t, stream.frames, 3)
		require.Equal(t, header, stream.frames[0].GetArtifact())
		require.Len(t, stream.frames[1].GetData(), mcbotartifact.ChunkBytes)
		require.Len(t, stream.frames[2].GetData(), 1)
	}
	for _, change := range []func(*workerpb.McbotArtifact){
		func(h *workerpb.McbotArtifact) { h.Size++ }, func(h *workerpb.McbotArtifact) { h.Version = "v1.0.3" }, func(h *workerpb.McbotArtifact) { h.Sha256 = "" }} {
		different := proto.Clone(header).(*workerpb.McbotArtifact)
		change(different)
		stream := &uploadMcbotStream{reply: &workerpb.InstallMcbotResponse{Installed: different}}
		_, err := sendMcbotArtifact(t.Context(), uploadMcbotClient{stream: stream}, header, bytes.NewReader(data))
		require.ErrorIs(t, err, ErrMcbotConfirmation)
	}
	for code, want := range map[codes.Code]error{codes.Unimplemented: ErrMcbotUnsupported, codes.PermissionDenied: ErrMcbotUnapproved, codes.InvalidArgument: ErrMcbotArtifact, codes.FailedPrecondition: ErrMcbotBusy, codes.Unknown: ErrMcbotUnavailable} {
		stream := &uploadMcbotStream{err: status.Error(code, "private-path")}
		_, err := sendMcbotArtifact(t.Context(), uploadMcbotClient{stream: stream}, header, bytes.NewReader(data))
		require.ErrorIs(t, err, want)
		require.NotContains(t, err.Error(), "private-path")
	}
}

type artifactReceiver struct {
	workerpb.UnimplementedWorkerServiceServer
}

func (artifactReceiver) InstallMcbot(stream workerpb.WorkerService_InstallMcbotServer) error {
	first, e := stream.Recv()
	if e != nil {
		return e
	}
	h := first.GetArtifact()
	if h == nil {
		return status.Error(codes.InvalidArgument, "missing header")
	}
	hash := sha256.New()
	var n int64
	for {
		frame, e := stream.Recv()
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
		b := frame.GetData()
		if len(b) == 0 || len(b) > mcbotartifact.ChunkBytes {
			return status.Error(codes.InvalidArgument, "invalid data")
		}
		hash.Write(b)
		n += int64(len(b))
	}
	if fmt.Sprintf("%x", hash.Sum(nil)) != h.Sha256 || n != h.Size {
		return status.Error(codes.InvalidArgument, "invalid receipt")
	}
	return stream.SendAndClose(&workerpb.InstallMcbotResponse{Installed: h, Changed: true})
}

// 用内存连接核对制品从目录到独立客户端流的完整路径，不接触真实引擎。
func TestMcbotImportInMemoryRPC(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	require.NoError(t, db.AutoMigrate(&model.Node{}, &model.BotLoadBatch{}))
	node := &model.Node{Name: "worker-a", UUID: "worker-a", Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(node).Error)
	l := bufconn.Listen(1 << 20)
	defer l.Close()
	srv := grpc.NewServer()
	workerpb.RegisterWorkerServiceServer(srv, artifactReceiver{})
	go func() { _ = srv.Serve(l) }()
	defer srv.Stop()
	client, err := grpc.NewClient("passthrough:///memory", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return l.DialContext(ctx) }))
	require.NoError(t, err)
	defer client.Close()
	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest(node.UUID, workerpb.NewWorkerServiceClient(client))
	svc := NewNodeService(db)
	svc.SetBotReservations(NewBotLoadReservationStore(nil, time.Minute))
	svc.SetClientPool(pool)
	dir := t.TempDir()
	svc.SetMcbotImportDir(dir)
	data := bytes.Repeat([]byte("sample"), mcbotartifact.ChunkBytes)
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	require.NoError(t, os.WriteFile(filepath.Join(dir, digest+".bin"), data, 0600))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	r, err := svc.ImportMcbot(ctx, node.ID, "v1.0.1", digest)
	require.NoError(t, err)
	require.Equal(t, digest, r.InstalledSHA256)
	require.EqualValues(t, len(data), r.BytesWritten)
	require.True(t, r.Changed)
}
