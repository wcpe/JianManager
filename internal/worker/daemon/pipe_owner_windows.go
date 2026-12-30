package daemon

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// PipeOwner 来自当前安装清单。仅比较版本目录名不能证明旧 wrapper 仍属于所选节点。
type PipeOwner struct {
	Root, NodeName, Version, ProgramPath, SHA256 string
	PreviousVersion, PreviousSHA256              string
	Retained                                     map[string]string
}

var (
	pipeWorkerName    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)
	pipeWorkerVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+_-]{0,127}$`)
)

// VerifyImage 在建立管道连接前验证真实进程的路径和制品摘要。历史程序只接受
// 同一部署、同一节点、精确版本目录里的已登记映像，不从磁盘自动收编。
func (o PipeOwner) VerifyImage(image string) error {
	foreign := fmt.Errorf("管道服务端程序不属于 Worker %s", o.NodeName)
	version := filepath.Base(filepath.Dir(image))
	if !filepath.IsAbs(o.Root) || !filepath.IsAbs(image) || !filepath.IsLocal(o.NodeName) || !pipeWorkerName.MatchString(o.NodeName) ||
		!filepath.IsLocal(version) || !pipeWorkerVersion.MatchString(version) || strings.Contains(version, "..") || strings.HasSuffix(version, ".") {
		return foreign
	}
	key := "workers/" + o.NodeName + "/versions/" + strings.ToLower(version) + "/worker.exe"
	if !equalPath(image, filepath.Join(o.Root, key)) {
		return foreign
	}
	digest := o.Retained[key]
	switch {
	case strings.EqualFold(version, o.Version):
		if !equalPath(image, filepath.Join(o.Root, o.ProgramPath)) {
			return foreign
		}
		digest = o.SHA256
	case strings.EqualFold(version, o.PreviousVersion):
		digest = o.PreviousSHA256
	}
	if len(digest) != 64 {
		return foreign
	}
	if err := checkPipePath(image); err != nil {
		return err
	}
	f, err := os.Open(image)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil || fmt.Sprintf("%x", h.Sum(nil)) != digest {
		return fmt.Errorf("节点 %s 的 wrapper 程序摘要不符", o.NodeName)
	}
	return nil
}

func equalPath(a, b string) bool { return strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) }

func checkPipePath(path string) error {
	for p := path; ; p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		attrs, ok := info.Sys().(*syscall.Win32FileAttributeData)
		if info.Mode()&os.ModeSymlink != 0 || ok && attrs.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return errors.New("wrapper 路径包含链接或重解析点")
		}
		if filepath.Dir(p) == p {
			return nil
		}
	}
}

// 允许已明确就地接入的外部目录，但不能从其它节点或另一套部署接管游戏目录。
func (o PipeOwner) checkInstanceDirectory(dir, workDir string) error {
	if !equalPath(dir, filepath.Join(o.Root, "workers", o.NodeName, "data", "var", "servers")) || !filepath.IsAbs(workDir) {
		return errors.New("wrapper 数据目录或工作目录不属于所选节点")
	}
	if info, err := os.Stat(workDir); err != nil || !info.IsDir() {
		return errors.New("无法核实实例工作目录")
	}
	if err := checkPipePath(workDir); err != nil {
		return err
	}
	if rel, e := filepath.Rel(dir, workDir); e == nil && filepath.IsLocal(rel) && rel != "." {
		return nil
	}
	for p := workDir; ; p = filepath.Dir(p) {
		if _, err := os.Lstat(filepath.Join(p, "install.json")); !errors.Is(err, os.ErrNotExist) {
			return errors.New("实例工作目录位于其它受管目录")
		}
		if p == filepath.Dir(p) {
			break
		}
	}
	return nil
}

// DialWrapperPipe 先锁定原 wrapper 的进程句柄再拨号。wrapper 每次 Accept
// 都会替换旧连接，因此错误根、错代、错节点必须在首次拨号前就被拒绝。
func DialWrapperPipe(dir, id string, want PIDRecord, owner *PipeOwner) (net.Conn, error) {
	if id == "" || strings.ContainsAny(id, "/\\:") || !filepath.IsLocal(id) || filepath.Base(id) != id {
		return nil, errors.New("实例标识无效")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	addr := SocketAddr(dir, id)
	path := PIDFileName(dir, id)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("实例 PID 记录无效")
	}
	file := NewPIDFile(path)
	rec, err := file.ReadRecord()
	if err != nil || rec.WrapperPID <= 0 || rec.WrapperPID != want.WrapperPID || rec.Generation != want.Generation ||
		!strings.EqualFold(rec.SocketAddr, addr) || (rec.InstanceUUID != "" && rec.InstanceUUID != id) || (want.WorkDir != "" && !equalPath(want.WorkDir, rec.WorkDir)) {
		return nil, errors.New("实例 PID 记录已变化，拒绝连接")
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(rec.WrapperPID))
	if err != nil {
		return nil, fmt.Errorf("命名管道服务端 PID 与实例记录不符或无法核实: %w", err)
	}
	defer windows.CloseHandle(h)
	var start, exit, kernel, user windows.Filetime
	if err = windows.GetProcessTimes(h, &start, &exit, &kernel, &user); err != nil {
		return nil, err
	}
	if start.Nanoseconds() > info.ModTime().UnixNano() || exit.LowDateTime != 0 || exit.HighDateTime != 0 {
		return nil, errors.New("wrapper 进程时间与 PID 记录不符，拒绝连接")
	}
	buf := make([]uint16, 32768)
	size := uint32(len(buf))
	if err = windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return nil, fmt.Errorf("无法核对 wrapper 程序路径: %w", err)
	}
	image := windows.UTF16ToString(buf[:size])
	if owner != nil {
		if rec.InstanceUUID != id {
			return nil, errors.New("wrapper 实例标识不符")
		}
		if err = checkPipePath(path); err != nil {
			return nil, err
		}
		if err = owner.VerifyImage(image); err != nil {
			return nil, err
		}
		if err = owner.checkInstanceDirectory(dir, rec.WorkDir); err != nil {
			return nil, err
		}
	} else if strings.EqualFold(filepath.Base(image), "worker.exe") {
		// 未登记的旧目录不得借复制的 PID 记录接入另一个受管节点。
		versions := filepath.Dir(filepath.Dir(image))
		workers := filepath.Dir(filepath.Dir(versions))
		if strings.EqualFold(filepath.Base(versions), "versions") && strings.EqualFold(filepath.Base(workers), "workers") {
			if _, err = os.Lstat(filepath.Join(filepath.Dir(workers), "install.json")); !errors.Is(err, os.ErrNotExist) {
				return nil, errors.New("不允许从旧目录接入受管 wrapper")
			}
		}
	}
	unchanged := func() bool {
		current, e := file.ReadRecord()
		return e == nil && current.WrapperPID == rec.WrapperPID && current.InstanceUUID == rec.InstanceUUID && current.Generation == rec.Generation && current.WorkDir == rec.WorkDir && current.SocketAddr == rec.SocketAddr
	}
	if !unchanged() {
		return nil, errors.New("实例 PID 记录已变化，拒绝连接")
	}
	conn, err := Dial(addr)
	if err != nil {
		return nil, err
	}
	pipe, ok := conn.(interface{ Fd() uintptr })
	var pid uint32
	if !ok || windows.GetNamedPipeServerProcessId(windows.Handle(pipe.Fd()), &pid) != nil || int(pid) != rec.WrapperPID || !unchanged() {
		_ = conn.Close()
		return nil, errors.New("命名管道服务端 PID 与实例记录不符")
	}
	return conn, nil
}
