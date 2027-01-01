package process

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	containertypes "github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"
)

// 旧版本没有容器启动记录。清单只提示可能漏掉了哪些实例，不能证明实例已退出。
// 即使清单丢失，也按节点标签和实际挂载查找未接管的容器。
func (m *Manager) legacyDockerHints(known map[string]bool, legacyImport bool) error {
	f, err := os.Open(filepath.Join(m.pidDir, InstanceIndexFilename))
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxIndexBytes+1))
	if err != nil {
		return err
	}
	idx, err := DecodeInstanceIndex(raw, legacyImport)
	if err != nil {
		return err
	}
	for _, inst := range idx.Instances {
		if inst.ProcessType == string(ProcessTypeDocker) {
			known[inst.UUID] = true
		}
	}
	return nil
}

func (m *Manager) mountsDockerWorkDir(c containertypes.Summary) bool {
	for _, point := range c.Mounts {
		if point.Type != mount.TypeBind || point.Destination != containerWorkDir || !filepath.IsAbs(point.Source) {
			continue
		}
		if rel, err := filepath.Rel(m.pidDir, point.Source); err == nil && filepath.IsLocal(rel) {
			return true
		}
	}
	return false
}

const dockerStopUnknown = "Docker 容器归属或退出状态未核实，请先检查本节点的容器和引擎（最低 API " + client.MinAPIVersion + "）"

func (e *StopPreflightEvidence) blockDocker(uuid string) {
	e.LoadKnown = false
	e.Targets = append(e.Targets, StopTargetEvidence{
		ProcessType: ProcessTypeDocker, ID: uuid,
		BlockReason: dockerStopUnknown,
	})
}

// VerifyOfflineDocker 在 Worker 已退出时核对本节点留下的运行记录。
// 离线工具没有 Worker 的连接配置，不能根据环境变量去访问远端引擎。
func VerifyOfflineDocker(ctx context.Context, dir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := verifyOfflineEngine(ctx, dir, "", "")
	return err
}

type offlineDockerCheck struct {
	destination, legacyID string
	binding               string
	err                   error
}

// VerifyDockerImport 只读检查旧节点。返回值绑定到正式目的目录，不绑定到备份或暂存路径。
func VerifyDockerImport(ctx context.Context, dir, destination, legacyID string) (string, error) {
	if !filepath.IsAbs(destination) {
		return "", errDockerBinding
	}
	return verifyOfflineEngine(ctx, dir, destination, legacyID)
}

func verifyOfflineEngine(ctx context.Context, dir, destination, legacyID string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	e := StopPreflightEvidence{LoadKnown: true}
	check := offlineDockerCheck{destination: destination, legacyID: legacyID}
	NewManager(dir).checkDockerStop(ctx, entries, &e, &check)
	if check.err != nil {
		return "", check.err
	}
	if !e.LoadKnown {
		return "", errors.New(dockerStopUnknown)
	}
	return check.binding, ctx.Err()
}

func localDockerEndpoint(host string) bool {
	if host == "" || host == client.DefaultDockerHost {
		return true
	}
	if addr, ok := strings.CutPrefix(host, "tcp://"); ok {
		ap, err := netip.ParseAddrPort(addr)
		return err == nil && ap.Addr().IsLoopback()
	}
	if runtime.GOOS == "windows" {
		pipe, ok := strings.CutPrefix(host, "npipe:////./pipe/")
		return ok && pipe != "" && !strings.ContainsAny(pipe, "/\\%")
	}
	path, ok := strings.CutPrefix(host, "unix://")
	return ok && filepath.IsAbs(path) && !strings.HasPrefix(path, "//")
}

// Docker 的不同种类过滤条件按交集计算。分别按名称和平台标签查询，
// 才能同时覆盖未加标签的旧容器及被改名的带标签容器。
func listDockerStopContainers(ctx context.Context, cli dockerAPI) ([]containertypes.Summary, error) {
	var result []containertypes.Summary
	for _, filter := range []client.Filters{
		make(client.Filters).Add("name", containerNamePrefix), make(client.Filters).Add("label", containerManagedLabelKey+"="+containerManagedLabelValue),
	} {
		list, err := cli.ContainerList(ctx, client.ContainerListOptions{
			All: true, Limit: maxScannedContainers + 1, Filters: filter,
		})
		if err != nil && len(result) > 0 {
			return nil, errors.New("Docker 容器清单复核中断")
		}
		if err != nil {
			return nil, err
		}
		if list == nil || len(list) > maxScannedContainers {
			return nil, errors.New("Docker 容器清单不完整")
		}
		result = append(result, list...)
	}
	return result, nil
}

