package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	gnet "github.com/shirou/gopsutil/v4/net"
	"github.com/wcpe/JianManager/internal/worker/register"
)

func (d *configDocument) check(t componentTarget, old configAdminValues) error {
	data := componentDataRoot(t)
	etc := filepath.Join(data, "etc")
	if !overviewReadable(etc, true) || checkBackupPrivate(etc) != nil {
		return errors.New("组件数据或凭据目录不可用，或其权限不安全")
	}
	if t.Role == "worker" {
		if err := checkWorkerConfig(t, d.worker, etc); err != nil {
			return err
		}
	} else if err := checkPanelConfig(t, d.cp, etc); err != nil {
		return err
	}
	return d.checkPeers(t, old)
}

func configTLSPath(t componentTarget, path string) string {
	if !filepath.IsAbs(path) {
		path = filepath.Join(filepath.Dir(componentConfigPath(t)), path)
	}
	if checkBackupVolume(path) != nil {
		return ""
	}
	return path
}

func checkPanelConfig(t componentTarget, cp installCPConfig, etc string) error {
	data := componentDataRoot(t)
	db := filepath.Join(data, "jianmanager.db")
	if cp.DataDir != data || cp.Database.Driver != "sqlite" || cp.Database.DSN != db || rejectInstallLinks(db) != nil {
		return errors.New("面板数据目录或数据库路径与受管布局不符")
	}
	key, err := readConfigAdminFile(filepath.Join(etc, "jmctl-jwt.key"))
	defer clear(key)
	if err != nil || !validInstallJWTKey(key) || len(bytes.TrimSpace(key)) == 0 {
		return errors.New("面板原密钥缺失或无效")
	}
	cfg := cp.GRPC.TLS
	if !cfg.Enabled {
		if cfg.CertFile != "" || cfg.KeyFile != "" {
			return errors.New("面板 gRPC TLS 已关闭但仍指定证书或私钥")
		}
		return nil
	}
	certFile, keyFile := configTLSPath(t, cfg.CertFile), configTLSPath(t, cfg.KeyFile)
	if !overviewReadable(certFile, false) || !overviewReadable(keyFile, false) {
		return errors.New("面板 gRPC TLS 证书或私钥不可读")
	}
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return errors.New("面板 gRPC TLS 证书和私钥无效或不匹配")
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	now := time.Now()
	if err != nil || now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
		return errors.New("面板 gRPC TLS 证书无效或不在有效期内")
	}
	return nil
}

func checkWorkerConfig(t componentTarget, w installWorkerConfig, etc string) error {
	if w.DataDir != componentDataRoot(t) || w.EnrollTokenFile != filepath.Join(etc, "jmctl-enroll.token") {
		return errors.New("Worker 数据或凭据路径与受管布局不符")
	}
	host, port, err := net.SplitHostPort(w.ControlPlane)
	n, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || n == 0 || host == "" || strings.ContainsAny(host, "/@\\?# \t\r\n") {
		return errors.New("Worker 面板地址无效")
	}
	cfg := &w.GRPC.TLS
	if !cfg.Enabled && (!strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback() || cfg.CAFile != "" || cfg.ServerName != "") {
		return errors.New("Worker 必须核对并启用 gRPC TLS")
	}
	if cfg.CAFile != "" {
		cfg.CAFile = configTLSPath(t, cfg.CAFile)
		if !overviewReadable(cfg.CAFile, false) {
			return errors.New("Worker gRPC TLS CA 文件不可读")
		}
	}
	if validateInstallWorkerBinding(t.Component, w) != nil {
		return errors.New("Worker 名称、面板绑定或 TLS 材料与受管记录不符")
	}
	for _, path := range []string{w.EnrollTokenFile, register.IdentityPath(etc), register.BindingPath(etc)} {
		info, err := os.Lstat(path)
		if rejectInstallLinks(path) != nil || err == nil && (!info.Mode().IsRegular() || info.Size() > maxConfigSize) ||
			err != nil && !errors.Is(err, os.ErrNotExist) {
			return errors.New("Worker 凭据或绑定路径不安全")
		}
	}
	bound, err := register.LoadBinding(etc)
	if err != nil {
		return errors.New("Worker 本地绑定无效")
	}
	// 导入的本机别名允许与原节点身份中的显示名不同，归属由受管配置与绑定核对。
	identity, err := register.LoadIdentity(etc)
	if err != nil {
		return errors.New("Worker 本地身份无效")
	}
	if identity == nil {
		_, err := os.Lstat(w.EnrollTokenFile + ".inflight")
		if !errors.Is(err, os.ErrNotExist) || bound != nil || t.Component.InstallPhase != "pending-enrollment" {
			return errors.New("Worker 身份缺失或注册结果待核对")
		}
		return nil
	}
	if bound == nil || bound.ValidateCurrent(w.ControlPlane, *cfg) != nil || bound.CAFingerprint != t.Component.TLSMaterialFingerprint {
		return errors.New("Worker 已保存的面板绑定缺失或发生漂移")
	}
	return nil
}

