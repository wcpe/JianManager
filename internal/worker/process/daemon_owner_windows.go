package process

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/wcpe/JianManager/internal/platform/managedsvc"
	"github.com/wcpe/JianManager/internal/worker/daemon"
)

// Worker 与应急工具共用映像、PID 与管道归属检查。新建进程等待发布记录，
// 恢复时若原记录消失也不能降级为无条件拨号。
func (d *daemonStrategy) dialControl(addr string) (net.Conn, error) {
	dir, err := filepath.Abs(d.pidDir)
	if err != nil {
		return nil, err
	}
	owner, err := workerPipeOwner(dir)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	id, workDir, pid, generation := d.spec.UUID, d.spec.WorkDir, d.wrapperPID, d.generation
	d.mu.Unlock()
	if !strings.EqualFold(addr, daemon.SocketAddr(dir, id)) {
		return nil, errors.New("wrapper 管道地址与实例名称不符")
	}
	if pid == 0 {
		rec, e := daemon.NewPIDFile(daemon.PIDFileName(dir, id)).ReadRecord()
		if e != nil {
			return nil, e
		}
		pid, generation = rec.WrapperPID, rec.Generation
	}
	return daemon.DialWrapperPipe(dir, id, daemon.PIDRecord{WrapperPID: pid, Generation: generation, WorkDir: workDir}, owner)
}

// 从固定的节点数据根定位清单，不采用 PID 记录中的程序路径或部署标识。
func workerPipeOwner(dir string) (*daemon.PipeOwner, error) {
	invalid := errors.New("wrapper 目录、节点或安装清单不符，拒绝连接")
	node := filepath.Dir(filepath.Dir(filepath.Dir(dir)))
	root := filepath.Dir(filepath.Dir(node))
	managed := managedsvc.Enabled()
	if managed && !strings.EqualFold(node, filepath.Clean(os.Getenv(managedsvc.WorkDirEnv))) {
		return nil, invalid
	}
	if !strings.EqualFold(filepath.Base(filepath.Dir(node)), "workers") || !strings.EqualFold(dir, filepath.Join(node, "data", "var", "servers")) {
		if managed {
			return nil, invalid
		}
		return nil, nil
	}
	file := filepath.Join(root, "install.json")
	info, err := os.Lstat(file)
	if errors.Is(err, os.ErrNotExist) && !managed {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8<<20 {
		return nil, invalid
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var m struct {
		InstallRoot, DeploymentID string
		SchemaVersion             int
		RetainedWorkerImages      map[string]string
		Components                []struct {
			Role, NodeName, ServiceName, InstallPhase, DataPath, ProgramPath, Version, SHA256 string
			Managed                                                                           bool
			PreviousVersion                                                                   *struct{ Version, SHA256 string }
		}
	}
	if json.Unmarshal(data, &m) != nil || m.SchemaVersion != 1 || m.DeploymentID == "" || !strings.EqualFold(filepath.Clean(m.InstallRoot), root) {
		return nil, invalid
	}
	var owner *daemon.PipeOwner
	for _, c := range m.Components {
		if c.Role != "worker" || !strings.EqualFold(c.NodeName, filepath.Base(node)) {
			continue
		}
		if owner != nil || !c.Managed || c.InstallPhase == "detached" || c.DataPath != "workers/"+c.NodeName+"/data" ||
			(managed && (c.ServiceName == "" || c.ServiceName != os.Getenv("JIANMANAGER_JMCTL_SERVICE"))) {
			return nil, invalid
		}
		owner = &daemon.PipeOwner{Root: root, NodeName: c.NodeName, Version: c.Version, ProgramPath: c.ProgramPath, SHA256: c.SHA256, Retained: m.RetainedWorkerImages}
		if c.PreviousVersion != nil {
			owner.PreviousVersion, owner.PreviousSHA256 = c.PreviousVersion.Version, c.PreviousVersion.SHA256
		}
	}
	if owner == nil {
		return nil, invalid
	}
	return owner, nil
}
