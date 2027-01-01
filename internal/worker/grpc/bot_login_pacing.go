package grpc

import (
	"encoding/json"
	"io"
	"net"
	"os"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/proto/workerpb"
	"gopkg.in/yaml.v3"
)

// 间隔以毫秒计，与 mcbot 的 ConnectNotBefore 使用同一时间单位。
type botLoginTarget struct {
	instance string
	port     int32
}

type botLoginPolicy struct {
	target botLoginTarget
	gap    int64
}

type botLoginSlot struct {
	target botLoginTarget
	at     int64
}

// CP 的连接速率为上限。仅为本节点回环入口上的常规机器人增加保护。
// 定时编排具有独立的截止时间，不能挤占这些动作的运行预算。
func pacedBotTarget(a *workerpb.BotAssignment) (botLoginTarget, bool) {
	if a.GetDesiredState() != "running" || a.InstanceUuid == "" || a.Port <= 0 || a.Port > 65535 {
		return botLoginTarget{}, false
	}
	host := strings.Trim(a.Host, "[]")
	if !net.ParseIP(host).IsLoopback() && !strings.EqualFold(host, "localhost") {
		return botLoginTarget{}, false
	}
	if a.ScenarioJson != "" {
		var envelope struct {
			Scenario struct {
				Steps []struct {
					Type     string `json:"type"`
					Behavior string `json:"behavior"`
				} `json:"steps"`
			} `json:"scenario"`
		}
		if json.Unmarshal([]byte(a.ScenarioJson), &envelope) != nil {
			return botLoginTarget{}, false
		}
		steps := envelope.Scenario.Steps
		if len(steps) != 1 || steps[0].Type != "legacy_behavior" || steps[0].Behavior == "custom" {
			return botLoginTarget{}, false
		}
	}
	return botLoginTarget{instance: a.InstanceUuid, port: a.Port}, true
}

// 只解析本地已运行实例的固定配置文件，在获取批次锁前按入口去重读取。
func (s *Server) botLoginIntervals(assignments []*workerpb.BotAssignment) map[int]botLoginPolicy {
	if s.manager == nil {
		return nil
	}
	intervals := make(map[botLoginTarget]int64)
	var result map[int]botLoginPolicy
	for i, a := range assignments {
		key, ok := pacedBotTarget(a)
		if !ok {
			continue
		}
		gap, known := intervals[key]
		if !known {
			if st, ok := s.manager.ConfigSampleSnapshot(key.instance); ok && st.State == process.StateRunning {
				gap = proxyLoginInterval(st.WorkDir, key.port)
			}
			intervals[key] = gap
		}
		if gap > 0 {
			if result == nil {
				result = make(map[int]botLoginPolicy)
			}
			result[i] = botLoginPolicy{target: key, gap: gap}
		}
	}
	return result
}

// 优先识别 Velocity。它的工作目录可能兼有旧 config.yml，显式关闭限流时不回落到 BC。
func proxyLoginInterval(dir string, port int32) int64 {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0
	}
	defer root.Close()
	if _, err = root.Lstat("velocity.toml"); !os.IsNotExist(err) {
		var cfg struct {
			Bind     string `toml:"bind"`
			Advanced struct {
				Rate int64 `toml:"login-ratelimit"`
			} `toml:"advanced"`
		}
		data := readLoginConfig(root, "velocity.toml")
		if len(data) == 0 || toml.Unmarshal(data, &cfg) != nil {
			return 0
		}
		_, p, err := net.SplitHostPort(cfg.Bind)
		gap := cfg.Advanced.Rate
		if err != nil || p != strconv.Itoa(int(port)) || gap <= 0 || gap > 60_000 {
			return 0
		}
		// 同一来源的登录之间留出调度余量；CP 原有的更慢节奏仍是下限。
		return gap + int64(min(500, int((gap+5)/6)))
	}
	return bungeeLoginInterval(root, port)
}

func readLoginConfig(root *os.Root, name string) []byte {
	const maxConfigSize = 512 << 10
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > maxConfigSize {
		return nil
	}
	f, err := root.Open(name)
	if err != nil {
		return nil
	}
	defer f.Close()
	now, err := f.Stat()
	if err != nil || !os.SameFile(st, now) {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, maxConfigSize+1))
	if err != nil || len(data) > maxConfigSize {
		return nil
	}
	return data
}

func bungeeLoginInterval(root *os.Root, port int32) int64 {
	data := readLoginConfig(root, "config.yml")
	var cfg struct {
		Window    int64 `yaml:"connection_throttle"`
		Limit     int64 `yaml:"connection_throttle_limit"`
		Listeners []struct {
			Host string `yaml:"host"`
		} `yaml:"listeners"`
	}
	if yaml.Unmarshal(data, &cfg) != nil || cfg.Window <= 0 || cfg.Window > 60_000 || cfg.Limit <= 0 || cfg.Limit > 65_535 {
		return 0
	}
	for _, listener := range cfg.Listeners {
		_, p, err := net.SplitHostPort(listener.Host)
		if err != nil || p != strconv.Itoa(int(port)) {
			continue
		}
		// 同一来源为 TCP 健康检查和状态探测各留一个名额，向上取整并为计时器抖动留出余量。
		slots := max(1, cfg.Limit-2)
		step := (cfg.Window + slots - 1) / slots
		return step + int64(min(250, int(step+7)/8))
	}
	return 0
}

// 只改发往引擎的副本。已接收的计划跟随 ownership 清理，重放同一代不重新排队。
func paceBotCreates(plan *botBatchDispatchPlan, intervals map[int]botLoginPolicy, ownership map[string]botFleetOwnership, now int64) {
	if len(intervals) == 0 || len(plan.createConfigs) == 0 {
		return
	}
	last := make(map[botLoginTarget]int64)
	for _, owner := range ownership {
		slot := owner.login
		if slot.at > last[slot.target] {
			last[slot.target] = slot.at
		}
	}
	for i, index := range plan.createIndexes {
		policy, ok := intervals[index]
		if !ok {
			continue
		}
		cfg := &plan.createConfigs[i]
		if old, ok := ownership[cfg.ID]; ok && old.assignmentGeneration == cfg.Generation && old.configHash == cfg.ConfigHash && old.login.target == policy.target {
			cfg.ConnectNotBefore = max(old.login.at, cfg.ConnectNotBefore)
			continue
		}
		earliest := max(now, cfg.ConnectNotBefore)
		if prev, ok := last[policy.target]; ok {
			earliest = max(earliest, prev+policy.gap)
		}
		cfg.ConnectNotBefore = earliest
		last[policy.target] = earliest
	}
}

func (s *Server) recordBotLoginsLocked(plan *botBatchDispatchPlan, intervals map[int]botLoginPolicy) {
	if len(intervals) == 0 {
		return
	}
	for i, index := range plan.createIndexes {
		policy, ok := intervals[index]
		if !ok || !plan.results[index].GetAccepted() {
			continue
		}
		cfg := plan.createConfigs[i]
		if owner, ok := s.botOwnership[cfg.ID]; ok && owner.assignmentGeneration == cfg.Generation && owner.configHash == cfg.ConfigHash {
			owner.login = botLoginSlot{target: policy.target, at: cfg.ConnectNotBefore}
			s.botOwnership[cfg.ID] = owner
		}
	}
}
