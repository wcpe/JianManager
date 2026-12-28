//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

// 每个测试进程只编译一遍。只编译测试或跳过真机验收时不构建服务。
var (
	buildServices sync.Once
	binaryDir     string
	buildErr      error
)

func TestMain(m *testing.M) {
	defer func() {
		if binaryDir != "" {
			if err := os.RemoveAll(binaryDir); err != nil {
				panic(err)
			}
		}
	}()
	m.Run()
}

func prepareServices(t *testing.T) {
	t.Helper()
	buildServices.Do(func() {
		binaryDir, buildErr = os.MkdirTemp("", "jm-e2e-bin-")
		if buildErr != nil {
			return
		}
		cmd := exec.CommandContext(t.Context(), "go", "build", "-o", binaryDir, "../../apps/control-plane", "../../apps/worker")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		buildErr = cmd.Run()
	})
	require.NoError(t, buildErr, "编译验收服务失败")
}

// 同时持有三个监听器，避免系统分配重复端口。启动服务前只释放对应的端口。
func servicePort(t *testing.T) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	release := sync.OnceFunc(func() { require.NoError(t, ln.Close()) })
	t.Cleanup(release)
	return strconv.Itoa(ln.Addr().(*net.TCPAddr).Port), release
}

// 直接启动已构建的程序。子进程输出沿用测试进程的诊断通道，不依赖任何日志判定就绪。
func startService(t *testing.T, dir, name string, env ...string) <-chan error {
	t.Helper()
	binary := filepath.Join(binaryDir, name)
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	config := filepath.Join(dir, name+".yml")
	require.NoError(t, os.WriteFile(config, []byte("{}\n"), 0600))
	cmd := exec.Command(binary, config)
	cmd.Dir = dir
	for _, value := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(value), "JIANMANAGER_") {
			cmd.Env = append(cmd.Env, value)
		}
	}
	cmd.Env = append(cmd.Env, env...)
	return startTestProcess(t, cmd, name)
}

func startTestProcess(t *testing.T, cmd *exec.Cmd, name string) <-chan error {
	t.Helper()
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	prepareProcessTree(cmd)
	require.NoError(t, cmd.Start(), "启动 %s 失败", name)
	exit := make(chan error, 1)
	go func() { exit <- cmd.Wait(); close(exit) }()
	t.Cleanup(func() {
		select {
		case <-exit:
		default:
			killProcessTree(cmd)
			<-exit
		}
	})
	return exit
}

func waitForService(ctx context.Context, exit <-chan error, probe func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	var last error
	for {
		if last = probe(ctx); last == nil {
			return nil
		}
		select {
		case err := <-exit:
			return fmt.Errorf("就绪前服务已退出: %w", errors.Join(err, last))
		case <-ctx.Done():
			return fmt.Errorf("等待服务就绪失败: %w", errors.Join(ctx.Err(), last))
		case <-ticker.C:
		}
	}
}

// setupCluster 启动独立的面板与节点，返回已认证客户端、节点 ID 和插件桥地址。
func setupCluster(t *testing.T) (*e2eClient, uint, string) {
	t.Helper()
	return setupClusterWithWorker(t, t.TempDir())
}

