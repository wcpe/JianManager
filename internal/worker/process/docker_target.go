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

// 路径可能尚未完整创建。解析最长的现有父目录，仍保留原路径用于比较。
func resolvedMountPath(path string) string {
	var suffix string
	for {
		physical, err := filepath.EvalSymlinks(path)
		if err == nil {
			return filepath.Join(physical, suffix)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return ""
		}
		parent, name := filepath.Split(path)
		parent = filepath.Clean(parent)
		if parent == path || name == "" {
			return ""
		}
		suffix = filepath.Join(name, suffix)
		path = parent
	}
}

// 每次清单核验只解析一次工作目录和目录别名。宿主挂载源本身、父目录及子目录都可能占用存档。
type dockerWorkDirs map[string]bool

func (dirs dockerWorkDirs) add(work string) {
	if !filepath.IsAbs(work) || dirs[work] {
		return
	}
	dirs[work] = true
	if resolved := resolvedMountPath(work); resolved != "" {
		dirs[resolved] = true
	}
}

func (dirs dockerWorkDirs) overlaps(c ct.Summary) bool {
	for _, point := range c.Mounts {
		if point.Type != mount.TypeBind || !filepath.IsAbs(point.Source) {
			continue
		}
		for _, src := range []string{point.Source, resolvedMountPath(point.Source)} {
			if src == "" {
				continue
			}
			for work := range dirs {
				if rel, err := filepath.Rel(work, src); err == nil && filepath.IsLocal(rel) {
					return true
				}
				if rel, err := filepath.Rel(src, work); err == nil && filepath.IsLocal(rel) {
					return true
				}
			}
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
	dirs := dockerWorkDirs{}
	dirs.add(work)
	runs := make(map[string]dockerRun)
	for key, run := range disk.runs {
		if run.Instance == uuid {
			runs[key] = run
		}
	}
	for _, c := range list {
		_, recorded := runs[c.ID]
		named := dockerTargetName(c, uuid)
		if !recorded && !named && c.Labels[containerInstanceLabelKey] != uuid && !dirs.overlaps(c) {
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
		dirs := dockerWorkDirs{}
		dirs.add(work)
		// 从未使用 Docker 的本机允许没有引擎，若可连接仍检查实际挂载和遗留标签。
		list, err := dockerInventory(ctx, cli)
		if err != nil {
			if ctx.Err() == nil && localDockerEndpoint(os.Getenv(client.EnvOverrideHost)) {
				if client.IsErrConnectionFailed(err) || errors.Is(err, os.ErrNotExist) {
					return nil
				}
				if engine, ok := cli.(engineClient); ok && errdefs.IsInvalidArgument(err) && m.legacyEngineUnrelated(ctx, engine, dirs) {
					return nil
				}
			}
			return err
		}
		for _, c := range list {
			if dockerTargetName(c, uuid) || c.Labels[containerInstanceLabelKey] == uuid || dirs.overlaps(c) {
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
	list, proof, err := m.inventoryForEvidence(ctx, cli, disk, expected)
	return disk, list, proof, err
}

func (m *Manager) inventoryForEvidence(ctx context.Context, cli dockerAPI, disk dockerEvidence, expected string) ([]ct.Summary, string, error) {
	id, err := disk.verify(ctx, cli, "")
	if err != nil {
		return nil, "", err
	}
	proof := dockerProof(disk.owner, id)
	if expected != "" && expected != proof {
		return nil, "", errDockerBinding
	}
	list, err := dockerInventory(ctx, cli)
	if err != nil {
		return nil, "", err
	}
	if err = m.recheckDockerEngine(ctx, cli, proof); err != nil {
		return nil, "", err
	}
	return list, proof, nil
}
