package main

import (
	"bytes"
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
	return d.checkPeersAndPorts(t, old)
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

func (d *configDocument) checkPeersAndPorts(t componentTarget, old configAdminValues) error {
	next := d.values
	requested := map[int]bool{}
	for _, pair := range [][2]int{{old.HTTPPort, next.HTTPPort}, {old.GRPCPort, next.GRPCPort}, {old.WSPort, next.WSPort}} {
		if pair[1] > 0 {
			requested[pair[1]] = pair[0] != pair[1]
		}
	}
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
			if _, present := requested[port]; present {
				return fmt.Errorf("TCP %d 与同一部署内的其他组件配置冲突", port)
			}
		}
	}
	if old.HTTPPort == next.HTTPPort && old.GRPCPort == next.GRPCPort && old.WSPort == next.WSPort {
		return nil
	}
	// 仅读取本机监听表，不在 jmctl 中绑定端口或尝试连接。原端口可能仍由本服务使用。
	listeners, err := gnet.Connections("tcp")
	if err != nil {
		return errors.New("无法读取本机 TCP 监听表，拒绝更改端口")
	}
	for _, conn := range listeners {
		if conn.Status == "LISTEN" && requested[int(conn.Laddr.Port)] {
			return fmt.Errorf("TCP %d 已在监听，请选择其他端口", conn.Laddr.Port)
		}
	}
	return nil
}

// 两个组件同根且直连本地面板时，可离线核对证书名称及显式 CA。系统信任与远端握手由 Worker 验证。
func checkLoopbackTLS(root string, cp installCPConfig, worker installWorkerConfig) error {
	host, port, err := net.SplitHostPort(worker.ControlPlane)
	if err != nil || (!strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback()) || port != strconv.Itoa(cp.GRPC.Port) {
		return nil
	}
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
	if client.CAFile != "" {
		roots, chain := x509.NewCertPool(), x509.NewCertPool()
		chain.AppendCertsFromPEM(rest)
		data, err := readConfigAdminFile(configTLSPath(componentTarget{Root: root, Role: "worker", Worker: worker.Name}, client.CAFile))
		if err != nil || !roots.AppendCertsFromPEM(data) {
			return errors.New("同机 Worker 的 TLS CA 文件无效")
		}
		if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, Intermediates: chain, DNSName: name}); err != nil {
			return errors.New("同机面板的 TLS 证书未通过 Worker CA 校验")
		}
	}
	return nil
}
