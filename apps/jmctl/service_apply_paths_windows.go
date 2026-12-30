package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

type scmPathTrust struct {
	admin, installer *windows.SID
}

func currentSCMTrust() scmPathTrust {
	// 系统卷及 Program Files 通常由 Windows Modules Installer 所有。
	installer, _, _, _ := windows.LookupSID("", `NT SERVICE\TrustedInstaller`)
	trust := scmPathTrust{installer: installer}
	token := windows.GetCurrentProcessToken()
	if !token.IsElevated() {
		// 普通窗口只读查询时，允许同一管理员的拆分令牌。普通账户不能信任自己的可写目录。
		linked, err := token.GetLinkedToken()
		if err != nil {
			return trust
		}
		defer linked.Close()
		if !linked.IsElevated() {
			return trust
		}
		token = linked
	}
	if user, err := token.GetTokenUser(); err == nil {
		trust.admin = user.User.Sid
	}
	return trust
}

func (t scmPathTrust) trusted(sid *windows.SID) bool {
	return sid != nil && (sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) ||
		t.admin != nil && sid.Equals(t.admin) || t.installer != nil && sid.Equals(t.installer))
}

// 空串表示通过。仅输出拒绝阶段和权限位，不包含账号、SID 或安全描述符。
func (t scmPathTrust) rejection(sd *windows.SECURITY_DESCRIPTOR, ancestor bool) string {
	if sd == nil {
		return "acl-descriptor"
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return "acl-owner-read"
	}
	if !t.trusted(owner) {
		if t.installer == nil {
			return "acl-owner-lookup"
		}
		return "acl-owner"
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return "acl-dacl"
	}
	// 卷根允许其他用户新建无关子目录，但不允许替换现存目录、删除子项或改动权限。
	const deleteChild = 0x40
	mask := windows.ACCESS_MASK(windows.GENERIC_ALL | windows.GENERIC_WRITE | windows.DELETE | windows.WRITE_DAC |
		windows.WRITE_OWNER | windows.FILE_WRITE_EA | windows.FILE_WRITE_ATTRIBUTES | deleteChild)
	if !ancestor {
		mask |= windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) != nil || ace == nil {
			return "acl-ace"
		}
		inheritOnly := ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE || ancestor && inheritOnly {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return fmt.Sprintf("acl-ace-type-0x%02x", ace.Header.AceType)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if ace.Mask&mask != 0 && !t.trusted(sid) && !(inheritOnly && sid.IsWellKnown(windows.WinCreatorOwnerSid)) {
			return fmt.Sprintf("acl-writer-0x%08x", uint32(ace.Mask))
		}
	}
	return ""
}

// LocalSystem 会在重启后自行加载已登记的文件。先从卷根逐级核验，再核对所有实际启动输入。
func validateServicePathPolicy(plan ServiceRegistrationPlan, repair bool) error {
	if plan.Platform != "windows" {
		return nil
	}
	trust := currentSCMTrust()
	return checkSCMPaths(plan, repair, func(path string, ancestor bool) string {
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			return "acl-descriptor"
		}
		return trust.rejection(sd, ancestor)
	})
}

func checkSCMPaths(plan ServiceRegistrationPlan, repair bool, rejection func(string, bool) string) error {
	root := plan.InstallRoot
	if !filepath.IsAbs(root) || len(filepath.VolumeName(root)) != 2 || len(plan.Arguments) != 1 {
		return ErrServiceNotManaged
	}
	checked := map[string]bool{}
	var inspect func(string, os.FileMode, bool) error
	inspect = func(path string, kind os.FileMode, optional bool) error {
		if checked[path] && kind == os.ModeDir {
			return nil
		}
		if parent := filepath.Dir(path); parent != path {
			if err := inspect(parent, os.ModeDir, optional); err != nil {
				return err
			}
		}
		info, err := os.Lstat(path)
		if optional && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if isInstallLink(info) || info.Mode().Type() != kind {
			return fmt.Errorf("%w: 服务路径类型异常或包含链接: %s", ErrServicePermission, path)
		}
		if reason := rejection(path, !pathWithinJmctlRoot(root, path)); reason != "" {
			return fmt.Errorf("%w: [%s] Windows 系统服务路径的所有者或写权限不可信，请由管理员在受保护目录安装: %s", ErrServicePermission, reason, path)
		}
		if kind == os.ModeDir {
			checked[path] = true
		}
		return nil
	}
	if err := inspect(root, os.ModeDir, false); err != nil {
		return err
	}
	check := func(path string, kind os.FileMode, optional bool) error {
		if !filepath.IsAbs(path) || !pathWithinJmctlRoot(root, path) {
			return ErrServiceNotManaged
		}
		return inspect(path, kind, optional)
	}
	for _, path := range []string{jmctlManifestPath(root), plan.Arguments[0]} {
		if err := check(path, 0, false); err != nil {
			return err
		}
	}
	if err := check(filepath.Dir(plan.ProgramPath), os.ModeDir, false); err != nil {
		return err
	}
	if err := check(plan.ProgramPath, 0, repair); err != nil {
		return err
	}
	files := []string{filepath.Join(root, "services", plan.ServiceName+".json")}
	if plan.Role == "worker" {
		files = append(files, filepath.Join(filepath.Dir(plan.ProgramPath), "bin", "jmctl.exe"), filepath.Join(plan.WorkingDirectory, "bin", "mcbot.exe"))
	}
	for _, path := range files {
		if err := check(path, 0, true); err != nil {
			return err
		}
	}
	for _, env := range plan.Environment {
		if dir, ok := strings.CutPrefix(env, "JIANMANAGER_DATA_DIR="); ok {
			return check(filepath.Join(dir, "etc"), os.ModeDir, false)
		}
	}
	return ErrServiceNotManaged
}
