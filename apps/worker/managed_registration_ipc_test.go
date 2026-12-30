//go:build windows || linux

package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/localipc"
	"github.com/wcpe/JianManager/internal/platform/grpctransport"
	"github.com/wcpe/JianManager/internal/platform/managedsvc"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/internal/worker/register"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestManagedWorkerIPCStopDuringReconnect(t *testing.T) {
	waiting := make(chan struct{})
	addr := testRegistrationServer(t, func(ctx context.Context) (*workerpb.RegisterResponse, error) {
		close(waiting)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	dir := t.TempDir()
	t.Setenv(managedsvc.WorkDirEnv, filepath.Join(dir, "lobby"))
	cfg := register.Config{ControlPlaneAddr: addr, Host: "127.0.0.1", NodeUUID: "node-a", NodeSecret: "test-value"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := newStopFixture(t)
	f.manager = process.NewManager(dir)
	f.shutdown = cancel
	f.nodeUUID = ""
	f.tunnelOnline = nil
	done := make(chan error, 1)
	go func() {
		_, server, err := f.registerWithManagement(ctx, dir, filepath.Join(dir, "etc"), "", cfg, register.Binding{})
		if server != nil {
			_ = server.Close()
		}
		done <- err
	}()
	select {
	case <-waiting:
	case err := <-done:
		t.Fatalf("重连提前退出: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("未发起重连")
	}

	id := localipc.Identity{DeploymentID: localipc.DeploymentIDForRoot(dir), Role: localipc.RoleWorker, NodeID: "lobby"}
	call := func(action string, payload, out any) {
		t.Helper()
		gen, err := localipc.Call(t.Context(), dir, id, os.Getpid(), action, payload, out)
		require.NoError(t, err)
		require.Equal(t, f.generation, gen)
		id.Generation = gen
	}
	var status struct {
		Ready, Reconnecting, IdentitySaved, TunnelOnline bool
		NodeUUID                                         string
	}
	call("status", nil, &status)
	require.False(t, status.Ready)
	require.True(t, status.Reconnecting)
	require.True(t, status.IdentitySaved)
	require.False(t, status.TunnelOnline)
	require.Equal(t, cfg.NodeUUID, status.NodeUUID)

	// 重连过程中也不能越过守护实例接管检查。
	file := filepath.Join(dir, "unresolved.pid")
	require.NoError(t, os.WriteFile(file, nil, 0600))
	var p workerStopPreview
	call("preview_stop", nil, &p)
	require.NotEmpty(t, p.Blocked)
	_, err := localipc.Call(t.Context(), dir, id, os.Getpid(), "prepare_stop",
		workerStopPreparePayload{OperationID: "blocked", Fingerprint: p.Fingerprint}, nil)
	require.True(t, localipc.IsCode(err, localipc.ErrorUnavailable))
	require.NoError(t, ctx.Err())

	require.NoError(t, os.Remove(file))
	call("preview_stop", nil, &p)
	require.Empty(t, p.Blocked)
	var prep struct{ Ticket string }
	call("prepare_stop", workerStopPreparePayload{OperationID: "stop", Fingerprint: p.Fingerprint}, &prep)
	require.NotEmpty(t, prep.Ticket)
	var result struct{ Submitted bool }
	call("commit_stop", workerStopActionPayload{OperationID: "stop", Ticket: prep.Ticket}, &result)
	require.True(t, result.Submitted)
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("停机回执后重连未结束")
	}
}

func TestManagedWorkerIPCIdentityAndGeneration(t *testing.T) {
	for _, phase := range []string{"first", "reconnect"} {
		t.Run(phase, func(t *testing.T) {
			observed := make(chan struct{})
			release := make(chan struct{})
			addr := testRegistrationServer(t, func(ctx context.Context) (*workerpb.RegisterResponse, error) {
				close(observed)
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-release:
					return &workerpb.RegisterResponse{NodeUuid: "node-a", NodeSecret: "test-value"}, nil
				}
			})
			dir := t.TempDir()
			etc := filepath.Join(dir, "etc")
			t.Setenv(managedsvc.WorkDirEnv, filepath.Join(dir, "lobby"))
			cfg := register.Config{ControlPlaneAddr: addr, Host: "127.0.0.1", NodeName: "lobby"}
			binding, err := register.NewBinding(addr, grpctransport.ClientTLS{})
			require.NoError(t, err)
			token := filepath.Join(etc, "jmctl-enroll.token")
			if phase == "first" {
				cfg.EnrollToken = "test-value"
				require.NoError(t, os.Mkdir(etc, 0700))
				require.NoError(t, os.WriteFile(token, []byte(cfg.EnrollToken), 0600))
			} else {
				cfg.NodeUUID, cfg.NodeSecret = "node-a", "test-value"
				require.NoError(t, register.SaveBinding(etc, binding))
				require.NoError(t, register.SaveIdentity(etc, &register.Identity{NodeUUID: cfg.NodeUUID, NodeSecret: cfg.NodeSecret, NodeName: cfg.NodeName}))
			}
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			h := newWorkerLocalManagementHandler(process.NewManager(dir), 27)
			var server *localipc.Server
			result := make(chan error, 1)
			go func() {
				_, ipc, e := h.registerWithManagement(ctx, dir, etc, token, cfg, binding)
				server = ipc
				result <- e
			}()
			select {
			case <-observed:
			case err := <-result:
				t.Fatalf("注册提前结束: %v", err)
			case <-ctx.Done():
				t.Fatal("未收到注册请求")
			}
			id := localipc.Identity{DeploymentID: localipc.DeploymentIDForRoot(dir), Role: localipc.RoleWorker, NodeID: "lobby"}
			var state struct {
				Ready, Reconnecting, TunnelOnline bool
				NodeUUID                          string
			}
			probe, stop := context.WithTimeout(ctx, time.Second)
			gen, err := localipc.Call(probe, dir, id, os.Getpid(), "status", nil, &state)
			stop()
			if phase == "first" {
				require.Error(t, err, "首次注册未持久化前不得开启本机管理端点")
				require.NoFileExists(t, register.IdentityPath(etc))
			} else {
				require.NoError(t, err)
				require.True(t, state.Reconnecting)
				id.Generation = gen
			}
			close(release)
			require.NoError(t, <-result)
			require.NotNil(t, server)
			defer server.Close()
			require.FileExists(t, register.IdentityPath(etc))
			h.attachTunnel(func() bool { return true })
			gen, err = localipc.Call(ctx, dir, id, os.Getpid(), "status", nil, &state)
			require.NoError(t, err)
			require.Equal(t, h.generation, gen)
			require.False(t, state.Reconnecting)
			require.True(t, state.Ready)
			require.True(t, state.TunnelOnline)
			require.Equal(t, "node-a", state.NodeUUID)
		})
	}
}
