//go:build windows

package localipc

import (
	"context"
	"net"
	"runtime"
	"strings"

	winio "github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func platformListen(address string) (net.Listener, error) {
	if !strings.HasPrefix(address, localPipePrefix) {
		return nil, permissionDenied()
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	// go-winio 禁止远程客户端。性能监视器用户组只可收发帧，不授予创建管道实例的 FILE_APPEND_DATA。
	sid := user.User.Sid.String()
	return winio.ListenPipe(address, &winio.PipeConfig{
		InputBufferSize: 4096, OutputBufferSize: 4096,
		SecurityDescriptor: "O:" + sid + "D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GA;;;" + sid + ")(A;;0x12008b;;;S-1-5-32-558)",
	})
}

func pipeHandle(conn net.Conn) (windows.Handle, error) {
	pipe, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return 0, permissionDenied()
	}
	return windows.Handle(pipe.Fd()), nil
}

func platformDial(ctx context.Context, address string) (net.Conn, int, error) {
	if !strings.HasPrefix(address, localPipePrefix) {
		return nil, 0, permissionDenied()
	}
	conn, err := winio.DialPipeAccessImpLevel(ctx, address, windows.GENERIC_READ|windows.FILE_WRITE_DATA, winio.PipeImpLevelIdentification)
	if err != nil {
		return nil, 0, err
	}
	pid, err := verifyPipeServer(conn)
	if err != nil {
		_ = conn.Close()
		return nil, 0, permissionDenied()
	}
	return conn, pid, nil
}

func verifyPipeServer(conn net.Conn) (int, error) {
	handle, err := pipeHandle(conn)
	if err != nil {
		return 0, err
	}
	var pid uint32
	if err = windows.GetNamedPipeServerProcessId(handle, &pid); err != nil || pid == 0 {
		return 0, permissionDenied()
	}
	// 普通查询者可能无权打开 SYSTEM 进程令牌，改由已连接的管道句柄核对内核对象所有者。
	sd, err := windows.GetSecurityInfo(handle, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return 0, err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return 0, err
	}
	self, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || (!owner.IsWellKnown(windows.WinLocalSystemSid) && !owner.Equals(self.User.Sid)) {
		return 0, permissionDenied()
	}
	return int(pid), nil
}

var impersonatePipeClient = windows.NewLazySystemDLL("advapi32.dll").NewProc("ImpersonateNamedPipeClient")

// 从最后读到的请求获取调用方的标识令牌，避免依据客户端自报身份或按可复用的 PID 查权限。
func pipeClientToken(handle windows.Handle) (windows.Token, error) {
	runtime.LockOSThread()
	if ok, _, err := impersonatePipeClient.Call(uintptr(handle)); ok == 0 {
		runtime.UnlockOSThread()
		return 0, err
	}
	var token windows.Token
	err := windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &token)
	if revertErr := windows.RevertToSelf(); revertErr != nil {
		// 保持锁定，连接协程退出时 Go 会销毁未恢复原身份的线程。
		if err == nil {
			_ = token.Close()
		}
		return 0, revertErr
	}
	runtime.UnlockOSThread()
	return token, err
}

func clientPermission(conn net.Conn) (Permission, error) {
	handle, err := pipeHandle(conn)
	if err != nil {
		return "", err
	}
	token, err := pipeClientToken(handle)
	if err != nil {
		return "", permissionDenied()
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", permissionDenied()
	}
	self, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", permissionDenied()
	}
	if user.User.Sid.IsWellKnown(windows.WinLocalSystemSid) || user.User.Sid.Equals(self.User.Sid) {
		return PermissionControl, nil
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return "", permissionDenied()
	}
	if admin, err := token.IsMember(admins); err == nil && admin {
		return PermissionControl, nil
	}
	readers, err := windows.CreateWellKnownSid(windows.WinBuiltinPerfMonitoringUsersSid)
	if err == nil {
		if reader, err := token.IsMember(readers); err == nil && reader {
			return PermissionRead, nil
		}
	}
	return "", permissionDenied()
}

func processStart(pid int) (uint64, error) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(handle)
	var start, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &start, &exit, &kernel, &user); err != nil {
		return 0, err
	}
	return uint64(start.HighDateTime)<<32 | uint64(start.LowDateTime), nil
}
