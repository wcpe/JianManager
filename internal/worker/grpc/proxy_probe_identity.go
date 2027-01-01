package grpc

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gopkg.in/yaml.v3"

	"github.com/wcpe/JianManager/proto/workerpb"
)

const (
	proxyIdentityFile  = "agent-identity.json"
	proxyMetadataLimit = 64 << 10
)

// ManageProxyProbe 只处理已安装的 ServerProbe。检查不创建目录，身份写入不改变 JVM 和业务配置。
func (s *Server) ManageProxyProbe(ctx context.Context, req *workerpb.ManageProxyProbeRequest) (*workerpb.ManageProxyProbeResponse, error) {
	if req == nil || req.InstanceUuid == "" || req.BridgePort == 0 || req.BridgePort > 65535 {
		return nil, status.Error(codes.InvalidArgument, "无效的代理探针目标")
	}
	inst, ok := s.manager.GetInstance(req.InstanceUuid)
	if !ok {
		return nil, status.Error(codes.NotFound, "实例未注册")
	}
	if s.bridge == nil {
		return nil, status.Error(codes.FailedPrecondition, "节点未启用插件桥")
	}
	if req.Operation != "inspect" {
		if _, busy := s.proxyProbeWrites.LoadOrStore(req.InstanceUuid, struct{}{}); busy {
			return nil, status.Error(codes.Aborted, "已有身份变更正在执行")
		}
		defer s.proxyProbeWrites.Delete(req.InstanceUuid)
	}
	root, err := os.OpenRoot(inst.WorkDir)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "实例目录不可用")
	}
	defer root.Close()
	folder, digest, err := inspectProxyJar(root, req.Platform)
	if err != nil {
		return nil, err
	}
	defer folder.Close()
	before, err := s.proxyIdentityState(folder, req, digest)
	if err != nil {
		return nil, err
	}
	before.Connected = s.bridge.IsConnected(req.InstanceUuid)
	if req.Operation == "inspect" {
		return before, nil
	}
	if req.ExpectedRevision == "" || before.Revision != req.ExpectedRevision {
		return nil, status.Error(codes.Aborted, "代理探针状态发生变化，请重新检查")
	}
	if req.Operation == "attach" && before.IdentityState == "present" {
		return before, nil
	}
	if req.Operation != "reissue" && (req.Operation != "attach" || before.IdentityState != "missing") {
		return nil, status.Error(codes.FailedPrecondition, "已有无效身份，需要明确补发")
	}
	if !s.validProxyIdentity(req, []byte(req.IdentityJson)) {
		return nil, status.Error(codes.FailedPrecondition, "新身份不可用")
	}
	if err = ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	if err = publishProxyIdentity(folder, req.IdentityJson, before.IdentityState == "missing"); err != nil {
		return nil, status.Error(codes.Internal, "原子写入代理身份失败")
	}
	after, err := s.proxyIdentityState(folder, req, digest)
	if err != nil || after.IdentityState != "present" {
		return nil, status.Error(codes.Internal, "写入后未确认代理身份，请重新检查")
	}
	after.Changed = true
	after.Connected = s.bridge.IsConnected(req.InstanceUuid)
	return after, nil
}

// 必须同时核对平台配置和当前 jar 的入口；Velocity 实例可能也残留 config.yml。
func inspectProxyJar(root *os.Root, platform string) (*os.Root, string, error) {
	invalid := status.Error(codes.FailedPrecondition, "代理平台、目录或 ServerProbe 插件不匹配")
	if _, err := root.Lstat("server.properties"); !errors.Is(err, fs.ErrNotExist) {
		return nil, "", invalid
	}
	vel, err := root.Lstat("velocity.toml")
	folder := "ServerProbe"
	switch platform {
	case "velocity":
		if err != nil || !vel.Mode().IsRegular() {
			return nil, "", invalid
		}
		folder = "serverprobe"
	case "bungeecord":
		if !errors.Is(err, fs.ErrNotExist) || !bungeeConfig(root) {
			return nil, "", invalid
		}
	default:
		return nil, "", status.Error(codes.InvalidArgument, "不支持的代理平台")
	}
	dir, err := openProbeDirectory(root, "plugins")
	if err != nil {
		return nil, "", invalid
	}
	defer dir.Close()
	file, err := openProbeFile(dir, serverProbeJarName)
	if err != nil {
		return nil, "", invalid
	}
	defer file.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(file, 256<<20+1))
	if err != nil || n > 256<<20 || !proxyJarSupports(file, n, platform) {
		return nil, "", invalid
	}
	target, err := openProbeDirectory(dir, folder)
	if err != nil {
		return nil, "", invalid
	}
	return target, hex.EncodeToString(h.Sum(nil)), nil
}

