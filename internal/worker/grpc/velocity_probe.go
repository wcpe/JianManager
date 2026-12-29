package grpc

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/wcpe/JianManager/proto/workerpb"
)

// DeployVelocityProbe 只安装托管插件。旧 Worker 不支持该 RPC，不能让它把身份写到 Bukkit 目录。
func (s *Server) DeployVelocityProbe(ctx context.Context, req *workerpb.DeployServerProbeRequest) (*workerpb.DeployServerProbeResponse, error) {
	return s.deployProbe(ctx, req, true)
}

func validVelocityDeployment(root string, req *workerpb.DeployServerProbeRequest) bool {
	if req.ConfigYaml != "" || len(req.Jar) != 0 || len(req.LibrariesZip) != 0 || strings.TrimSpace(req.DownloadUrl) == "" {
		return false
	}
	var identity struct {
		SchemaVersion                              int
		InstanceID, Provider, Endpoint, Credential string
	}
	if json.Unmarshal([]byte(req.IdentityJson), &identity) != nil || identity.SchemaVersion != 1 ||
		identity.InstanceID == "" || identity.InstanceID != req.InstanceUuid || identity.Provider != "jianmanager" ||
		strings.TrimSpace(identity.Credential) == "" {
		return false
	}
	addr, err := url.Parse(identity.Endpoint)
	if err != nil || addr.Scheme != "ws" || addr.Hostname() != "127.0.0.1" || addr.Port() == "" ||
		addr.Path != "/ws/plugin-bridge" || addr.User != nil || addr.RawQuery != "" || addr.Fragment != "" {
		return false
	}
	config, err := os.Lstat(filepath.Join(root, "velocity.toml"))
	if err != nil || !config.Mode().IsRegular() {
		return false
	}
	for _, dir := range []string{"plugins", filepath.Join("plugins", "serverprobe")} {
		info, err := os.Lstat(filepath.Join(root, dir))
		if !errors.Is(err, os.ErrNotExist) && (err != nil || !info.IsDir()) {
			return false
		}
	}
	return true
}

func isManagedVelocityJar(candidate string) bool {
	jar, err := zip.OpenReader(candidate)
	if err != nil {
		return false
	}
	defer func() { _ = jar.Close() }()
	if _, err = fs.Stat(jar, "top/wcpe/mc/plugin/serverprobe/core/control/ControlPlaneModeService.class"); err != nil {
		return false
	}
	f, err := jar.Open("velocity-plugin.json")
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	var plugin struct{ ID string }
	b, err := io.ReadAll(io.LimitReader(f, 64<<10))
	return err == nil && json.Unmarshal(b, &plugin) == nil && plugin.ID == "serverprobe"
}

func writeVelocityIdentity(dir, target string, body []byte) error {
	f, err := os.CreateTemp(dir, ".agent-identity-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.Write(body)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), target)
}

func installVelocityProbe(dir, candidate, identity string) error {
	if !isManagedVelocityJar(candidate) {
		return errors.New("制品缺少 Velocity 托管探针实现")
	}
	folder := filepath.Join(dir, "serverprobe")
	if os.MkdirAll(folder, 0o700) != nil {
		return errors.New("创建 Velocity 探针目录失败")
	}
	name := filepath.Join(folder, "agent-identity.json")
	info, err := os.Lstat(name)
	exists := err == nil
	var old []byte
	if exists {
		if !info.Mode().IsRegular() || info.Size() > 64<<10 {
			return errors.New("Velocity 身份文件不符合要求")
		}
		old, err = os.ReadFile(name)
	}
	if err != nil && (exists || !errors.Is(err, os.ErrNotExist)) {
		return errors.New("读取既有 Velocity 托管身份失败")
	}
	if writeVelocityIdentity(folder, name, []byte(identity)) != nil {
		return errors.New("写入 Velocity 托管身份失败")
	}
	if os.Rename(candidate, filepath.Join(dir, serverProbeJarName)) != nil {
		if exists {
			err = writeVelocityIdentity(folder, name, old)
		} else {
			err = os.Remove(name)
		}
		if err != nil {
			return errors.New("替换 Velocity 插件失败，请核对托管身份")
		}
		return errors.New("替换 Velocity 插件失败，已恢复原身份")
	}
	return nil
}
