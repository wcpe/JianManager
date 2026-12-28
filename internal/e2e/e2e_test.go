//go:build e2e

// Package e2e 包含端到端集成测试，需要真实启动 Control Plane 和 Worker Node 进程。
// 运行方式：go test -tags=e2e -run TestE2E ./internal/e2e/ -v
// 或：make e2e
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// e2eClient 封装 E2E 测试的 HTTP 客户端。
type e2eClient struct {
	baseURL string
	token   string
	client  *http.Client
}

// request 发送 HTTP 请求并返回响应。
func (c *e2eClient) request(method, path string, body interface{}) (*http.Response, []byte, error) {
	return c.requestContext(context.Background(), method, path, body)
}

func (c *e2eClient) requestContext(ctx context.Context, method, path string, body any) (*http.Response, []byte, error) {
	var reqBody io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, nil, fmt.Errorf("序列化请求体失败: %w", err)
		}
		reqBody = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reqBody)
	if err != nil {
		return nil, nil, fmt.Errorf("创建请求失败: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("发送请求失败: %w", err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp, nil, fmt.Errorf("读取响应失败: %w", err)
	}

	return resp, data, nil
}

// parseJSON 解析 JSON 响应。
func parseJSON(t *testing.T, data []byte) map[string]interface{} {
	t.Helper()
	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("解析 JSON 失败: %v\nbody: %s", err, string(data))
	}
	return m
}

// parseJSONArray 解析 JSON 数组响应。
func parseJSONArray(t *testing.T, data []byte) []interface{} {
	t.Helper()
	var arr []interface{}
	if err := json.Unmarshal(data, &arr); err != nil {
		t.Fatalf("解析 JSON 数组失败: %v\nbody: %s", err, string(data))
	}
	return arr
}

// issueEnrollToken 通过已认证 CP API 签发本次 Worker 首次注册所需的一次性 token。
func issueEnrollToken(t *testing.T, client *e2eClient, nodeName string) string {
	t.Helper()
	resp, data, err := client.request("POST", "/api/v1/nodes/enroll-token", map[string]interface{}{
		"nodeName":   nodeName,
		"ttlMinutes": 5,
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, resp.StatusCode, "签发 enrollment token 失败: %s", string(data))
	token, _ := parseJSON(t, data)["token"].(string)
	require.NotEmpty(t, token, "enrollment token 为空")
	return token
}

// 以持续读取标准输入的进程模拟运行中实例，生命周期由 Worker 决定。
func instanceCommand() string {
	if runtime.GOOS == "windows" {
		return "more > NUL"
	}
	return "exec cat >/dev/null"
}

// TestE2E_InstanceFullLifecycle 端到端验证实例全生命周期。
// 启动 CP → setup → 登录 → 建实例 → 启动 → 验证 RUNNING → 停止 → 验证 STOPPED → 删除。
func TestE2E_InstanceFullLifecycle(t *testing.T) {
	client, nodeID, _ := setupCluster(t)
	resp, data, err := client.request("GET", "/api/v1/nodes", nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Len(t, parseJSONArray(t, data), 1)

	// 创建实例
	resp, data, err = client.request("POST", "/api/v1/instances", map[string]interface{}{
		"nodeId":       nodeID,
		"name":         "e2e-test-instance",
		"type":         "minecraft_java",
		"processType":  "direct",
		"startCommand": instanceCommand(),
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, resp.StatusCode, "创建实例失败: %s", string(data))

	instance := parseJSON(t, data)
	instanceID := uint(instance["id"].(float64))
	instanceUUID := instance["uuid"].(string)
	t.Logf("实例已创建: id=%d uuid=%s", instanceID, instanceUUID)

	// 验证实例状态为 STOPPED
	assert.Equal(t, "STOPPED", instance["status"])

	// 启动实例
	resp, data, err = client.request("POST", fmt.Sprintf("/api/v1/instances/%d/start", instanceID), nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, "启动实例失败: %s", string(data))

	requireInstanceState(t, client, instanceID, "RUNNING", 15*time.Second)
	resp, data, err = client.request("POST", fmt.Sprintf("/api/v1/instances/%d/stop", instanceID), nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, "停止实例失败: %s", data)
	requireInstanceState(t, client, instanceID, "STOPPED", 15*time.Second)

	resp, data, err = client.request("DELETE", fmt.Sprintf("/api/v1/instances/%d", instanceID), nil)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, resp.StatusCode, "删除实例失败: %s", string(data))

	// 确认实例已删除
	resp, _, err = client.request("GET", fmt.Sprintf("/api/v1/instances/%d", instanceID), nil)
	require.NoError(t, err)
	assert.Equal(t, http.StatusNotFound, resp.StatusCode, "删除后仍能查询到实例")

	t.Log("E2E 实例全生命周期测试通过")
}

// e2eCPLogLevel 是端到端测试里 Control Plane 的日志级别。
//
// 默认 info；设 E2E_CP_LOG_LEVEL=debug 可在排障时拿到托管帧解析、事件分流等细节，
// 而不必改代码重编译。
var e2eCPLogLevel = func() string {
	if v := os.Getenv("E2E_CP_LOG_LEVEL"); v != "" {
		return v
	}
	return "info"
}()
