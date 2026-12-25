//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// setupCluster 在给定端口基址上启动 CP+Worker，建管理员、等节点注册，返回已认证 client 与节点 ID。
// 端口分配：HTTP=base，CP gRPC=base+20，Worker gRPC=base+21，Worker WS=base+22。
//
// e2eWSSecret 是插件桥（/ws/plugin-bridge）的 JWT 密钥：显式下发给 CP，使假探针能在测试侧
// 签出与 CP 同源的 token（CP 默认会生成随机密钥落盘，测试无从得知）。
func setupCluster(t *testing.T, base int) (*e2eClient, uint, string) {
	t.Helper()
	projectRoot := findProjectRoot(t)

	httpPort := strconv.Itoa(base)
	cpGRPCPort := strconv.Itoa(base + 20)
	workerGRPCPort := strconv.Itoa(base + 21)
	workerWSPort := strconv.Itoa(base + 22)
	addr := "http://127.0.0.1:" + httpPort

	tmpRoot := t.TempDir()
	dataDir := filepath.Join(tmpRoot, "data")
	serversDir := filepath.Join(tmpRoot, "servers")
	dbDSN := "file:e2e-" + strconv.FormatInt(time.Now().UnixNano(), 10) + "?mode=memory&cache=shared"

	cpCmd := exec.Command("go", "run", "./apps/control-plane")
	cpCmd.Dir = projectRoot
	cpCmd.Env = append(os.Environ(),
		"JIANMANAGER_SERVER_PORT="+httpPort,
		"JIANMANAGER_DATABASE_DRIVER=sqlite",
		"JIANMANAGER_DATABASE_DSN="+dbDSN,
		"JIANMANAGER_GRPC_PORT="+cpGRPCPort,
		"JIANMANAGER_DATA_DIR="+dataDir,
		"JIANMANAGER_LOG_LEVEL="+e2eCPLogLevel,
		"JIANMANAGER_LOG_FORMAT=text",
		// 终端 token 由 CP 签发、Worker WS 校验，二者 JWT secret 必须一致。
		"JIANMANAGER_JWT_SECRET=e2e-test-secret",
		// 插件桥 token 走独立的 WS 密钥：显式指定，使假探针能在测试侧签出与 CP 同源的凭据。
		// 不指定时 CP 会生成随机密钥落盘，测试无法得知，也就无法冒充探针连入。
		"JIANMANAGER_JWT_WS_SECRET="+e2eWSSecret,
	)
	cpCmd.Stdout = os.Stdout
	cpCmd.Stderr = os.Stderr
	cpCmd.WaitDelay = 10 * time.Second
	prepareProcessTree(cpCmd)
	require.NoError(t, cpCmd.Start(), "启动 Control Plane 失败")
	t.Cleanup(func() { stopProcessTree(cpCmd) })
	require.NoError(t, waitForReady(addr, 40*time.Second), "Control Plane 未就绪")

	client := &e2eClient{baseURL: addr, client: &http.Client{Timeout: 10 * time.Second}}
	resp, data, err := client.request("POST", "/api/v1/setup", map[string]string{
		"username": "admin",
		"password": "e2e-password-123",
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, resp.StatusCode, "setup 失败: %s", string(data))
	client.token = parseJSON(t, data)["accessToken"].(string)
	require.NotEmpty(t, client.token, "accessToken 为空")
	enrollToken := issueEnrollToken(t, client, "e2e-worker")

	workerCmd := exec.Command("go", "run", "./apps/worker")
	workerCmd.Dir = projectRoot
	workerCmd.Env = append(os.Environ(),
		"JIANMANAGER_CONTROL_PLANE_GRPC=127.0.0.1:"+cpGRPCPort,
		"JIANMANAGER_GRPC_PORT="+workerGRPCPort,
		"JIANMANAGER_WS_PORT="+workerWSPort,
		"JIANMANAGER_HOST=127.0.0.1", // 注册为回环，使 CP 终端代理稳定回拨 Worker WS
		"JIANMANAGER_NODE_NAME=e2e-worker",
		"JIANMANAGER_DATA_DIR="+dataDir,
		"JIANMANAGER_WORK_DIR="+serversDir,
		"JIANMANAGER_ENROLL_TOKEN="+enrollToken,
		"JIANMANAGER_JWT_SECRET=e2e-test-secret",
		// 替身实例进程不响应优雅 stop，缩短超时使停止快速回退强杀（验收 5 需实例尽快停、Bot 随之断开）。
		"JIANMANAGER_GRACEFUL_STOP_TIMEOUT=2s",
	)
	workerCmd.Stdout = os.Stdout
	workerCmd.Stderr = os.Stderr
	workerCmd.WaitDelay = 10 * time.Second
	prepareProcessTree(workerCmd)
	require.NoError(t, workerCmd.Start(), "启动 Worker 失败")
	t.Cleanup(func() { stopProcessTree(workerCmd) })

	var nodeID uint
	for i := 0; i < 30; i++ {
		_, data, err := client.request("GET", "/api/v1/nodes", nil)
		if err == nil {
			nodes := parseJSONArray(t, data)
			if len(nodes) > 0 {
				nodeID = uint(nodes[0].(map[string]interface{})["id"].(float64))
				break
			}
		}
		time.Sleep(1 * time.Second)
	}
	require.NotZero(t, nodeID, "Worker 未在 30s 内注册到 Control Plane")
	t.Logf("集群就绪：节点 ID=%d，HTTP=%s", nodeID, addr)
	return client, nodeID, projectRoot
}

// --- 状态轮询辅助 ---

func requireInstanceState(t *testing.T, client *e2eClient, instanceID uint, want string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last string
	for time.Now().Before(deadline) {
		_, data, err := client.request("GET", fmt.Sprintf("/api/v1/instances/%d", instanceID), nil)
		if err == nil {
			last = parseJSON(t, data)["status"].(string)
			if last == want {
				return
			}
			if last == "CRASHED" && want != "CRASHED" {
				t.Fatalf("实例意外 CRASHED（期望 %s）", want)
			}
		}
		time.Sleep(1 * time.Second)
	}
	t.Fatalf("实例未在 %s 内进入 %s（最后状态 %s）", timeout, want, last)
}
