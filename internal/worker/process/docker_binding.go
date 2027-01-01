package process

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// 节点绑定独立于单个容器记录。正常退出只清理运行记录，不删除引擎身份。
// 文件只保存节点、端点和守护进程 ID 的联合摘要，不保存连接串。
const dockerBindingFile = ".jm-docker-engine"

var errDockerBinding = errors.New("Docker 引擎端点、守护进程身份或节点归属不一致，请核对原节点引擎")

func (m *Manager) readDockerBinding() (string, error) {
	path := filepath.Join(m.pidDir, dockerBindingFile)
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
	id, err := cli.DockerDaemon(ctx)
	if err != nil || strings.TrimSpace(id) == "" {
		return "", errors.New("无法读取 Docker 守护进程身份，请检查引擎和访问权限")
	}
	if confirmedID != "" && confirmedID != id {
		return "", errDockerBinding
	}
	return dockerDigest(owner + "\x00" + dockerEngineDigest() + "\x00" + id), nil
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
	if err = os.Link(f.Name(), filepath.Join(m.pidDir, dockerBindingFile)); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	current, err := m.readDockerBinding()
	if err != nil || current != proof {
		return errDockerBinding
	}
	return nil
}

func (m *Manager) checkDockerBinding(ctx context.Context, cli dockerAPI, register bool) error {
	saved, err := m.readDockerBinding()
	if err != nil {
		return err
	}
	if saved == "" && !register {
		return nil
	}
	proof, err := m.dockerBinding(ctx, cli, "")
	if err != nil {
		return err
	}
	if saved == "" {
		// 初次启动也不能在其他节点的遗留容器记录上直接登记新引擎。
		entries, err := os.ReadDir(m.pidDir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		owner, err := m.dockerOwner()
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), dockerRunSuffix) {
				if _, ok := m.readDockerRun(entry, owner); !ok {
					return errDockerBinding
				}
			}
		}
		return m.persistDockerBinding(proof)
	}
	if saved != proof {
		return errDockerBinding
	}
	return nil
}
