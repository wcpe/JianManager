package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"gopkg.in/yaml.v3"
)

type jmctlBotState string

const (
	jmctlBotUnconfigured     jmctlBotState = "unconfigured"
	jmctlBotMissing          jmctlBotState = "missing"
	jmctlBotPlatformMismatch jmctlBotState = "platform_mismatch"
	jmctlBotDigestMismatch   jmctlBotState = "digest_mismatch"
	jmctlBotReady            jmctlBotState = "ready"
)

type jmctlBotStatus struct {
	State    jmctlBotState `json:"state"`
	Config   string        `json:"config"`
	Binary   string        `json:"binary,omitempty"`
	SHA256   string        `json:"sha256,omitempty"`
	Expected string        `json:"expectedSha256,omitempty"`
	Size     int64         `json:"size,omitempty"`
	Reason   string        `json:"reason,omitempty"`
}

type jmctlBotConfig struct {
	BotWorker struct {
		Binary string `yaml:"binary"`
	} `yaml:"bot_worker"`
}

// inspectJmctlBotConfig reads only the local worker configuration and binary metadata.
func inspectJmctlBotConfig(configPath, expectedDigest string) (jmctlBotStatus, error) {
	configPath = strings.TrimSpace(configPath)
	if configPath == "" {
		return jmctlBotStatus{}, errors.New("需要 worker.yml 配置路径")
	}
	absConfig, err := filepath.Abs(configPath)
	if err != nil {
		return jmctlBotStatus{}, fmt.Errorf("解析配置路径失败: %w", err)
	}
	status := jmctlBotStatus{Config: absConfig, Expected: strings.ToLower(strings.TrimSpace(expectedDigest))}
	data, err := os.ReadFile(absConfig)
	if err != nil {
		status.State = jmctlBotMissing
		status.Reason = "worker.yml 不存在或不可读"
		return status, nil
	}
	var cfg jmctlBotConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		status.State = jmctlBotMissing
		status.Reason = "worker.yml 解析失败"
		return status, nil
	}
	binaryPath := strings.TrimSpace(cfg.BotWorker.Binary)
	if binaryPath == "" {
		status.State = jmctlBotUnconfigured
		status.Reason = "未配置 bot_worker.binary"
		return status, nil
	}
	if !filepath.IsAbs(binaryPath) {
		binaryPath = filepath.Join(filepath.Dir(absConfig), filepath.FromSlash(binaryPath))
	}
	status.Binary, err = filepath.Abs(binaryPath)
	if err != nil {
		status.State = jmctlBotMissing
		status.Reason = "解析 mcbot 路径失败"
		return status, nil
	}
	info, err := os.Stat(status.Binary)
	if err != nil || !info.Mode().IsRegular() {
		status.State = jmctlBotMissing
		status.Reason = "mcbot 文件不存在或不是普通文件"
		return status, nil
	}
	status.Size = info.Size()
	if (runtime.GOOS == "windows" && strings.ToLower(filepath.Ext(status.Binary)) != ".exe") ||
		(runtime.GOOS != "windows" && strings.EqualFold(filepath.Ext(status.Binary), ".exe")) {
		status.State = jmctlBotPlatformMismatch
		status.Reason = fmt.Sprintf("文件扩展名与当前平台不匹配: %s", runtime.GOOS)
		return status, nil
	}
	digest, err := jmctlFileSHA256(status.Binary)
	if err != nil {
		status.State = jmctlBotMissing
		status.Reason = "读取 mcbot 摘要失败"
		return status, nil
	}
	status.SHA256 = digest
	if status.Expected != "" && !strings.EqualFold(status.Expected, digest) {
		status.State = jmctlBotDigestMismatch
		status.Reason = "mcbot SHA-256 与预期不一致"
		return status, nil
	}
	status.State = jmctlBotReady
	status.Reason = "mcbot 文件和平台检查通过"
	return status, nil
}

func jmctlFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func runJmctlBot(args []string) error {
	if len(args) == 0 || args[0] != "status" {
		return errors.New("用法: jmctl bot status --config worker.yml [--sha256 HEX] [--json]")
	}
	var configPath, expected string
	jsonOutput := false
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--config":
			if i+1 >= len(args) {
				return errors.New("--config 需要参数")
			}
			i++
			configPath = args[i]
		case "--sha256":
			if i+1 >= len(args) {
				return errors.New("--sha256 需要参数")
			}
			i++
			expected = args[i]
		case "--json":
			jsonOutput = true
		default:
			return fmt.Errorf("bot status: 未知参数 %q", args[i])
		}
	}
	status, err := inspectJmctlBotConfig(configPath, expected)
	if err != nil {
		return err
	}
	if jsonOutput {
		return printJSONValue(status)
	}
	fmt.Printf("Bot 状态: %s\n配置: %s\n", status.State, status.Config)
	if status.Binary != "" {
		fmt.Printf("程序: %s\n摘要: %s\n", status.Binary, status.SHA256)
	}
	if status.Reason != "" {
		fmt.Printf("说明: %s\n", status.Reason)
	}
	if status.State != jmctlBotReady {
		return fmt.Errorf("mcbot 检查未通过: %s", status.State)
	}
	return nil
}
