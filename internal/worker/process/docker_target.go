package process

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	ct "github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"
)

// 工作目录可能只挂载了子目录，或者上级目录整体挂载到了容器中。
// 此处宁可保留一个无法辨认的容器，也不能把正在使用的目录判为空闲。
func dockerMountOverlap(c ct.Summary, work string) bool {
	if !filepath.IsAbs(work) {
		return false
	}
	for _, point := range c.Mounts {
		if point.Type != mount.TypeBind || !filepath.IsAbs(point.Source) {
			continue
		}
		if rel, err := filepath.Rel(work, point.Source); err == nil && filepath.IsLocal(rel) {
			return true
		}
		if rel, err := filepath.Rel(point.Source, work); err == nil && filepath.IsLocal(rel) {
			return true
		}
	}
	return false
}

func dockerTargetName(c ct.Summary, uuid string) bool {
	for _, name := range c.Names {
		if strings.TrimPrefix(name, "/") == containerNamePrefix+uuid {
			return true
		}
	}
	return false
}

// 不按名称过滤。旧代容器可能已改名，也可能只剩运行回执或目录挂载。
// 先彻底核实，再决定是否允许清理已停止的同名容器。备份和目录检查始终只读。
func (m *Manager) checkDockerTarget(ctx context.Context, cli dockerAPI, uuid, work, expected string, cleanup bool) error {
	disk, list, proof, err := m.verifiedInventory(ctx, cli, expected)
	if err != nil {
		return err
	}
	runs := make(map[string]dockerRun)
	for key, run := range disk.runs {
		if run.Instance == uuid {
			runs[key] = run
		}
	}
	for _, c := range list {
		_, recorded := runs[c.ID]
		named := dockerTargetName(c, uuid)
		if !recorded && !named && c.Labels[containerInstanceLabelKey] != uuid && !dockerMountOverlap(c, work) {
			continue
		}
		owner := c.Labels[containerWorkerLabelKey]
		if owner != "" && owner != disk.owner {
			return errors.New("同名容器不属于当前节点，请先核对")
		}
		if !named || c.ID == "" || c.Labels[containerManagedLabelKey] != containerManagedLabelValue ||
			c.Labels[containerInstanceLabelKey] != uuid || recorded && owner != disk.owner ||
			c.State != "exited" && c.State != "created" {
			return errors.New(dockerStopUnknown)
		}
		runs[c.ID] = dockerRun{Instance: uuid, Container: c.ID, Owner: owner}
	}
	var retired []string
	for key, run := range runs {
		info, err := cli.ContainerInspect(ctx, key)
		if errdefs.IsNotFound(err) && ctx.Err() == nil {
			continue
		}
		if err != nil || !run.stopped(info) {
			return errors.New(dockerStopUnknown)
		}
		retired = append(retired, key)
	}
	if err := m.recheckDockerEngine(ctx, cli, proof); err != nil {
		return err
	}
	if !cleanup {
		return nil
	}
	for _, key := range retired {
		if err := cli.ContainerRemove(ctx, key, client.ContainerRemoveOptions{}); err != nil && !errdefs.IsNotFound(err) {
			return err
		}
		if err := m.recheckDockerEngine(ctx, cli, proof); err != nil {
			return err
		}
	}
	for key := range runs {
		m.forgetExitedDockerRun(key, proof)
	}
	return nil
}

// VerifyDockerWorkDir 在删除托管目录之前复核，包括 Worker 重启后尚未重建内存登记的情形。
func (m *Manager) VerifyDockerWorkDir(ctx context.Context, uuid, work string) error {
	disk, err := m.operationEvidence()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cli, err := dockerClientFromEnv()
	if err != nil {
		return err
	}
	defer cli.Close()
	if !disk.present() {
		// 从未使用 Docker 的本机允许没有引擎，若可连接仍检查实际挂载和遗留标签。
		list, err := dockerInventory(ctx, cli)
		if err != nil {
			if ctx.Err() == nil && localDockerEndpoint(os.Getenv(client.EnvOverrideHost)) {
				if client.IsErrConnectionFailed(err) || errors.Is(err, os.ErrNotExist) {
					return nil
				}
				if engine, ok := cli.(engineClient); ok && errdefs.IsInvalidArgument(err) && m.legacyEngineUnrelated(ctx, engine) {
					return nil
				}
			}
			return err
		}
		for _, c := range list {
			if dockerTargetName(c, uuid) || c.Labels[containerInstanceLabelKey] == uuid || dockerMountOverlap(c, work) {
				return errDockerUnbound
			}
		}
		return ctx.Err()
	}
	return m.checkDockerTarget(ctx, cli, uuid, work, "", false)
}

func (m *Manager) verifiedInventory(ctx context.Context, cli dockerAPI, expected string) (dockerEvidence, []ct.Summary, string, error) {
	disk, err := m.operationEvidence()
	if err != nil {
		return disk, nil, "", err
	}
	id, err := disk.verify(ctx, cli, "")
	if err != nil {
		return disk, nil, "", err
	}
	proof := dockerProof(disk.owner, id)
	if expected != "" && expected != proof {
		return disk, nil, "", errDockerBinding
	}
	list, err := dockerInventory(ctx, cli)
	if err != nil {
		return disk, nil, "", err
	}
	if err = m.recheckDockerEngine(ctx, cli, proof); err != nil {
		return disk, nil, "", err
	}
	return disk, list, proof, nil
}

// 心跳取证允许识别已经改名的受管容器。不能把引擎不可达或身份漂移报告成已停止。
func (m *Manager) dockerContainerRunning(uuid string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cli, err := dockerClientFromEnv()
	if err != nil {
		return false, err
	}
	defer cli.Close()
	disk, list, proof, err := m.verifiedInventory(ctx, cli, "")
	if err != nil {
		return false, err
	}
	for _, c := range list {
		run, recorded := disk.runs[c.ID]
		label := c.Labels[containerInstanceLabelKey]
		named := dockerTargetName(c, uuid)
		if !named && label != uuid && (!recorded || run.Instance != uuid) {
			continue
		}
		owner := c.Labels[containerWorkerLabelKey]
		if owner != "" && owner != disk.owner || label != "" && label != uuid || recorded && run.Instance != uuid ||
			!named && !recorded && (owner != disk.owner || c.Labels[containerManagedLabelKey] != containerManagedLabelValue) {
			return false, errDockerBinding
		}
		if c.State == "running" {
			return true, nil
		}
		if c.State != "created" && c.State != "exited" {
			return false, errors.New(dockerStopUnknown)
		}
	}
	for id, run := range disk.runs {
		if run.Instance != uuid {
			continue
		}
		info, err := cli.ContainerInspect(ctx, id)
		if errdefs.IsNotFound(err) {
			continue
		}
		if err != nil || !run.stopped(info) {
			return false, errors.New(dockerStopUnknown)
		}
	}
	return false, m.recheckDockerEngine(ctx, cli, proof)
}
