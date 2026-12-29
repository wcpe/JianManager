package gitops

import (
	"errors"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// Code 是可以展示给管理员的固定错误码，外部响应和底层异常均不进入该集合。
type Code string

// Error 使业务错误可通过标准错误链识别。
func (c Code) Error() string { return string(c) }

const (
	// ErrInvalidRequest 表示请求字段不符合约定。
	ErrInvalidRequest Code = "INVALID_REQUEST"
	// ErrSourceChanged 表示管理员提交的修订已过期。
	ErrSourceChanged Code = "SOURCE_CHANGED"
	// ErrSourceDisabled 表示无法同步已停用的绑定。
	ErrSourceDisabled Code = "SOURCE_DISABLED"
	// ErrNotFound 表示尚未绑定或通知未启用。
	ErrNotFound Code = "NOT_FOUND"
	// ErrReferenceUnavailable 表示指定的环境变量无法解析。
	ErrReferenceUnavailable Code = "REFERENCE_UNAVAILABLE"
	// ErrSignature 表示通知签名无效。
	ErrSignature Code = "UNAUTHORIZED"
	// ErrPayloadTooLarge 表示通知正文超过上限。
	ErrPayloadTooLarge Code = "PAYLOAD_TOO_LARGE"
	// ErrInternal 表示持久化等内部操作失败。
	ErrInternal Code = "INTERNAL_ERROR"
	// ErrTopologyInvalid 表示 GitOps 中的 Beacon 拓扑文件未通过声明式契约校验。
	ErrTopologyInvalid Code = "TOPOLOGY_INVALID"
	// ErrTopologyMissing 表示该发布清单没有拓扑声明。
	ErrTopologyMissing Code = "TOPOLOGY_MISSING"

	errUnavailable     Code = "GITHUB_UNAVAILABLE"
	errTimeout         Code = "GITHUB_TIMEOUT"
	errAuth            Code = "GITHUB_AUTH"
	errRateLimited     Code = "GITHUB_RATE_LIMITED"
	errNotFound        Code = "BRANCH_NOT_FOUND"
	errInvalidResponse Code = "GITHUB_INVALID_RESPONSE"
)

// ErrorCode 仅对外透出本包归类的错误，所有数据库错误统一处理。
func ErrorCode(err error) Code {
	var code Code
	if errors.As(err, &code) {
		return code
	}
	return ErrInternal
}

var (
	ownerPattern   = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,37}[A-Za-z0-9])?$`)
	repoPattern    = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	tokenPattern   = regexp.MustCompile(`^JM_GITOPS_TOKEN_[A-Z0-9_]+$`)
	webhookPattern = regexp.MustCompile(`^JM_GITOPS_WEBHOOK_[A-Z0-9_]+$`)
)

func validRepo(owner, repo string) bool {
	return ownerPattern.MatchString(owner) && repoPattern.MatchString(repo) && repo != "." && repo != ".."
}

// 分支允许多段名称，拒绝目录穿越、歧义引用及控制字符。上游 URL 会再按单个路径参数编码。
func validBranch(branch string) bool {
	if branch == "" || len(branch) > 255 || !utf8.ValidString(branch) || branch == "@" ||
		strings.HasPrefix(branch, "-") || strings.HasSuffix(branch, ".") || strings.Contains(branch, "..") ||
		strings.Contains(branch, "@{") || strings.ContainsAny(branch, `~^:?*[\`) {
		return false
	}
	for _, r := range branch {
		if r <= 32 || r == 127 {
			return false
		}
	}
	for segment := range strings.SplitSeq(branch, "/") {
		if segment == "" || strings.HasPrefix(segment, ".") || strings.HasSuffix(segment, ".lock") {
			return false
		}
	}
	return true
}

func validRef(name string, pattern *regexp.Regexp) bool {
	return name == "" || (len(name) <= 255 && pattern.MatchString(name))
}

func resolve(name string, pattern *regexp.Regexp) (string, error) {
	if name == "" {
		return "", nil
	}
	// 启动后也可能读到旧绑定，使用前必须再次核对用途。
	if !validRef(name, pattern) {
		return "", ErrInvalidRequest
	}
	v := os.Getenv(name)
	if strings.TrimSpace(v) == "" || strings.ContainsAny(v, "\r\n") {
		return "", ErrReferenceUnavailable
	}
	return v, nil
}

func validateBinding(b model.GitOpsBinding) error {
	if !validRepo(b.Owner, b.Repo) || !validBranch(b.Branch) || b.PollSeconds < 30 || b.PollSeconds > 3600 ||
		!validRef(b.TokenEnv, tokenPattern) || !validRef(b.WebhookEnv, webhookPattern) {
		return ErrInvalidRequest
	}
	// 密钥已撤销时仍允许立即停用。
	if b.Enabled {
		if _, err := resolve(b.TokenEnv, tokenPattern); err != nil {
			return err
		}
		if _, err := resolve(b.WebhookEnv, webhookPattern); err != nil {
			return err
		}
	}
	return nil
}
