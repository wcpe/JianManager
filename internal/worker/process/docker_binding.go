package process

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// 节点绑定独立于单个容器记录。正常退出只清理运行记录，不删除引擎身份。
// 文件只保存节点、端点和守护进程 ID 的联合摘要，不保存连接串。
// DockerBindingFile 在导入到新路径时需要按目标节点重新计算。
const DockerBindingFile = ".jm-docker-engine"

var errDockerBinding = errors.New("Docker 引擎端点、守护进程身份或节点归属不一致，请核对原节点引擎")

var errDockerUnbound = errors.New("旧节点缺少 Docker 身份绑定，请从原 Worker 环境核对 docker info 的 ID，用 jmctl upgrade worker --name NAME --bind-only --docker-engine-id ID 登记，或在导入时指定 --docker-engine-id")

func (m *Manager) readDockerBinding() (string, error) {
	path := filepath.Join(m.pidDir, DockerBindingFile)
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil || !st.Mode().IsRegular() || st.Size() != 64 {
		return "", errDockerBinding
	}
	f, err := os.Open(path)
	if err != nil {
		return "", errDockerBinding
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return "", errDockerBinding
	}
	data, err := io.ReadAll(io.LimitReader(f, 65))
	if err != nil || len(data) != 64 || strings.Trim(string(data), "0123456789abcdef") != "" {
		return "", errDockerBinding
	}
	return string(data), nil
}

func (m *Manager) dockerBinding(ctx context.Context, cli dockerAPI, confirmedID string) (string, error) {
	owner, err := m.dockerOwner()
	if err != nil {
		return "", err
	}
	id, err := verifiedDockerID(ctx, cli, confirmedID)
	if err != nil {
		return "", err
	}
	return dockerProof(owner, id), nil
}

func verifiedDockerID(ctx context.Context, cli dockerAPI, confirmedID string) (string, error) {
	id, err := cli.DockerDaemon(ctx)
	if err != nil && missingLocalDocker(err) {
		return "", errNoLocalDocker
	}
	if err != nil || strings.TrimSpace(id) == "" {
		return "", errors.New("无法读取 Docker 守护进程身份，请检查引擎和访问权限")
	}
	if confirmedID != "" && confirmedID != id {
		return "", errDockerBinding
	}
	return id, nil
}

func dockerProof(owner, id string) string {
	return dockerDigest(owner + "\x00" + dockerEngineDigest() + "\x00" + id)
}

// 先写完临时文件再以不可覆盖的方式提交。并发首次登记只接受同一绑定。
func (m *Manager) persistDockerBinding(proof string) error {
	if err := os.MkdirAll(m.pidDir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(m.pidDir, ".jm-engine-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = io.WriteString(f, proof)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Link(f.Name(), filepath.Join(m.pidDir, DockerBindingFile)); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	current, err := m.readDockerBinding()
	if err != nil || current != proof {
		return errDockerBinding
	}
	return nil
}

// 未绑定时只允许全新节点自动选择引擎。不能把旧节点的清单刷新为新快照后再当成首次启动。
func (m *Manager) checkUnboundIndex() error {
	path := filepath.Join(m.pidDir, InstanceIndexFilename)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return errDockerBinding
	}
	if m.localIndex != nil && os.SameFile(info, m.localIndex) && info.Size() == m.localIndex.Size() && info.ModTime() == m.localIndex.ModTime() {
		return nil
	}
	known := make(map[string]bool)
	if err := m.legacyDockerHints(known, nil, false); err != nil {
		return errDockerBinding
	}
	if len(known) > 0 {
		return errDockerUnbound
	}
	return nil
}

// 所有入口读取同一份磁盘证据。清单只标记需要核实的实例，不能用它代替容器的实际退出状态。
type dockerEvidence struct {
	owner, saved string
	known        map[string]bool
	workDirs     []string
	runs         map[string]dockerRun
}

func (m *Manager) dockerEvidence(entries []os.DirEntry, legacyImport bool) (dockerEvidence, error) {
	var e dockerEvidence
	var err error
	e.owner, err = m.dockerOwner()
	if err != nil {
		return e, err
	}
	e.saved, err = m.readDockerBinding()
	if err != nil {
		return e, err
	}
	e.known = make(map[string]bool)
	e.runs = make(map[string]dockerRun)
	for _, entry := range entries {
		switch {
		case strings.HasSuffix(entry.Name(), dockerRunSuffix):
			run, ok := m.readDockerRun(entry, e.owner)
			if !ok || len(e.runs) >= maxScannedContainers {
				return e, errDockerBinding
			}
			e.runs[run.Container] = run
		case entry.Name() == InstanceIndexFilename:
			if !entry.Type().IsRegular() || m.legacyDockerHints(e.known, &e.workDirs, legacyImport) != nil {
				return e, errors.New("无法核对节点 Docker 实例清单")
			}
		}
	}
	return e, nil
}

func (e dockerEvidence) present() bool { return e.saved != "" || len(e.runs) != 0 || len(e.known) != 0 }

// 核验已连接的实际守护进程。只允许显式核实的旧节点或无历史的首次启动建立身份。
func (e dockerEvidence) verify(ctx context.Context, cli dockerAPI, confirmedID string) (string, error) {
	id, err := verifiedDockerID(ctx, cli, confirmedID)
	if err != nil {
		return "", err
	}
	proof := dockerProof(e.owner, id)
	if e.saved != "" && e.saved != proof {
		return "", errDockerBinding
	}
	for _, run := range e.runs {
		if run.Proof != "" && run.Proof != proof {
			return "", errDockerBinding
		}
	}
	return id, nil
}

func (m *Manager) operationEvidence() (dockerEvidence, error) {
	m.indexFileMu.Lock()
	defer m.indexFileMu.Unlock()
	entries, err := os.ReadDir(m.pidDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return dockerEvidence{}, err
	}
	e, err := m.dockerEvidence(entries, false)
	if err != nil {
		return e, err
	}
	if e.saved == "" {
		if len(e.known) > 0 {
			if err := m.checkUnboundIndex(); err != nil {
				return e, err
			}
		}
		for _, run := range e.runs {
			if run.Proof == "" {
				return e, errDockerUnbound
			}
		}
	}
	return e, nil
}

func (m *Manager) dockerStartProof(ctx context.Context, cli dockerAPI) (string, error) {
	e, err := m.operationEvidence()
	if err != nil {
		return "", err
	}
	id, err := e.verify(ctx, cli, "")
	if err != nil {
		return "", err
	}
	return dockerProof(e.owner, id), nil
}

// 对同一容器的后续操作必须始终在创建时的守护进程上执行，包括处理未找到的回执。
func (m *Manager) recheckDockerEngine(ctx context.Context, cli dockerAPI, expected string) error {
	if expected == "" {
		return errDockerBinding
	}
	proof, err := m.dockerBinding(ctx, cli, "")
	if err != nil {
		return err
	}
	saved, err := m.readDockerBinding()
	if err != nil || proof != expected || saved != "" && saved != expected {
		return errDockerBinding
	}
	return ctx.Err()
}

// 已发出启动且引擎可能已执行时保留身份。登记失败也不能把运行中的容器报告为启动失败。
func (m *Manager) retainDockerBinding(proof string) {
	if saved, err := m.readDockerBinding(); err == nil && saved == proof {
		return
	}
	if err := m.persistDockerBinding(proof); err != nil {
		slog.Error("无法保存 Docker 身份，保留启动记录待核实", "error", err)
	}
}