func (d *configDocument) checkPeers(t componentTarget, old configAdminValues) error {
	next := d.values
	for _, c := range t.Manifest.Components {
		if c.Role == "jmctl" || c.Role == t.Role && c.NodeName == t.Worker {
			continue
		}
		raw, err := readConfigAdminFile(filepath.Join(t.Root, c.ConfigPath))
		if err != nil {
			return errors.New("无法读取同一部署内其他组件配置")
		}
		peer, err := parseConfigDocument(c.Role, raw)
		if err != nil || (c.Role == "worker" && peer.worker.Name != c.NodeName) {
			return errors.New("无法核对同一部署内其他组件端口")
		}
		if c.Role == "worker" && old.GRPCPort != next.GRPCPort {
			// 域名可能指向本机。旧地址不能失联，新地址也不能劫持已有节点。
			_, port, err := net.SplitHostPort(c.ControlPlaneAddress)
			n, parseErr := strconv.Atoi(port)
			if err != nil || parseErr != nil || c.ControlPlaneAddress != peer.worker.ControlPlane || n == old.GRPCPort || n == next.GRPCPort {
				return errors.New("gRPC 端口切换可能改变现有 Worker 的面板绑定，拒绝换绑")
			}
		}
		if c.Role != t.Role {
			cp, worker := d.cp, peer.worker
			if t.Role == "worker" {
				cp, worker = peer.cp, d.worker
			}
			if err := checkLoopbackTLS(t.Root, cp, worker); err != nil {
				return err
			}
		}
		for _, port := range []int{peer.values.HTTPPort, peer.values.GRPCPort, peer.values.WSPort} {
			if port > 0 && (port == next.HTTPPort || port == next.GRPCPort || port == next.WSPort) {
				return fmt.Errorf("TCP %d 与同一部署内的其他组件配置冲突", port)
			}
		}
	}
	return nil
}

type configPortOwner struct {
	pid        int
	generation uint64
	ports      [3]int
}

var configPortProbe = overviewProbe{registration: registeredServiceState, service: queryManagedService, ipc: callComponentIPC}

// 监听表只提供 PID，需同时核对服务注册及本机通道的部署、进程与运行代次。
func configListenerOwner(t componentTarget) configPortOwner {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c := t.Component
	reg, err := configPortProbe.registration(ctx, t.Root, c)
	if err != nil || reg.Stopped {
		return configPortOwner{}
	}
	state, err := configPortProbe.service(ctx, serviceTarget{Name: t.Role, Unit: c.ServiceName, Scope: c.ServiceScope, Managed: true})
	if err != nil || !state.Running || state.PID <= 0 {
		return configPortOwner{}
	}
	var status overviewStatus
	gen, err := configPortProbe.ipc(ctx, t, state.PID, 0, "status", nil, &status)
	if err != nil || gen == 0 || status.Role != t.Role || strings.TrimPrefix(status.Version, "v") != strings.TrimPrefix(c.Version, "v") {
		return configPortOwner{}
	}
	return configPortOwner{pid: state.PID, generation: gen}
}