// 预检不复用周期扫描器的告警结果。每次预览、准备、提交均重新取证，
// 只核对当前节点，不能替没有 stdin 句柄的旧容器提交停止。
func (m *Manager) checkDockerStop(ctx context.Context, entries []os.DirEntry, e *StopPreflightEvidence, check *offlineDockerCheck) {
	offline := check != nil
	importing := offline && check.destination != ""
	owner, err := m.dockerOwner()
	if err != nil {
		e.blockDocker("")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	known := make(map[string]bool)
	verified := make(map[string]StopTargetEvidence)
	runs := make(map[string]dockerRun)
	for _, target := range e.Targets {
		if target.ProcessType != ProcessTypeDocker {
			continue
		}
		known[target.ID] = true
		if target.ContainerID != "" && target.BlockReason == "" && (target.Active || target.ContainerStopped) {
			verified[target.ContainerID] = target
		}
	}
	for _, entry := range entries {
		switch {
		case strings.HasSuffix(entry.Name(), dockerRunSuffix):
			run, ok := m.readDockerRun(entry, owner)
			if !ok || len(runs) >= maxScannedContainers || ctx.Err() != nil {
				e.blockDocker("")
				return
			}
			known[run.Instance] = true
			runs[run.Container] = run
		case entry.Name() == InstanceIndexFilename:
			// 不能将受损或截断的旧清单当成没有 Docker 记录。
			if !entry.Type().IsRegular() || m.legacyDockerHints(known, importing) != nil {
				e.blockDocker("")
				return
			}
		}
	}
	host := os.Getenv(client.EnvOverrideHost)
	saved, err := m.readDockerBinding()
	if err != nil {
		e.blockDocker("")
		return
	}
	evidence := saved != "" || len(known) != 0
	if !evidence && (offline || (len(entries) == 0 && host == "")) {
		if offline && check.legacyID != "" {
			check.err = errors.New("当前节点没有 Docker 实例记录，不能指定引擎身份")
		}
		return
	}
	if importing && len(runs) != 0 {
		check.err = errors.New("请在原节点核实并清理 Docker 容器运行记录后再导入")
		return
	}
	if offline && saved == "" && check.legacyID == "" {
		check.err = errDockerUnbound
		return
	}
	if offline && !localDockerEndpoint(host) {
		e.blockDocker("")
		return
	}

	cli, err := dockerClientFromEnv()
	if err != nil {
		e.blockDocker("")
		return
	}
	defer cli.Close()
	if evidence {
		if offline {
			if _, err := checkedDockerVersion(ctx, cli); err != nil {
				check.err = err
				return
			}
		}
		var confirmedID string
		if offline {
			confirmedID = check.legacyID
		}
		id, err := verifiedDockerID(ctx, cli, confirmedID)
		proof := dockerProof(owner, id)
		if err != nil || (saved != "" && saved != proof) {
			e.blockDocker("")
			return
		}
		for _, run := range runs {
			if run.Proof != "" && run.Proof != proof {
				e.blockDocker(run.Instance)
				return
			}
		}
		if importing {
			newOwner, err := NewManager(check.destination).dockerOwner()
			if err != nil {
				check.err = err
				return
			}
			check.binding = dockerProof(newOwner, id)
		}
	}
	list, err := listDockerStopContainers(ctx, cli)
	if err != nil {
		// 该节点从未登记过 Docker，且宿主未安装或当前账户无权使用引擎。
		if !offline && !evidence && localDockerEndpoint(host) && errdefs.IsInvalidArgument(err) {
			if engine, ok := cli.(engineClient); ok && m.legacyEngineUnrelated(ctx, engine) {
				return
			}
		}
		if !evidence && (client.IsErrConnectionFailed(err) || errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrNotExist)) {
			return
		}
		e.blockDocker("")
		return
	}
	if ctx.Err() != nil {
		e.blockDocker("")
		return
	}
	for _, c := range list {
		instance := c.Labels[containerInstanceLabelKey]
		worker := c.Labels[containerWorkerLabelKey]
		name := ""
		for _, candidate := range c.Names {
			if id, ok := containerUUID(strings.TrimPrefix(candidate, "/")); ok {
				name = id
				break
			}
		}
		run, recorded := runs[c.ID]
		if !recorded && worker != owner && !m.mountsDockerWorkDir(c) && !known[name] && !known[instance] {
			continue
		}
		if importing {
			check.err = errors.New("原节点仍有 Docker 容器，请核实并清理后再导入")
			return
		}
		if c.ID == "" || name == "" || (worker != "" && worker != owner) ||
			(recorded && (run.Instance != name || run.Owner != worker)) ||
			c.Labels[containerManagedLabelKey] != containerManagedLabelValue || instance != name {
			if name == "" {
				name = instance
			}
			e.blockDocker(name)
			return
		}
		if target := verified[c.ID]; target.ID == name {
			if (target.Active && c.State != "running") || (!target.Active && c.State != "exited" && c.State != "created") {
				e.blockDocker(name)
				return
			}
			continue
		}
		if c.State != "exited" && c.State != "created" {
			e.blockDocker(instance)
			return
		}
		runs[c.ID] = dockerRun{Instance: instance, Container: c.ID, Owner: worker}
	}
	for id, run := range runs {
		if verified[id].ID == run.Instance {
			continue
		}
		// 列表按名称过滤，旧容器可能被重命名。磁盘记录只能按完整 ID 排除。
		info, err := cli.ContainerInspect(ctx, id)
		if errdefs.IsNotFound(err) && ctx.Err() == nil {
			continue
		}
		if err != nil || ctx.Err() != nil || !run.stopped(info) {
			e.blockDocker(run.Instance)
			return
		}
	}
}

func (r dockerRun) stopped(info containertypes.InspectResponse) bool {
	if info.ID != r.Container || info.State == nil || info.Config == nil ||
		info.HostConfig == nil || info.HostConfig.RestartPolicy.Name != containertypes.RestartPolicyDisabled ||
		strings.TrimPrefix(info.Name, "/") != containerNamePrefix+r.Instance ||
		info.Config.Labels[containerManagedLabelKey] != containerManagedLabelValue ||
		info.Config.Labels[containerInstanceLabelKey] != r.Instance || info.Config.Labels[containerWorkerLabelKey] != r.Owner {
		return false
	}
	s := info.State
	return !s.Running && !s.Restarting && !s.Paused && !s.Dead && s.Pid == 0 && (s.Status == "exited" || s.Status == "created")
}
