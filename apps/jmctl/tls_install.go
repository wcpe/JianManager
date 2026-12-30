package main

import (
	"crypto/tls"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/wcpe/JianManager/internal/platform/grpctransport"
	"github.com/wcpe/JianManager/internal/worker/register"
)

// TLSInstallOptions describes the TLS material needed by CP and Worker installation.
type TLSInstallOptions struct {
	Enabled      bool
	ControlPlane string
	CertFile     string
	KeyFile      string
	CAFile       string
	ServerName   string
}

// TLSInstallResult contains only non-secret validation output and binding material.
type TLSInstallResult struct {
	Enabled    bool              `json:"enabled"`
	CertFile   string            `json:"certFile,omitempty"`
	KeyFile    string            `json:"keyFile,omitempty"`
	CAFile     string            `json:"caFile,omitempty"`
	ServerName string            `json:"serverName,omitempty"`
	Binding    *register.Binding `json:"binding,omitempty"`
}

// ValidateTLSInstall validates server/client TLS files before installation writes configuration.
func ValidateTLSInstall(options TLSInstallOptions, requireServer bool) (TLSInstallResult, error) {
	options.ControlPlane = strings.TrimSpace(options.ControlPlane)
	options.CertFile = strings.TrimSpace(options.CertFile)
	options.KeyFile = strings.TrimSpace(options.KeyFile)
	options.CAFile = strings.TrimSpace(options.CAFile)
	options.ServerName = strings.TrimSpace(options.ServerName)
	if !options.Enabled && options.CertFile == "" && options.KeyFile == "" && options.CAFile == "" && options.ServerName == "" {
		return TLSInstallResult{}, nil
	}
	options.Enabled = true
	result := TLSInstallResult{Enabled: true, ServerName: options.ServerName}
	if requireServer {
		if options.CertFile == "" || options.KeyFile == "" {
			return result, errors.New("启用 CP gRPC TLS 需要 cert_file 和 key_file")
		}
		if err := validateRegularReadable(options.CertFile, "TLS 证书"); err != nil {
			return result, err
		}
		if err := validateRegularReadable(options.KeyFile, "TLS 私钥"); err != nil {
			return result, err
		}
		if _, err := tls.LoadX509KeyPair(options.CertFile, options.KeyFile); err != nil {
			return result, fmt.Errorf("加载 TLS 证书和私钥失败: %w", err)
		}
		result.CertFile, result.KeyFile = filepath.Clean(options.CertFile), filepath.Clean(options.KeyFile)
	}
	if options.CAFile != "" {
		if err := validateRegularReadable(options.CAFile, "TLS CA"); err != nil {
			return result, err
		}
		result.CAFile = filepath.Clean(options.CAFile)
	}
	if options.ControlPlane != "" {
		binding, err := register.NewBinding(options.ControlPlane, grpctransport.ClientTLS{Enabled: true, CAFile: options.CAFile, ServerName: options.ServerName})
		if err != nil {
			return result, fmt.Errorf("校验 Worker TLS 和面板绑定失败: %w", err)
		}
		result.Binding = &binding
	}
	return result, nil
}

func validateRegularReadable(path, label string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("%s不可读: %w", label, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s不是普通文件: %s", label, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("%s不可读: %w", label, err)
	}
	return f.Close()
}
