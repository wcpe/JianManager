package privateaccess

import (
	"net/http"
	"slices"
	"strings"
)

// DataPolicy is a deployment-wide ceiling. Per-principal grants and
// instance checks can only restrict it further.
type DataPolicy struct {
	LocalOnly      bool     `json:"localOnly,omitempty"`
	DenySensitive  bool     `json:"denySensitive,omitempty"`
	BlockedTools   []string `json:"blockedTools,omitempty"`
	NoEgress       bool     `json:"noEgress"`
	PausedTokenIDs []uint   `json:"pausedTokens,omitempty"`
	PausedUsers    []uint   `json:"pausedUsers,omitempty"`
	Frozen         []string `json:"frozen,omitempty"`
}

func (p DataPolicy) valid() bool {
	if p.NoEgress && p.LocalOnly || len(p.BlockedTools) > 256 {
		return false
	}
	for j, name := range p.BlockedTools {
		if len(name) < 2 || len(name) > 100 || strings.Trim(name, "abcdefghijklmnopqrstuvwxyz0123456789_") != "" || slices.Contains(p.BlockedTools[:j], name) {
			return false
		}
	}
	for _, list := range [][]uint{p.PausedTokenIDs, p.PausedUsers} {
		if len(list) > 256 {
			return false
		}
		for j, id := range list {
			if id == 0 || slices.Contains(list[:j], id) {
				return false
			}
		}
	}
	for j, s := range p.Frozen {
		if !slices.Contains([]string{"dev", "test", "staging", "prod", "gateway"}, s) || slices.Contains(p.Frozen[:j], s) {
			return false
		}
	}
	return true
}

func (m *Manager) Policy() DataPolicy {
	if m == nil {
		return DataPolicy{}
	}
	v := m.live.Load()
	if v == nil || v.active == nil {
		return DataPolicy{}
	}
	return v.active.profile.Policy.clone()
}

func (p DataPolicy) clone() DataPolicy {
	ids := slices.Clone(p.PausedTokenIDs)
	p.PausedTokenIDs = ids
	p.PausedUsers = slices.Clone(p.PausedUsers)
	p.Frozen = slices.Clone(p.Frozen)
	p.BlockedTools = slices.Clone(p.BlockedTools)
	return p
}

func (m *Manager) LocalOnly() bool   { return m.Policy().LocalOnly }
func (m *Manager) SummaryOnly() bool { return m != nil && (m.BlockEgress() || m.MCPMode() == Summary) }
func (m *Manager) BlockEgress() bool { return m != nil && (m.shutdown.Load() || m.Policy().NoEgress) }
func (m *Manager) Paused(user, token uint) bool {
	p := m.Policy()
	return slices.Contains(p.PausedTokenIDs, token) || slices.Contains(p.PausedUsers, user)
}
func (m *Manager) AllowsWrite(user, token uint, environment string) bool {
	if m == nil {
		return true
	}
	mode := m.MCPMode()
	if (mode != "" && mode != Controlled) || m.Paused(user, token) || m.BlockEgress() {
		return false
	}
	frozen := m.Policy().Frozen
	return len(frozen) == 0 || environment != "" && !slices.Contains(frozen, environment)
}

// Policy changes require the current HTTPS administrator's session and a
// fresh revision. They invalidate SSE connections across all transports.
func (m *Manager) UpdatePolicy(r *http.Request, actor uint, rev uint64, domain string, policy DataPolicy) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.live.Load()
	if actor == 0 || m.closed || m.rev != rev || v.active == nil || v.trial != nil || r.Context().Value(sessionKey{}) != v.active || domain != v.active.profile.Domain {
		return ErrConfirmation
	}
	if !policy.valid() {
		return ErrInvalid
	}
	next := *v.active
	next.profile.Policy = policy.clone()
	if e := m.save(&next); e != nil {
		return e
	}
	m.rev++
	m.live.Store(&routes{active: &next})
	m.notifyLocked()
	return nil
}