func setupClusterWithWorker(t *testing.T, dir string, extraEnv ...string) (*e2eClient, uint, string) {
	t.Helper()
	prepareServices(t)
	httpPort, freeHTTP := servicePort(t)
	grpcPort, freeGRPC := servicePort(t)
	wsPort, freeWS := servicePort(t)
	cpDir := filepath.Join(dir, "cp")
	workerDir := filepath.Join(dir, "worker")
	require.NoError(t, os.Mkdir(cpDir, 0700))
	freeHTTP()
	freeGRPC()
	cpExit := startService(t, dir, "control-plane",
		"JIANMANAGER_SERVER_HOST=127.0.0.1",
		"JIANMANAGER_SERVER_DEV_MODE=true",
		"JIANMANAGER_SERVER_PORT="+httpPort,
		"JIANMANAGER_DATABASE_DRIVER=sqlite",
		"JIANMANAGER_DATABASE_DSN="+filepath.Join(cpDir, "jianmanager.db"),
		"JIANMANAGER_GRPC_PORT="+grpcPort,
		"JIANMANAGER_DATA_DIR="+cpDir,
		"JIANMANAGER_LOG_LEVEL="+e2eCPLogLevel,
		"JIANMANAGER_LOG_FORMAT=text",
		"JIANMANAGER_JWT_WS_SECRET="+e2eWSSecret,
	)
	client := &e2eClient{baseURL: "http://127.0.0.1:" + httpPort, client: &http.Client{Timeout: 10 * time.Second}}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	require.NoError(t, waitForService(ctx, cpExit, func(ctx context.Context) error {
		resp, _, err := client.requestContext(ctx, http.MethodGet, "/api/v1/setup/status", nil)
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusOK {
			return errors.New(resp.Status)
		}
		return nil
	}), "Control Plane 未就绪")
	resp, data, err := client.request("POST", "/api/v1/setup", map[string]string{
		"username": "admin", "password": "e2e-password-123",
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, resp.StatusCode, "setup 失败: %s", data)
	client.token, _ = parseJSON(t, data)["accessToken"].(string)
	require.NotEmpty(t, client.token)
	enrollToken := issueEnrollToken(t, client, "e2e-worker")
	freeWS()
	workerEnv := []string{
		"JIANMANAGER_CONTROL_PLANE_GRPC=127.0.0.1:" + grpcPort,
		"JIANMANAGER_WS_PORT=" + wsPort,
		"JIANMANAGER_HOST=127.0.0.1",
		"JIANMANAGER_NODE_NAME=e2e-worker",
		"JIANMANAGER_DATA_DIR=" + workerDir,
		"JIANMANAGER_WORK_DIR=" + filepath.Join(dir, "servers"),
		"JIANMANAGER_ENROLL_TOKEN=" + enrollToken,
		"JIANMANAGER_GRACEFUL_STOP_TIMEOUT=2s",
	}
	workerExit := startService(t, dir, "worker", append(workerEnv, extraEnv...)...)
	ctxWorker, cancelWorker := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancelWorker()
	var nodeID uint
	require.NoError(t, waitForService(ctxWorker, workerExit, func(ctx context.Context) error {
		r, data, err := client.requestContext(ctx, http.MethodGet, "/api/v1/nodes", nil)
		if err != nil {
			return err
		}
		if r.StatusCode != http.StatusOK {
			return errors.New(r.Status)
		}
		var nodes []struct {
			ID   uint
			Name string
		}
		if err = json.Unmarshal(data, &nodes); err != nil {
			return err
		}
		if len(nodes) != 1 || nodes[0].ID == 0 || nodes[0].Name != "e2e-worker" {
			return fmt.Errorf("等待测试节点注册，已注册 %d 个节点", len(nodes))
		}
		// 注册返回后才装配桥接服务，等监听成功再下发实例操作。
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", "127.0.0.1:"+wsPort)
		if err != nil {
			return err
		}
		conn.Close()
		nodeID = nodes[0].ID
		return nil
	}), "Worker 未就绪")
	return client, nodeID, "ws://127.0.0.1:" + wsPort + "/ws/plugin-bridge"
}

func requireInstanceState(t *testing.T, client *e2eClient, instanceID uint, want string, timeout time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	err := waitForService(ctx, nil, func(ctx context.Context) error {
		r, data, err := client.requestContext(ctx, http.MethodGet, fmt.Sprintf("/api/v1/instances/%d", instanceID), nil)
		if err != nil {
			return err
		}
		require.Equal(t, http.StatusOK, r.StatusCode)
		var instance struct{ Status string }
		require.NoError(t, json.Unmarshal(data, &instance))
		if instance.Status == want {
			return nil
		}
		require.NotEqual(t, "CRASHED", instance.Status, "实例意外崩溃，期望 %s", want)
		return fmt.Errorf("实例状态为 %s，等待 %s", instance.Status, want)
	})
	require.NoError(t, err)
}

func TestClusterReadiness(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pending := errors.New("节点尚未注册")
		start := time.Now()
		calls := 0
		err := waitForService(t.Context(), nil, func(context.Context) error {
			calls++
			if calls < 3 {
				return pending
			}
			return nil
		})
		require.NoError(t, err)
		require.Equal(t, 3, calls)
		require.Equal(t, 400*time.Millisecond, time.Since(start))

		exited := errors.New("服务退出")
		done := make(chan error, 1)
		done <- exited
		probe := func(context.Context) error { return pending }
		err = waitForService(t.Context(), done, probe)
		require.ErrorIs(t, err, exited)
		require.ErrorIs(t, err, pending)
		require.Equal(t, 400*time.Millisecond, time.Since(start))

		ctx, cancel := context.WithTimeout(t.Context(), 350*time.Millisecond)
		defer cancel()
		err = waitForService(ctx, nil, probe)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorIs(t, err, pending)
		require.Equal(t, 750*time.Millisecond, time.Since(start))
		require.ErrorIs(t, waitForService(ctx, nil, func(context.Context) error { t.Fatal("过期后不再发出请求"); return nil }), context.DeadlineExceeded)
	})
}
