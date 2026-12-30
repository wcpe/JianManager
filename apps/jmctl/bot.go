package main

import (
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"gopkg.in/yaml.v3"
)

type jmctlBotState string

type jmctlBotReport struct {
	State       string `json:"state"`
	Shards      int    `json:"shards"`
	ReadyShards int    `json:"readyShards"`
	BinaryID    string `json:"binaryId,omitempty"`
}

const (
	jmctlBotUnconfigured     jmctlBotState = "unconfigured"
	jmctlBotMissing          jmctlBotState = "missing"
	jmctlBotPlatformMismatch jmctlBotState = "platform_mismatch"
	jmctlBotDigestMismatch   jmctlBotState = "digest_mismatch"
	jmctlBotInvalid          jmctlBotState = "invalid"
	jmctlBotUnknown          jmctlBotState = "unknown"
	jmctlBotNotStarted       jmctlBotState = "not_started"
	jmctlBotUnavailable      jmctlBotState = "unavailable"
	jmctlBotReady            jmctlBotState = "ready"
)

type jmctlBotStatus struct {
	State    jmctlBotState   `json:"state"`
	Config   string          `json:"config"`
	Binary   string          `json:"binary,omitempty"`
	SHA256   string          `json:"sha256,omitempty"`
	Expected string          `json:"expectedSha256,omitempty"`
	Size     int64           `json:"size,omitempty"`
	Reason   string          `json:"reason,omitempty"`
	Runtime  *jmctlBotReport `json:"runtime,omitempty"`
}

type jmctlBotConfig struct {
	BotWorker struct {
		Binary string `yaml:"binary"`
	} `yaml:"bot_worker"`
}

// 静态检查不执行外部程序，也不能据此推断运行状态。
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
	if status.Size == 0 || runtime.GOOS != "windows" && info.Mode().Perm()&0111 == 0 {
		status.State, status.Reason = jmctlBotInvalid, "mcbot 为空或不可执行"
		return status, nil
	}
	build, err := buildinfo.ReadFile(status.Binary)
	if err != nil || build.Path != "github.com/wcpe/mcbot/cmd/mcbot" {
		status.State, status.Reason = jmctlBotInvalid, "无法确认 mcbot 的 Go 程序信息"
		return status, nil
	}
	var platform, arch string
	for _, setting := range build.Settings {
		switch setting.Key {
		case "GOOS":
			platform = setting.Value
		case "GOARCH":
			arch = setting.Value
		}
	}
	if platform != runtime.GOOS || arch != runtime.GOARCH {
		status.State, status.Reason = jmctlBotPlatformMismatch, "mcbot 与当前系统或架构不匹配"
		return status, nil
	}
	status.State, status.Reason = jmctlBotUnknown, "制品检查通过，未取得受管 Worker 的运行回执"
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

// --config 不能退回到当前目录或另一部署的同名 Worker。
func botTargetByConfig(configPath string) (componentTarget, bool) {
	root, err := manifestRootFromEntry(configPath)
	if err != nil || root == "" {
		return componentTarget{}, false
	}
	m, err := loadJmctlManifest(root)
	if err != nil {
		return componentTarget{}, false
	}
	var selected componentTarget
	for _, c := range m.Components {
		if c.Role != "worker" || !sameJmctlPath(filepath.Join(root, c.ConfigPath), configPath) {
			continue
		}
		if selected.Root != "" {
			return componentTarget{}, false
		}
		selected, err = selectManifestComponent(root, m, "worker", c.NodeName)
		if err != nil {
			return componentTarget{}, false
		}
	}
	return selected, selected.Root != ""
}

func (s *jmctlBotStatus) applyRuntime(c overviewComponent) {
	if c.ServiceState == "stopped" || c.ServiceState == "unregistered" {
		s.State, s.Reason = jmctlBotNotStarted, "Worker 服务未启动或未注册"
		return
	}
	r := c.Bot
	if c.Generation == 0 || r == nil || r.Shards <= 0 || r.ReadyShards < 0 || r.ReadyShards > r.Shards {
		return
	}
	binary := s.Binary
	if runtime.GOOS == "windows" {
		binary = strings.ToLower(binary)
	}
	if r.BinaryID != fmt.Sprintf("%x", sha256.Sum256([]byte(binary))) {
		s.Reason = "Worker 实际使用的 mcbot 路径与配置不一致或无法核实"
		return
	}
	s.Runtime = r
	switch {
	case r.State == "ready" && r.ReadyShards == r.Shards:
		s.State, s.Reason = jmctlBotReady, "所有机器人分片均已就绪"
	case r.State == "not_started" && r.ReadyShards == 0:
		s.State, s.Reason = jmctlBotNotStarted, "机器人按需启动，当前未启动"
	default:
		s.State, s.Reason = jmctlBotUnavailable, "存在未就绪分片或机器人暂停服务，请核对 Worker 日志"
	}
}

func runJmctlBot(args []string) error {
	if len(args) == 0 || args[0] != "status" {
		return fmt.Errorf("%w: jmctl bot status [--config worker.yml | --dir DIR --name NODE] [--sha256 HEX] [--json]", errUsage)
	}
	var selector targetSelection
	var configPath, expected string
	var jsonOutput bool
	fs := flag.NewFlagSet("bot status", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	selector.bind(fs)
	bindTargetValue(fs, "config", "worker.yml 路径", &configPath)
	bindTargetValue(fs, "sha256", "预期程序摘要", &expected)
	fs.BoolVar(&jsonOutput, "json", false, "输出 JSON")
	if fs.Parse(args[1:]) != nil || fs.NArg() > 0 || (configPath != "" && selector != (targetSelection{})) {
		return fmt.Errorf("%w: 请单独指定配置路径或受管节点", errUsage)
	}
	var target componentTarget
	if configPath == "" {
		var err error
		target, err = selector.resolve("worker")
		if err != nil {
			return err
		}
		configPath = componentConfigPath(target)
	}
	status, err := inspectJmctlBotConfig(configPath, expected)
	if err != nil {
		return err
	}
	if status.State == jmctlBotUnknown {
		if target.Root == "" {
			target, _ = botTargetByConfig(status.Config)
		}
		if target.Root != "" {
			status.applyRuntime(inspectOverviewComponent(target, false))
		}
	}
	if jsonOutput {
		if err := printJSONValue(status); err != nil {
			return err
		}
	} else {
		fmt.Printf("Bot 状态: %s\n配置: %s\n", status.State, status.Config)
		if status.Binary != "" {
			fmt.Printf("程序: %s\n摘要: %s\n", status.Binary, status.SHA256)
		}
		if status.Runtime != nil {
			fmt.Printf("就绪分片: %d/%d\n", status.Runtime.ReadyShards, status.Runtime.Shards)
		}
		fmt.Printf("说明: %s\n", status.Reason)
	}
	if status.State != jmctlBotReady {
		return errReported
	}
	return nil
}
