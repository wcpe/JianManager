package gitops

import "github.com/wcpe/JianManager/internal/platform/gitopsconfig"

const (
	maxRemoteFileSize = gitopsconfig.MaxFileBytes
	maxRemoteFiles    = gitopsconfig.MaxFiles
	maxRemoteBytes    = gitopsconfig.MaxBytes
)

var remoteValueReference = gitopsconfig.ValueReference

// ValidRemotePath 与节点共用仓库基础规则，实例读取还会单独收窄目录范围。
func ValidRemotePath(name string) bool { return gitopsconfig.ValidPath(name) }

// ValidateRemoteText 保持工作区既有错误码，敏感正文不进入错误描述。
func ValidateRemoteText(content string) error {
	switch gitopsconfig.ValidateText(content) {
	case nil:
		return nil
	case gitopsconfig.ErrTooLarge:
		return ErrPayloadTooLarge
	case gitopsconfig.ErrSensitive:
		return ErrInvalidReference
	default:
		return ErrInvalidPath
	}
}
