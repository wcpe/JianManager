package service

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// 清单只用于跳过确定不支持的自动查询。未知时沿用原有派发和降级流程，
// 已声明的动作仍须经过 BusinessService 的只读策略校验。
type rosterCapabilities struct {
	playersMissing    bool
	whitelistMissing  bool
	whitelistDeclared bool
}

type rosterCapabilityEntry struct {
	mu      sync.Mutex
	expires time.Time
	caps    rosterCapabilities
}

// InvalidateRosterCapabilities 使重连或更换探针后第一次查询重新发现能力。
func (s *PlayerService) InvalidateRosterCapabilities(instanceUUID string) {
	s.rosterCapabilities.Delete(instanceUUID)
}

func (s *PlayerService) rosterCapabilitiesFor(inst *model.Instance) rosterCapabilities {
	if inst.UUID == "" || inst.Status != model.InstanceStatusRunning {
		return rosterCapabilities{}
	}
	// 终端补全每 10 秒刷新，玩家页还会并发请求白名单。只合并同一实例的查询。
	raw, _ := s.rosterCapabilities.LoadOrStore(inst.UUID, &rosterCapabilityEntry{})
	entry := raw.(*rosterCapabilityEntry)
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if time.Now().Before(entry.expires) {
		return entry.caps
	}
	// 能力发现有独立的短预算。旧探针的清单可能缺失或不完整，不能据此认定动作缺失。
	res, err := s.business.manifestWithTimeout(inst.ID, time.Second)
	// 缺失或超时时也合并同一轮并发查询，避免每个等待者都串行等一次超时。
	entry.caps = rosterCapabilities{}
	entry.expires = time.Now().Add(time.Second)
	if err != nil || res == nil || !res.Available {
		return entry.caps
	}
	if caps, ok := parseRosterCapabilities(res.Output); ok {
		entry.caps = caps
		entry.expires = time.Now().Add(BusinessStatusCacheTTL)
	}
	return entry.caps
}

func parseRosterCapabilities(output json.RawMessage) (rosterCapabilities, bool) {
	var manifest struct {
		Domains struct {
			ServerOps struct {
				Declared bool `json:"specDeclared"`
				Actions  []struct {
					Name string `json:"name"`
				} `json:"actions"`
			} `json:"serverops"`
		} `json:"domains"`
	}
	if json.Unmarshal(output, &manifest) != nil {
		return rosterCapabilities{}, false
	}
	ops := manifest.Domains.ServerOps
	if !ops.Declared || ops.Actions == nil {
		return rosterCapabilities{}, false
	}
	caps := rosterCapabilities{playersMissing: true, whitelistMissing: true}
	for _, a := range ops.Actions {
		switch a.Name {
		case "players":
			caps.playersMissing = false
		case "whitelist":
			caps.whitelistMissing = false
			caps.whitelistDeclared = true
		case "":
			return rosterCapabilities{}, false
		}
	}
	return caps, true
}
