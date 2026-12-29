package daemon

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

// BindLaunchCgroup 将硬限额的准备工作放在创建进程之前。clone3 直接在指定叶组
// 内创建 wrapper，不把初始化分配记到 Worker 上。调用方必须保持 fd 到 Start 返回。
func BindLaunchCgroup(cmd *exec.Cmd, id string, cpu float64, hardMB int64) (*os.File, error) {
	if cpu == 0 && hardMB == 0 {
		return nil, nil
	}
	if !CgroupIsolationEnabled() {
		return nil, fmt.Errorf("已关闭 daemon cgroup 隔离，无法执行实例硬限制")
	}
	own, err := ownCgroupReader()
	if err != nil {
		return nil, err
	}
	target, ok := DaemonCgroupDirFor(own, id)
	if !ok || own == target {
		return nil, fmt.Errorf("无法定位 systemd 服务的实例 cgroup，拒绝无硬限制启动")
	}
	dir := cgroupFSPath(target)
	if err := prepareCgroup(dir, cpu, hardMB); err != nil {
		return nil, err
	}
	fd, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.UseCgroupFD = true
	cmd.SysProcAttr.CgroupFD = int(fd.Fd())
	return fd, nil
}
