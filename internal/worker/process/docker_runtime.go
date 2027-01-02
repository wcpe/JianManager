package process

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/moby/moby/client"
)

// 每个容器单独记录，旧代的退出回执只能清理自己的文件。容器 ID 来自引擎，
// 不能直接用作文件名。端点只保存摘要，换了引擎后不能拿空清单当作原容器已消失。
const dockerRunSuffix = ".docker.json"

type dockerRun struct {
	Instance  string `json:"instance"`
	Container string `json:"container"`
	Owner     string `json:"owner"`
	Engine    string `json:"engine"`
	Proof     string `json:"binding,omitempty"`
}

func dockerDigest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func (m *Manager) dockerOwner() (string, error) {
	if m == nil || m.pidDir == "" {
		return "", errors.New("缺少 Worker 实例目录")
	}
	dir, err := filepath.Abs(m.pidDir)
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" {
		dir = strings.ToLower(dir)
	}
	return dockerDigest(dir), nil
}

func dockerEngineDigest() string {
	host := os.Getenv(client.EnvOverrideHost)
	if host == "" {
		host = client.DefaultDockerHost
	}
	return dockerDigest(host)
}

func dockerRunName(id string) string { return dockerDigest(id) + dockerRunSuffix }

func (m *Manager) saveDockerRun(uuid, id, proof string) error {
	owner, err := m.dockerOwner()
	if err != nil {
		return err
	}
	if uuid == "" || id == "" {
		return errors.New("缺少实例或容器 ID")
	}
	if err := os.MkdirAll(m.pidDir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(m.pidDir, ".docker-run-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(dockerRun{Instance: uuid, Container: id, Owner: owner, Engine: dockerEngineDigest(), Proof: proof})
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	// 只在发布运行记录时串行化，临时文件的编码和同步不占用快照锁。
	m.indexFileMu.Lock()
	defer m.indexFileMu.Unlock()
	return os.Rename(f.Name(), filepath.Join(m.pidDir, dockerRunName(id)))
}

// 成功运行或可能已经运行过的容器，只有持久绑定可用后才能移除最后一份身份凭据。
func (m *Manager) forgetExitedDockerRun(id, proof string) {
	saved, err := m.readDockerBinding()
	if err != nil || saved == "" || saved != proof {
		return
	}
	m.forgetDockerRun(id)
}

func (m *Manager) forgetDockerRun(id string) {
	if m == nil || m.pidDir == "" || id == "" {
		return
	}
	// ContainerWait 与 Stop 的末次复核可能同时执行。不能在枚举文件和读取回执之间移除记录。
	m.indexFileMu.Lock()
	defer m.indexFileMu.Unlock()
	if err := os.Remove(filepath.Join(m.pidDir, dockerRunName(id))); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("清理已退出容器的启动记录失败，停机前将再次核对", "error", err)
	}
}

func (m *Manager) readDockerRun(entry os.DirEntry, owner string) (dockerRun, bool) {
	if !entry.Type().IsRegular() {
		return dockerRun{}, false
	}
	f, err := os.Open(filepath.Join(m.pidDir, entry.Name()))
	if err != nil {
		return dockerRun{}, false
	}
	defer f.Close()
	const maxRecord = 4096
	data, err := io.ReadAll(io.LimitReader(f, maxRecord+1))
	var run dockerRun
	ok := err == nil && len(data) <= maxRecord && uniqueJSON(data) && json.Unmarshal(data, &run) == nil &&
		run.Instance != "" && run.Container != "" && entry.Name() == dockerRunName(run.Container) &&
		run.Owner == owner && run.Engine == dockerEngineDigest()
	return run, ok
}
