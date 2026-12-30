package grpc

import (
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/testutil/artifacttest"
	"github.com/wcpe/JianManager/internal/worker/jdk"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 使用受控的客户端准备阶段区分 RPC 返回与后台任务结束，不以机器快慢判定异步。
func TestServer_InstallJDK_Async_ReturnsImmediatelyAndRegisters(t *testing.T) {
	jdkMgr := jdk.NewManager(filepath.Join(t.TempDir(), "jdks"), nil)
	s := NewServer(process.NewManager(t.TempDir()), "node-x", nil, jdkMgr, nil)

	synctest.Test(t, func(t *testing.T) {
		proceed := make(chan struct{})
		release := sync.OnceFunc(func() { close(proceed) })
		defer release()
		preparing := false
		jdkMgr.SetHTTPClientProvider(func() *http.Client {
			preparing = true
			<-proceed
			return &http.Client{}
		})

		ctx, cancel := context.WithCancel(t.Context())
		resp, err := s.InstallJDK(ctx, &workerpb.InstallJDKRequest{
			Vendor: "Temurin", MajorVersion: 21, Arch: "x64", TaskId: "task-async-1",
			MirrorBase: "http://mirror.example.test",
		})
		cancel() // RPC 返回后，异步任务仍由任务中心管理。
		require.NoError(t, err)
		require.True(t, resp.Success)
		require.Equal(t, "task-async-1", resp.TaskId)
		require.Nil(t, resp.Jdk)

		synctest.Wait()
		require.True(t, preparing)
		snaps := s.TaskSnapshots()
		require.Len(t, snaps, 1)
		require.Equal(t, resp.TaskId, snaps[0].TaskId)
		require.Equal(t, "running", snaps[0].State)

		release() // 明文镜像被来源策略拒绝，不发起网络请求。
		synctest.Wait()
		snaps = s.TaskSnapshots()
		require.Len(t, snaps, 1)
		require.Equal(t, "failed", snaps[0].State)
		s.DropTask(resp.TaskId)
		require.Empty(t, s.TaskSnapshots())
	})
}

func TestManagedStopJDKWaitsForCanceledGoroutine(t *testing.T) {
	jdkMgr := jdk.NewManager(t.TempDir(), nil)
	s := NewServer(process.NewManager(t.TempDir()), "node-a", nil, jdkMgr, nil)
	synctest.Test(t, func(t *testing.T) {
		proceed := make(chan struct{})
		release := sync.OnceFunc(func() { close(proceed) })
		defer release()
		jdkMgr.SetHTTPClientProvider(func() *http.Client {
			<-proceed
			return &http.Client{}
		})
		req := &workerpb.InstallJDKRequest{
			Vendor: "Temurin", MajorVersion: 21, Arch: "x64", TaskId: "task-1",
			MirrorBase: "http://mirror.example.test",
		}
		_, err := s.InstallJDK(t.Context(), req)
		require.NoError(t, err)
		synctest.Wait()
		require.True(t, s.CancelTask(req.TaskId))
		s.DropTask(req.TaskId)
		require.Empty(t, s.TaskSnapshots())
		require.False(t, s.TrySetManagedStopping(true))
		_, tasks, known := s.ManagedStopEvidence(t.Context())
		require.True(t, known)
		require.Len(t, tasks, 1)
		require.Equal(t, req.TaskId, tasks[0].ID)
		require.Equal(t, process.StopTaskArtifactSwitch, tasks[0].Kind)
		release()
		synctest.Wait()
		_, tasks, _ = s.ManagedStopEvidence(t.Context())
		require.Empty(t, tasks)
		require.True(t, s.TrySetManagedStopping(true))
		_, err = s.InstallJDK(t.Context(), req)
		require.Error(t, err)
	})
}

// 无 task_id 的旧调用也必须保留指定版本，不能改走该大版本的最新归档。
func TestServer_InstallJDK_Sync_UsesRequestedVersion(t *testing.T) {
	t.Setenv("JIANMANAGER_JDK_FOOJAY_BASE", artifacttest.URL)
	m := jdk.NewManager(t.TempDir(), nil)
	s := NewServer(process.NewManager(t.TempDir()), "node-x", nil, m, nil)
	var request atomic.Pointer[url.URL]
	artifacttest.New(t, m, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request.Store(r.URL)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))

	resp, err := s.InstallJDK(t.Context(), &workerpb.InstallJDKRequest{
		Vendor: "Temurin", MajorVersion: 21, Version: "21.0.1", Arch: "x64", MirrorBase: artifacttest.URL,
	})
	require.NoError(t, err)
	require.False(t, resp.Success)
	require.NotEmpty(t, resp.Error)
	require.Empty(t, s.TaskSnapshots())
	got := request.Load()
	require.NotNil(t, got)
	require.Equal(t, "/disco/v3.0/packages", got.Path)
	require.Equal(t, "temurin", got.Query().Get("distribution"))
	require.Equal(t, "21.0.1", got.Query().Get("version"))
}

func TestServer_InstallJDK_Sync_CanceledBeforeLookup(t *testing.T) {
	m := jdk.NewManager(t.TempDir(), nil)
	s := NewServer(process.NewManager(t.TempDir()), "node-x", nil, m, nil)
	var requests atomic.Int32
	artifacttest.New(t, m, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	resp, err := s.InstallJDK(ctx, &workerpb.InstallJDKRequest{
		Vendor: "Temurin", MajorVersion: 21, Arch: "x64", MirrorBase: artifacttest.URL,
	})
	require.NoError(t, err)
	require.False(t, resp.Success)
	require.NotEmpty(t, resp.Error)
	require.Zero(t, requests.Load())
	require.Empty(t, s.TaskSnapshots())
}

// 同步 InstallJDK（无 task_id）：保持原行为——下载失败返回 success=false + error（不进任务表）。
func TestServer_InstallJDK_Sync_BackwardCompat(t *testing.T) {
	jdkMgr := jdk.NewManager(filepath.Join(t.TempDir(), "jdks"), nil)
	s := NewServer(process.NewManager(t.TempDir()), "node-y", nil, jdkMgr, nil)

	resp, err := s.InstallJDK(context.Background(), &workerpb.InstallJDKRequest{
		Vendor: "Temurin", MajorVersion: 21, Arch: "x64", MirrorBase: "http://mirror.example.test", // 无 TaskId
	})
	require.NoError(t, err)
	require.False(t, resp.Success)
	require.NotEmpty(t, resp.Error)
	require.Empty(t, s.TaskSnapshots(), "同步路径不进任务表")
}
