package process

import (
	"context"
	"regexp"
	"strconv"
	"time"
)

// A probe consumes only a new server-generated count. Never collect or
// forward the subsequent line containing player identities.
type nativeCount struct{ online, max int32 }
type nativeProbe struct{ ch chan nativeCount }

var nativeLine = regexp.MustCompile(`(?m)^\[[0-9-]{10} [0-9:]{12,13} INFO\] There are ([0-9]{1,6})/([0-9]{1,6}) players online:\r?$`)

func (p *nativeProbe) observe(data []byte) {
	v := nativeLine.FindSubmatch(data)
	if len(v) != 3 {
		return
	}
	online, _ := strconv.Atoi(string(v[1]))
	max, _ := strconv.Atoi(string(v[2]))
	if online > max || max < 1 {
		return
	}
	select {
	case p.ch <- nativeCount{int32(online), int32(max)}:
	default:
	}
}
func (m *Manager) NativePlayers(ctx context.Context, id string, port int) (int32, int32, bool) {
	if !m.NativeGame(id, port) {
		return 0, 0, false
	}
	probe := &nativeProbe{ch: make(chan nativeCount, 1)}
	if _, inUse := m.nativeProbes.LoadOrStore(id, probe); inUse {
		return 0, 0, false
	}
	defer m.nativeProbes.Delete(id)
	if e := m.SendCommand(id, "list"); e != nil {
		return 0, 0, false
	}
	select {
	case <-ctx.Done():
		return 0, 0, false
	case <-time.After(1700 * time.Millisecond):
		return 0, 0, false
	case count := <-probe.ch:
		return count.online, count.max, m.NativeGame(id, port)
	}
}