func checkConfigPortChanges(t componentTarget, old, next configAdminValues, previous configPortOwner) (configPortOwner, error) {
	from := [3]int{old.HTTPPort, old.GRPCPort, old.WSPort}
	to := [3]int{next.HTTPPort, next.GRPCPort, next.WSPort}
	if from == to {
		return configPortOwner{}, nil
	}
	// 仅读取本机监听表，不绑定端口。PID 不可见或存在多个不同监听者时，不能推断归属。
	listeners, err := gnet.Connections("tcp")
	if err != nil {
		return configPortOwner{}, errors.New("无法读取本机 TCP 监听表，拒绝更改端口")
	}
	pids := map[int]int{}
	for _, conn := range listeners {
		if conn.Status != "LISTEN" {
			continue
		}
		port, pid := int(conn.Laddr.Port), int(conn.Pid)
		if seen, found := pids[port]; found && seen != pid {
			pid = 0
		}
		pids[port] = pid
	}
	var current configPortOwner
	for i, port := range to {
		if port == from[i] {
			continue
		}
		_, active := pids[from[i]]
		_, occupied := pids[port]
		if active || (occupied && previous.pid > 0) {
			current = configListenerOwner(t)
			break
		}
	}
	for i, port := range to {
		if port == from[i] {
			continue
		}
		if current.pid > 0 && pids[from[i]] == current.pid {
			current.ports[i] = from[i]
		}
		// 仅允许撤销到原服务同一代次仍持有的同一用途端口。普通 set 不携带原归属记录。
		if pid, found := pids[port]; found && (pid <= 0 || previous.ports[i] != port || previous.pid != pid ||
			current.pid != pid || current.generation != previous.generation) {
			return configPortOwner{}, fmt.Errorf("TCP %d 已在监听，请选择其他端口", port)
		}
	}
	if current.ports == [3]int{} {
		return configPortOwner{}, nil
	}
	return current, nil
}

// 只在端口相同、回环地址或与面板明确指定的 IP 相同时认定本机目标。
// 同一端口的其他域名可以属于远端面板，不做 DNS 猜测。
func localPanelHost(endpoint, bind string, port int) (string, error) {
	host, raw, err := net.SplitHostPort(endpoint)
	if err != nil || raw != strconv.Itoa(port) {
		return "", nil
	}
	ip, listener := net.ParseIP(host), net.ParseIP(bind)
	localhost := strings.EqualFold(host, "localhost")
	if !localhost && !ip.IsLoopback() && (ip == nil || !ip.Equal(listener)) {
		return "", nil
	}
	if bind == "" || (listener != nil && listener.IsUnspecified()) {
		return host, nil
	}
	// 离线预检只接受 localhost 的标准映射。其他回环地址须显式填写绑定的 IP。
	standardLocalhost := localhost && (listener.Equal(net.IPv4(127, 0, 0, 1)) || listener.Equal(net.IPv6loopback))
	if standardLocalhost || (ip != nil && ip.Equal(listener)) {
		return host, nil
	}
	return "", errors.New("本机 Worker 目标与面板 gRPC 监听地址不一致")
}

// 同机面板可从证书链离线验证服务名及 Worker 实际使用的系统或显式信任根。
func checkLoopbackTLS(root string, cp installCPConfig, worker installWorkerConfig) error {
	host, port, err := net.SplitHostPort(worker.ControlPlane)
	if err != nil || (!strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback()) || port != strconv.Itoa(cp.GRPC.Port) {
		return nil
	}
	return checkLocalPanelTLS(root, host, cp, worker)
}

func checkLocalPanelTLS(root, host string, cp installCPConfig, worker installWorkerConfig) error {
	server, client := cp.GRPC.TLS, worker.GRPC.TLS
	if server.Enabled != client.Enabled {
		return errors.New("同机 Worker 与面板的 gRPC TLS 模式不一致")
	}
	if !server.Enabled {
		return nil
	}
	file := configTLSPath(componentTarget{Root: root, Role: "control-plane"}, server.CertFile)
	raw, err := readConfigAdminFile(file)
	block, rest := pem.Decode(raw)
	if err != nil || block == nil || block.Type != "CERTIFICATE" {
		return errors.New("同机面板的 TLS 证书不可读或格式无效")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	name := client.ServerName
	if name == "" {
		name = host
	}
	if err != nil || cert.VerifyHostname(name) != nil || time.Now().Before(cert.NotBefore) || time.Now().After(cert.NotAfter) {
		return errors.New("同机面板的 TLS 证书与 Worker 使用的服务名不符")
	}
	var roots *x509.CertPool
	chain := x509.NewCertPool()
	chain.AppendCertsFromPEM(rest)
	if client.CAFile != "" {
		roots = x509.NewCertPool()
		data, err := readConfigAdminFile(configTLSPath(componentTarget{Root: root, Role: "worker", Worker: worker.Name}, client.CAFile))
		if err != nil || !roots.AppendCertsFromPEM(data) {
			return errors.New("同机 Worker 的 TLS CA 文件无效")
		}
	}
	if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, Intermediates: chain, DNSName: name}); err != nil {
		return errors.New("同机面板的 TLS 证书未通过 Worker CA 校验，请用 --grpc-tls-ca-file 指定受信 CA")
	}
	return nil
}
