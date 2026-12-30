//go:build windows || linux

package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"github.com/wcpe/JianManager/internal/localipc"
	"github.com/wcpe/JianManager/internal/platform/managedsvc"
	"github.com/wcpe/JianManager/internal/version"
)

func TestManagedControlPlaneUsesInstallationSecret(t *testing.T) {
	dir := t.TempDir()
	cfgFile := filepath.Join(dir, "control-plane.yml")
	data := filepath.Join(dir, "data")
	t.Setenv("JIANMANAGER_DATA_DIR", data)
	t.Setenv("JIANMANAGER_DATABASE_DSN", "")
	t.Setenv("JIANMANAGER_DATABASE_DRIVER", "")
	cfgText := fmt.Sprintf("server:\n  host: 127.0.0.1\ndatabase:\n  driver: sqlite\n  dsn: %q\n", filepath.Join(data, "jianmanager.db"))
	require.NoError(t, os.WriteFile(cfgFile, []byte(cfgText), 0600))
	t.Setenv("JIANMANAGER_JMCTL_MANAGED", "1")
	t.Setenv(managedsvc.WorkDirEnv, dir)
	t.Setenv("JIANMANAGER_JWT_SECRET", "unmanaged")
	_, err := loadControlPlaneConfig(cfgFile)
	require.ErrorContains(t, err, "读取面板密钥")
	etc := filepath.Join(dir, "data", "etc")
	require.NoError(t, os.MkdirAll(etc, 0700))
	key := strings.Repeat("ab", 32)
	require.NoError(t, os.WriteFile(filepath.Join(etc, "jmctl-jwt.key"), []byte(key), 0600))
	for range 2 {
		cfg, err := loadControlPlaneConfig(cfgFile)
		require.NoError(t, err)
		require.Equal(t, key, cfg.JWT.Secret)
		require.Empty(t, os.Getenv("JIANMANAGER_JWT_SECRET"))
	}
	t.Setenv("JIANMANAGER_JMCTL_MANAGED", "")
	t.Setenv("JIANMANAGER_JWT_SECRET", "unmanaged")
	cfg, err := loadControlPlaneConfig(cfgFile)
	require.NoError(t, err)
	require.Equal(t, "unmanaged", cfg.JWT.Secret)
}

func TestManagedControlPlaneRequiresBothListeners(t *testing.T) {
	t.Setenv("JIANMANAGER_JMCTL_MANAGED", "1")
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer busy.Close()
	for _, role := range []string{"HTTP", "gRPC"} {
		t.Run(role, func(t *testing.T) {
			ctx, shutdown := context.WithCancel(t.Context())
			defer shutdown()
			httpAddr, grpcAddr := "127.0.0.1:0", "127.0.0.1:0"
			if role == "HTTP" {
				httpAddr = busy.Addr().String()
			} else {
				grpcAddr = busy.Addr().String()
			}
			err := serveControlPlane(ctx, shutdown, &http.Server{Addr: httpAddr}, grpc.NewServer(), grpcAddr, t.TempDir(), nil, func() { t.Fatal("监听失败时不能上报就绪") })
			require.ErrorContains(t, err, role)
		})
	}
}

func TestManagedControlPlaneLiveReadiness(t *testing.T) {
	for _, managed := range []string{"1", "0"} {
		t.Run(managed, func(t *testing.T) {
			t.Setenv("JIANMANAGER_JMCTL_MANAGED", managed)
			dir := t.TempDir()
			ctx, shutdown := context.WithCancel(t.Context())
			defer shutdown()
			var initialized atomic.Bool
			started := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				done <- serveControlPlane(ctx, shutdown, &http.Server{Addr: "127.0.0.1:0"}, grpc.NewServer(), "127.0.0.1:0", dir, func() (bool, error) { return !initialized.Load(), nil }, func() { close(started) })
			}()
			select {
			case <-started:
			case err := <-done:
				t.Fatalf("服务提前返回 %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("等待启动超时")
			}
			id := localipc.Identity{DeploymentID: localipc.DeploymentIDForRoot(dir), Role: localipc.RoleControlPlane}
			var out struct {
				Ready, SetupRequired bool
				Version              string
				Generation           uint64
			}
			request := func(action string) error {
				_, err := localipc.Call(ctx, dir, id, os.Getpid(), action, nil, &out)
				return err
			}
			if managed == "1" {
				require.Eventually(t, func() bool { return request("status") == nil }, 5*time.Second, 20*time.Millisecond)
				require.True(t, out.Ready)
				require.True(t, out.SetupRequired)
				require.Positive(t, out.Generation)
				require.Equal(t, version.Version, out.Version)
				initialized.Store(true)
				require.NoError(t, request("health"))
				require.False(t, out.SetupRequired)
			} else {
				require.Error(t, request("status"))
			}
			shutdown()
			select {
			case err := <-done:
				require.NoError(t, err)
			case <-time.After(5 * time.Second):
				t.Fatal("面板未响应取消")
			}
		})
	}
}
