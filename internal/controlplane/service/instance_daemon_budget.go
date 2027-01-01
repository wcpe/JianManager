package service

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/memguard"
)

// ParseDaemonMemoryMB 让即时执行与审批回放拒绝同一组非法数值，不截断小数。
func ParseDaemonMemoryMB(raw any) (int64, error) {
	invalid := fmt.Errorf("daemonMemoryMb 必须为非负整数（MiB）")
	var n int64
	switch v := raw.(type) {
	case float64:
		if v < 0 || v >= math.MaxInt64 || math.Trunc(v) != v {
			return 0, invalid
		}
		n = int64(v)
	case json.Number:
		value, err := v.Int64()
		if err != nil {
			return 0, invalid
		}
		n = value
	case int64:
		n = v
	case int:
		n = int64(v)
	default:
		return 0, invalid
	}
	if _, err := memguard.DaemonLimitMB(n); err != nil {
		return 0, err
	}
	return n, nil
}

// patchDaemonMemory 在实例操作锁内合并当前环境，禁止把损坏的原值当空表覆盖。
func patchDaemonMemory(inst *model.Instance, command string, mb int64) (map[string]string, error) {
	if inst.ProcessType != model.ProcessTypeDaemon {
		return nil, fmt.Errorf("daemonMemoryMb 仅适用于 daemon 实例")
	}
	if _, err := memguard.DaemonLimitMB(mb); err != nil {
		return nil, err
	}
	if mb > 0 && mb < memguard.ParseXmxMB(command) {
		return nil, fmt.Errorf("daemonMemoryMb 不得低于启动命令的 -Xmx")
	}
	var env map[string]string
	if inst.EnvVars != "" && json.Unmarshal([]byte(inst.EnvVars), &env) != nil {
		return nil, fmt.Errorf("已有实例环境变量格式异常，未修改内存配置")
	}
	if env == nil {
		env = make(map[string]string)
	}
	const key = "JM_DAEMON_MEMORY_MB"
	if mb == 0 {
		delete(env, key)
	} else {
		env[key] = strconv.FormatInt(mb, 10)
	}
	return env, nil
}
