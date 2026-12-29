package service

import (
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// RequestRosterSync 仅为正在查看的实例补齐名册。多个浏览器合并同一轮请求，
// 失败或只取得抽样时保留已观察到的玩家，由后续心跳触发重试。
func (s *PlayerEventService) RequestRosterSync(id string, players *PlayerService) {
	if players == nil || s.ctx.Err() != nil {
		return
	}
	s.roster.mu.Lock()
	entry := s.roster.byInstance[id]
	if entry == nil || !entry.incomplete || entry.syncing || time.Since(entry.lastSync) < 15*time.Second {
		s.roster.mu.Unlock()
		return
	}
	select {
	case s.syncSlots <- struct{}{}:
	default:
		s.roster.mu.Unlock()
		return
	}
	entry.syncing = true
	entry.lastSync = time.Now()
	rev := entry.revision
	s.roster.mu.Unlock()
	go func() {
		defer func() {
			s.roster.mu.Lock()
			entry.syncing = false
			s.roster.mu.Unlock()
			<-s.syncSlots
		}()
		var inst model.Instance
		if err := players.db.WithContext(s.ctx).Where("uuid = ?", id).First(&inst).Error; err != nil || inst.Role != model.InstanceRoleBackend || inst.Status != model.InstanceStatusRunning {
			return
		}
		names, backend := players.serverOpsPlayers(&inst)
		// 缺少总人数、抽样、重复姓名均不能证明完整。代理的跨服归属也不能用后端列表替代。
		if backend == nil || !backend.Available || backend.RosterIncomplete || backend.OnlineCount == nil {
			return
		}
		confirmed := make(map[string]string, len(names))
		for _, name := range names {
			confirmed[name] = inst.Name
		}
		if len(confirmed) != int(*backend.OnlineCount) {
			return
		}
		s.installRoster(id, entry, rev, confirmed)
	}()
}

// 等待探针期间如果发生过换服、加入、退出或重连，丢弃迟到的快照。
func (s *PlayerEventService) installRoster(id string, entry *rosterEntry, rev uint64, players map[string]string) {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	s.roster.mu.Lock()
	if s.ctx.Err() != nil || s.roster.byInstance[id] != entry || entry.revision != rev || time.Since(entry.seen) >= probeLease {
		s.roster.mu.Unlock()
		return
	}
	entry.players = players
	entry.incomplete = false
	s.roster.mu.Unlock()
	snapshot := s.LiveRoster(id)
	s.broadcast(PlayerEvent{InstanceUUID: id, Type: "roster", Roster: &snapshot})
}
