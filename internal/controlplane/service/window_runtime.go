package service

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type pluginReceipt struct {
	Name    string
	Version string
	Enabled bool
	SHA256  string
}
type routeCount struct {
	Host   string
	Port   int
	Online *int
	Joined int
}
type windowPulse struct {
	Routes  map[string]routeCount
	Refuge  string
	PID     int32
	Time    int64
	Port    int
	Online  *int
	Owner   string
	Joined  int
	Denied  int
	Plugins []pluginReceipt
}

// Read only fixed paths over the Worker tunnel. An old JVM's last heartbeat
// cannot qualify a new process, even if the files look identical.
func (n *deskWorker) pulse(ctx context.Context, i *model.Instance) (windowPulse, error) {
	var r windowPulse
	now, c, err := n.bound(i)
	if err != nil || now.Status != model.InstanceStatusRunning || now.PID <= 0 || n.business == nil {
		return r, ErrDeskBlocked
	}
	binding := runtimePluginBinding{node: now.Node.UUID, instance: now.UUID, pid: now.PID}
	proc, ok := n.business.runtimePluginProcess(ctx, binding)
	if !ok {
		return r, ErrDeskBlocked
	}
	rel := "plugins/JMWindow/status.json"
	if now.Role == model.InstanceRoleProxy {
		rel = "plugins/jmwindow/status.json"
	}
	body, e := n.files.ReadFileWindow(i.ID, rel, 0)
	if e != nil || body == nil || body.Truncated || len(body.Content) > 128<<10 || json.Unmarshal(body.Content, &r) != nil || r.PID != proc.javaPID || r.Time < proc.javaStart || r.Online == nil || *r.Online < 0 || (r.Port <= 0 && (now.Role != model.InstanceRoleProxy || len(r.Routes) < 2)) || r.Port > 65535 {
		return windowPulse{}, ErrDeskBlocked
	}
	if age := time.Since(time.UnixMilli(r.Time)); age < -2*time.Second || age > 8*time.Second {
		return windowPulse{}, ErrDeskBlocked
	}
	if now.Role == model.InstanceRoleBackend && (r.Port != now.ServerPort || len(r.Plugins) == 0 || len(r.Plugins) > 512) {
		return windowPulse{}, ErrDeskBlocked
	}
	met, e := c.Worker.GetInstanceMetrics(ctx, &workerpb.GetInstanceMetricsRequest{InstanceUuid: now.UUID, ServerPort: int32(now.ServerPort)})
	if e != nil || met == nil || !met.PlayersAvailable || int(met.OnlinePlayers) != *r.Online {
		return windowPulse{}, errPlayerCountUnavailable
	}
	after, ok := n.business.runtimePluginProcess(ctx, binding)
	if !ok || proc != after {
		return windowPulse{}, ErrDeskBlocked
	}
	return r, nil
}

func verifyLoaded(files []deskFile, plugins []pluginReceipt) error {
	for _, f := range files {
		j := f.After.Jar
		if j == nil && f.After.Missing {
			j = f.Before.Jar
		}
		if j == nil {
			continue
		}
		count := 0
		for _, v := range plugins {
			if !strings.EqualFold(v.Name, j.Plugin) {
				continue
			}
			if f.After.Missing || !v.Enabled || v.Name != j.Plugin || v.Version != j.Version || v.SHA256 != j.SHA256 {
				return ErrDeskBlocked
			}
			count++
		}
		if !f.After.Missing && count != 1 {
			return ErrDeskBlocked
		}
	}
	return nil
}

func (n *deskWorker) receiptInstalled(i *model.Instance) bool {
	if i.Role != model.InstanceRoleBackend {
		return false
	}
	r, e := n.files.CheckPathAccess(i.ID, "plugins/JMWindow.jar")
	return e == nil && r.Exists && !r.IsDir
}
