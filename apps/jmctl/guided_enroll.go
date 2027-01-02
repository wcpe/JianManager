package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func checkGuidedMirror(g *guidedOptions) error {
	if g.MirrorDir == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "--no-pager", "--no-replace-objects", "--git-dir="+g.MirrorDir, "rev-parse", "--is-bare-repository", "--show-object-format", "refs/heads/main^{commit}")
	cmd.Env = []string{"LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_ALLOW_PROTOCOL="}
	b, e := cmd.Output()
	parts := strings.Fields(string(b))
	if e != nil || len(parts) != 3 || parts[0] != "true" || parts[1] != "sha1" || len(parts[2]) != 40 || !isLowerHex(parts[2]) {
		return errors.New("本地镜像需要 Git 和包含 main 提交的 SHA-1 裸仓库")
	}
	return nil
}

// A local enrollment never copies credentials to a different deployment or
// a network endpoint. Retain the normal service and TLS identity checks.
func localWebToken(t componentTarget, w installWorkerConfig) ([]byte, error) {
	c, ok := findManifestServiceComponent(t.Manifest, "control-plane", "")
	if !ok || !c.Managed || c.ServiceScope != t.Component.ServiceScope || c.GRPCBind != "127.0.0.1" {
		return nil, errRefused
	}
	var cfg installCPConfig
	if readInstallConfig(t.Root, c, &cfg) != nil || cfg.Server.Deployment != "production" || cfg.FirstRun == nil || cfg.FirstRun.Worker != w.Name ||
		cfg.DataDir != filepath.Join(t.Root, c.DataPath) || !w.GRPC.TLS.Enabled || w.ControlPlane != net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.GRPC.Port)) || validateInstallWorkerBinding(t.Component, w) != nil || checkLocalPanelTLS(t.Root, "127.0.0.1", cfg, w) != nil {
		return nil, errors.New("本机节点、面板或 TLS 绑定不一致，拒绝读取授权")
	}
	etc := filepath.Join(cfg.DataDir, "etc")
	if err := checkBackupPrivate(etc); err != nil {
		return nil, err
	}
	raw, e := privateInput(filepath.Join(etc, "local-enroll.json"), 1024)
	defer clear(raw)
	var v struct {
		ID       uint
		Deadline int64
		Token    string
	}
	if e != nil || json.Unmarshal(raw, &v) != nil || v.ID == 0 || v.Deadline <= time.Now().Unix() || !strings.HasPrefix(v.Token, "jmet_") || strings.ContainsAny(v.Token, " \n\t\r\x00") {
		return nil, errors.New("未找到有效授权，请在 Web 首次配置中授权本机 Worker 后重试")
	}
	return []byte(v.Token), nil
}
