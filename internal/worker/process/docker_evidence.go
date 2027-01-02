package process

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	ct "github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

var errNoLocalDocker = errors.New("本机没有可连接的 Docker 引擎")

func missingLocalDocker(err error) bool {
	host := os.Getenv(client.EnvOverrideHost)
	return (host == "" || host == client.DefaultDockerHost || strings.HasPrefix(host, "unix://") || strings.HasPrefix(host, "npipe://")) && (client.IsErrConnectionFailed(err) || errors.Is(err, os.ErrNotExist))
}

// 本批证据先按实例聚合，名称只用于发现冲突。完整 ID 或同节点受管标签才能证明归属。
type dockerObservation struct {
	running  bool
	conflict bool
}

func (disk dockerEvidence) observeDocker(list []ct.Summary) (map[string]dockerObservation, map[string]bool) {
	byInstance := make(map[string]dockerObservation)
	seen := make(map[string]bool)
	for _, c := range list {
		run, recorded := disk.runs[c.ID]
		label := c.Labels[containerInstanceLabelKey]
		owner := c.Labels[containerWorkerLabelKey]
		managed := c.Labels[containerManagedLabelKey]
		ids := []string{label, run.Instance}
		for _, name := range c.Names {
			if uuid, ok := containerUUID(strings.TrimPrefix(name, "/")); ok {
				ids = append(ids, uuid)
			}
		}
		for _, uuid := range ids {
			if uuid == "" {
				continue
			}
			obs := byInstance[uuid]
			byID := recorded && run.Instance == uuid
			byLabel := label == uuid && owner == disk.owner && managed == containerManagedLabelValue
			switch {
			case c.ID == "" || !byID && !byLabel || recorded && !byID ||
				owner != "" && owner != disk.owner || label != "" && label != uuid || managed != "" && managed != containerManagedLabelValue:
				obs.conflict = true
			case c.State == "running":
				obs.running = true
				seen[c.ID] = true
			case c.State != "created" && c.State != "exited":
				obs.conflict = true
			}
			byInstance[uuid] = obs
		}
	}
	return byInstance, seen
}

func (m *Manager) resolveDockerEvidence(parent context.Context, out []InstanceEvidence, pending []int) {
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	if ctx.Err() != nil {
		return
	}
	disk, err := m.operationEvidence()
	if err != nil || ctx.Err() != nil {
		return
	}
	cli, err := dockerClientFromEnv()
	if err == nil {
		defer cli.Close()
	}
	var list []ct.Summary
	var proof string
	if err == nil {
		list, proof, err = m.inventoryForEvidence(ctx, cli, disk, "")
	}
	if err != nil {
		// 从未使用 Docker 且没有实例登记或 PID 记录时，保留旧的空实例应答。
		if !disk.present() && ctx.Err() == nil && errors.Is(err, errNoLocalDocker) {
			for _, i := range pending {
				if out[i].Detail == "" {
					out[i].inconclusive = false
				}
			}
		}
		return
	}

	observed, runningIDs := disk.observeDocker(list)
	requested := make(map[string]bool, len(pending))
	for _, i := range pending {
		requested[out[i].UUID] = true
	}
	inspected := false
	for id, run := range disk.runs {
		if !requested[run.Instance] || runningIDs[id] {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		inspected = true
		info, err := cli.ContainerInspect(ctx, id)
		if errdefs.IsNotFound(err) {
			continue
		}
		if err != nil || !run.stopped(info) {
			observed[run.Instance] = dockerObservation{conflict: true}
		}
	}
	// 快照读取前后已核对引擎。只有追加查询过旧 ID 才需要再次复核。
	if ctx.Err() != nil || inspected && m.recheckDockerEngine(ctx, cli, proof) != nil {
		return
	}
	for _, i := range pending {
		ev := &out[i]
		obs := observed[ev.UUID]
		if obs.conflict {
			continue
		}
		*ev = InstanceEvidence{UUID: ev.UUID, Running: obs.running, ContainerRunning: obs.running}
		if obs.running {
			ev.Detail = "容器在跑"
		}
	}
}