func openProbeDirectory(root *os.Root, name string) (*os.Root, error) {
	entry, err := root.Lstat(name)
	if err != nil || !entry.IsDir() {
		return nil, fs.ErrInvalid
	}
	dir, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	current, err := dir.Stat(".")
	if err != nil || !os.SameFile(entry, current) {
		_ = dir.Close()
		return nil, fs.ErrInvalid
	}
	return dir, nil
}

func openProbeFile(root *os.Root, name string) (*os.File, error) {
	entry, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !entry.Mode().IsRegular() {
		return nil, fs.ErrInvalid
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	current, err := f.Stat()
	if err != nil || !os.SameFile(entry, current) {
		_ = f.Close()
		return nil, fs.ErrInvalid
	}
	return f, nil
}

func bungeeConfig(root *os.Root) bool {
	f, err := openProbeFile(root, "config.yml")
	if err != nil {
		return false
	}
	defer f.Close()
	var cfg struct {
		Listeners []yaml.Node
		Servers   map[string]yaml.Node
	}
	return yaml.NewDecoder(io.LimitReader(f, 2<<20)).Decode(&cfg) == nil && len(cfg.Listeners) > 0 && len(cfg.Servers) > 0
}

func proxyJarSupports(f *os.File, size int64, platform string) bool {
	z, err := zip.NewReader(f, size)
	if err != nil {
		return false
	}
	if _, err = fs.Stat(z, "top/wcpe/mc/plugin/serverprobe/core/control/ControlPlaneModeService.class"); err != nil {
		return false
	}
	desc := "bungee.yml"
	if platform == "velocity" {
		desc = "velocity-plugin.json"
	}
	r, err := z.Open(desc)
	if err != nil {
		return false
	}
	defer r.Close()
	var plugin struct{ ID, Name, Main string }
	body, err := io.ReadAll(io.LimitReader(r, proxyMetadataLimit+1))
	if err != nil || len(body) > proxyMetadataLimit {
		return false
	}
	if platform == "velocity" {
		if json.Unmarshal(body, &plugin) != nil || plugin.ID != "serverprobe" {
			return false
		}
	} else if yaml.Unmarshal(body, &plugin) != nil || plugin.Name != "ServerProbe" {
		return false
	}
	if !strings.HasPrefix(plugin.Main, "top.wcpe.mc.plugin.serverprobe.") {
		return false
	}
	_, err = fs.Stat(z, strings.ReplaceAll(plugin.Main, ".", "/")+".class")
	return err == nil
}

func (s *Server) validProxyIdentity(req *workerpb.ManageProxyProbeRequest, body []byte) bool {
	var id struct {
		SchemaVersion                              int
		Provider, InstanceID, Endpoint, Credential string
	}
	return len(body) <= proxyMetadataLimit && json.Unmarshal(body, &id) == nil && id.SchemaVersion == 1 && id.Provider == "jianmanager" && id.InstanceID == req.InstanceUuid &&
		id.Endpoint == fmt.Sprintf("ws://127.0.0.1:%d/ws/plugin-bridge", req.BridgePort) && s.bridge.AcceptsIdentity(req.InstanceUuid, id.Credential)
}

func (s *Server) proxyIdentityState(folder *os.Root, req *workerpb.ManageProxyProbeRequest, jar string) (*workerpb.ManageProxyProbeResponse, error) {
	st := "missing"
	var body []byte
	f, err := openProbeFile(folder, proxyIdentityFile)
	if err == nil {
		defer f.Close()
		body, err = io.ReadAll(io.LimitReader(f, proxyMetadataLimit+1))
		st = "invalid"
		if s.validProxyIdentity(req, body) {
			st = "present"
		}
	} else if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err != nil || len(body) > proxyMetadataLimit {
		return nil, status.Error(codes.FailedPrecondition, "身份必须是正常的本地小文件")
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%d\x00%s\x00%s\x00", req.InstanceUuid, req.Platform, req.BridgePort, jar, st)
	h.Write(body)
	return &workerpb.ManageProxyProbeResponse{JarSha256: jar, Revision: hex.EncodeToString(h.Sum(nil)), IdentityState: st}, nil
}

func publishProxyIdentity(dir *os.Root, txt string, create bool) error {
	tmp := ".identity-" + rand.Text()
	f, err := dir.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Remove(tmp) }()
	if _, err = io.WriteString(f, txt); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if create {
		return dir.Link(tmp, proxyIdentityFile)
	}
	return dir.Rename(tmp, proxyIdentityFile)
}
