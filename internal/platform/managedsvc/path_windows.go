package managedsvc

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

type scmPathTrust struct {
	admin, installer *windows.SID
	systemAdmins     []*windows.SID
}

var localGroupMembers = windows.NewLazySystemDLL("netapi32.dll").NewProc("NetLocalGroupGetMembers")

// LocalSystem 无法直接使用登记者的令牌。在本机按内置管理员组 SID 解析本地化组名，
// 只认可本次查询确认的直接成员，查询不完整时不放宽任何文件权限。
func localAdministrators() ([]*windows.SID, error) {
	group, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return nil, err
	}
	name, _, _, err := group.LookupAccount("")
	if err != nil {
		return nil, err
	}
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	if err := localGroupMembers.Find(); err != nil {
		return nil, err
	}
	// LOCALGROUP_MEMBERS_INFO_0 仅包含一个 PSID。释放系统缓冲区前要复制所有 SID。
	var buf *byte
	var read, total uint32
	const maxBytes = 1 << 20
	status, _, _ := localGroupMembers.Call(0, uintptr(unsafe.Pointer(ptr)), 0, uintptr(unsafe.Pointer(&buf)), maxBytes,
		uintptr(unsafe.Pointer(&read)), uintptr(unsafe.Pointer(&total)), 0)
	if buf != nil {
		defer windows.NetApiBufferFree(buf)
	}
	if status != 0 {
		return nil, syscall.Errno(status)
	}
	if read != total || buf == nil || uintptr(read) > maxBytes/unsafe.Sizeof(buf) {
		return nil, windows.ERROR_INVALID_DATA
	}
	admins := make([]*windows.SID, 0, read)
	for _, member := range unsafe.Slice((**windows.SID)(unsafe.Pointer(buf)), read) {
		if member == nil || !member.IsValid() {
			return nil, windows.ERROR_INVALID_DATA
		}
		copySID, err := member.Copy()
		if err != nil {
			return nil, err
		}
		admins = append(admins, copySID)
	}
	return admins, nil
}

func currentSCMTrust() scmPathTrust {
	// 系统卷及 Program Files 通常由 Windows Modules Installer 所有。
	installer, _, _, _ := windows.LookupSID("", `NT SERVICE\TrustedInstaller`)
	trust := scmPathTrust{installer: installer}
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return trust
	}
	if user.User.Sid.IsWellKnown(windows.WinLocalSystemSid) {
		trust.systemAdmins, _ = localAdministrators()
		return trust
	}
	if !token.IsElevated() {
		// 普通窗口只读查询时，允许同一管理员的拆分令牌。普通账户不能信任自己的可写目录。
		linked, err := token.GetLinkedToken()
		if err != nil {
			return trust
		}
		defer linked.Close()
		linkedUser, err := linked.GetTokenUser()
		if err != nil || !linked.IsElevated() || !linkedUser.User.Sid.Equals(user.User.Sid) {
			return trust
		}
	}
	trust.admin = user.User.Sid
	return trust
}

func (t scmPathTrust) trusted(sid *windows.SID) bool {
	if sid == nil {
		return false
	}
	if sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) ||
		t.admin != nil && sid.Equals(t.admin) || t.installer != nil && sid.Equals(t.installer) {
		return true
	}
	for _, member := range t.systemAdmins {
		if sid.Equals(member) {
			return true
		}
	}
	return false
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

// WindowsPathRejection 同一轮核验只读取一次管理员身份。空串表示权限可信。
func WindowsPathRejection() func(string, bool) string {
	trust := currentSCMTrust()
	return func(path string, ancestor bool) string {
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			return "acl-descriptor"
		}
		return trust.rejection(sd, ancestor)
	}
}

func botPathChecker() func(string, os.FileInfo, bool) bool {
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return func(string, os.FileInfo, bool) bool { return false }
	}
	reject := WindowsPathRejection()
	high := token.IsElevated() || user.User.Sid.IsWellKnown(windows.WinLocalSystemSid)
	return func(path string, info os.FileInfo, ancestor bool) bool {
		attrs, ok := info.Sys().(*syscall.Win32FileAttributeData)
		return ok && attrs.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 && (!high || reject(path, ancestor) == "")
	}
}

// PrivateInput also rejects read access by untrusted principals. POSIX mode
// bits cannot establish confidentiality on Windows.
func PrivateInput(path string, info os.FileInfo) bool {
	if !info.Mode().IsRegular() {
		return false
	}
	attr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	flags, err := windows.GetFileAttributes(attr)
	if err != nil || flags&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return false
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	trust := currentSCMTrust()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return false
	}
	allowed := func(sid *windows.SID) bool { return sid != nil && (sid.Equals(user.User.Sid) || trust.trusted(sid)) }
	owner, _, err := sd.Owner()
	if err != nil || !allowed(owner) {
		return false
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount == 0 {
		return false
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) != nil || ace == nil {
			return false
		}
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || !allowed((*windows.SID)(unsafe.Pointer(&ace.SidStart))) {
			return false
		}
	}
	return true
}
