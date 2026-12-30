// Package grpctransport 统一控制面与节点间 gRPC 的凭据和消息大小限制。
package grpctransport

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/netip"
	"os"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/wcpe/JianManager/internal/platform/grpcmsg"
)

// ServerTLS 是控制面 gRPC 监听端的单向 TLS 配置。
type ServerTLS struct {
	Enabled  bool   `mapstructure:"enabled" yaml:"enabled"`
	CertFile string `mapstructure:"cert_file" yaml:"cert_file"`
	KeyFile  string `mapstructure:"key_file" yaml:"key_file"`
}

// ServerOptions 在监听前加载证书与私钥。启用后同一监听器仅支持 TLS。
func (c ServerTLS) ServerOptions() ([]grpc.ServerOption, error) {
	opts := []grpc.ServerOption{grpc.MaxRecvMsgSize(grpcmsg.MaxMessageBytes), grpc.MaxSendMsgSize(grpcmsg.MaxMessageBytes)}
	if !c.Enabled {
		return opts, nil
	}
	if c.CertFile == "" || c.KeyFile == "" {
		return nil, fmt.Errorf("开启 grpc.tls 必须同时配置 cert_file 和 key_file")
	}
	cert, err := tls.LoadX509KeyPair(c.CertFile, c.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("加载 grpc.tls 服务端证书和私钥失败: %w", err)
	}
	creds := credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}})
	return append(opts, grpc.Creds(creds)), nil
}

// ClientTLS 是 Worker 所有出站 gRPC 连接共享的控制面证书验证配置。
type ClientTLS struct {
	Enabled    bool   `mapstructure:"enabled" yaml:"enabled"`
	CAFile     string `mapstructure:"ca_file" yaml:"ca_file"`
	ServerName string `mapstructure:"server_name" yaml:"server_name"`
}

// Dialer 在启动时构造一次。零值兼容旧的明文部署，重连始终使用同一套凭据。
type Dialer struct {
	creds                     credentials.TransportCredentials
	serverName, caFingerprint string
}

// TLSIdentity 只返回创建这套连接凭据时实际使用的非秘密绑定信息。
func (d Dialer) TLSIdentity() (enabled bool, serverName, caFingerprint string) {
	return d.creds != nil, d.serverName, d.caFingerprint
}

// Dialer 仅在指定 CA 文件时替换系统根。服务名为空时由 gRPC 根据目标地址推导。
func (c ClientTLS) Dialer() (Dialer, error) {
	if !c.Enabled {
		return Dialer{}, nil
	}
	if c.ServerName != "" {
		addr, addrErr := netip.ParseAddr(c.ServerName)
		if (addrErr == nil && addr.Zone() != "") || (addrErr != nil && strings.ContainsAny(c.ServerName, ":/\\*[]% \t\n\r")) {
			return Dialer{}, fmt.Errorf("grpc.tls.server_name 应为证书上的主机名或 IP 地址")
		}
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: c.ServerName}
	dialer := Dialer{serverName: c.ServerName}
	if c.CAFile != "" {
		data, err := os.ReadFile(c.CAFile)
		if err != nil {
			return Dialer{}, fmt.Errorf("读取 grpc.tls.ca_file 失败: %w", err)
		}
		cfg.RootCAs = x509.NewCertPool()
		if !cfg.RootCAs.AppendCertsFromPEM(data) {
			return Dialer{}, fmt.Errorf("grpc.tls.ca_file 中没有有效的 PEM 证书")
		}
		dialer.caFingerprint = fmt.Sprintf("%x", sha256.Sum256(data))
	}
	dialer.creds = credentials.NewTLS(cfg)
	return dialer, nil
}

// NewClient 创建独立连接，保留各调用方自己的超时、重试与关闭时机。
func (d Dialer) NewClient(addr string, opts ...grpc.DialOption) (*grpc.ClientConn, error) {
	creds := d.creds
	if creds == nil {
		creds = insecure.NewCredentials()
	}
	allOpts := make([]grpc.DialOption, 0, len(opts)+2)
	allOpts = append(allOpts, opts...)
	allOpts = append(allOpts,
		grpc.WithTransportCredentials(creds),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(grpcmsg.MaxMessageBytes), grpc.MaxCallSendMsgSize(grpcmsg.MaxMessageBytes)),
	)
	return grpc.NewClient(addr, allOpts...)
}
