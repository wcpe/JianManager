package process

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	containertypes "github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"github.com/moby/moby/client/pkg/versions"
)

// CheckDockerUpgrade 针对旧 Worker 的本机运行记录，在切换程序前检查目标客户端的最低 API。
// 普通节点不要求安装引擎。在线停机仍须经 Worker 自己的容器归属预检。
func CheckDockerUpgrade(ctx context.Context, dir string) error {
	_, err := VerifyUpgradeEngine(ctx, dir, "")
	return err
}

// VerifyUpgradeEngine 返回已核对的本机端点摘要。停机后即使容器记录已清理，
// 切换或续办仍须复核预览时的端点，不能临时借用另一台引擎的版本结果。
func VerifyUpgradeEngine(ctx context.Context, dir, expected string) (string, error) {
	endpoint := dockerEngineDigest()
	if expected != "" && expected != endpoint {
		return "", errors.New("Docker 引擎端点与升级预览不一致")
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	manager := NewManager(dir)
	owner, err := manager.dockerOwner()
	if err != nil {
		return "", err
	}
	known := make(map[string]bool)
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), dockerRunSuffix) {
			run, ok := manager.readDockerRun(entry, owner)
			if !ok {
				return "", errors.New("Docker 容器记录、节点归属或引擎端点不一致")
			}
			known[run.Instance] = true
		}
		if entry.Name() == InstanceIndexFilename {
			if !entry.Type().IsRegular() || manager.legacyDockerHints(known) != nil {
				return "", errors.New("无法核对节点 Docker 实例清单")
			}
		}
	}
	if len(known) == 0 && expected == "" {
		return "", nil
	}
	if !localDockerEndpoint(os.Getenv(client.EnvOverrideHost)) {
		return "", errors.New("不能通过非本机端点确认节点 Docker API 版本")
	}
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, err := CheckDockerAvailable(probe); err != nil {
		return "", err
	}
	return endpoint, nil
}

// legacyEngineUnrelated 只在本机旧引擎拒绝版本协商，且节点没有 Docker 记录时调用。
// 新 SDK 不管理旧 API 的容器。只允许 GET 一份有界清单，不能重试写操作、跟随重定向或访问其他端点。
func (m *Manager) legacyEngineUnrelated(ctx context.Context, engine engineClient) bool {
	ping, err := engine.Ping(ctx, client.PingOptions{})
	if err != nil || !strings.HasPrefix(ping.APIVersion, "1.") {
		return false
	}
	minor, err := strconv.Atoi(strings.TrimPrefix(ping.APIVersion, "1."))
	if err != nil || minor < 24 || "1."+strconv.Itoa(minor) != ping.APIVersion || !versions.LessThan(ping.APIVersion, client.MinAPIVersion) {
		return false
	}
	dial := engine.Dialer()
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) }}
	defer transport.CloseIdleConnections()
	url := fmt.Sprintf("http://localhost/v1.%d/containers/json?all=1&limit=%d", minor, maxScannedContainers+1)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	res, err := transport.RoundTrip(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return false
	}
	const maxBytes = 8 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if err != nil || len(raw) > maxBytes {
		return false
	}
	var list []containertypes.Summary
	if json.Unmarshal(raw, &list) != nil || list == nil || len(list) > maxScannedContainers {
		return false
	}
	for _, c := range list {
		if c.ID == "" || len(c.Names) == 0 || c.Mounts == nil || c.Labels == nil || m.mountsDockerWorkDir(c) {
			return false
		}
		for _, label := range []string{containerManagedLabelKey, containerInstanceLabelKey, containerWorkerLabelKey} {
			if _, present := c.Labels[label]; present {
				return false
			}
		}
		for _, name := range c.Names {
			if name == "" || strings.HasPrefix(strings.TrimPrefix(name, "/"), containerNamePrefix) {
				return false
			}
		}
	}
	return ctx.Err() == nil
}
