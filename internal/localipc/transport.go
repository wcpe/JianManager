package localipc

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"runtime"
	"strings"

	"time"

	"github.com/google/uuid"
)

const (
	ProtocolVersion       = 1
	MaxFrameSize          = 1 << 20
	DefaultDialTimeout    = 2 * time.Second
	DefaultRequestTimeout = 10 * time.Second
)

type Role string

const (
	RoleControlPlane Role = "control-plane"
	RoleWorker       Role = "worker"
)

type Permission string

const (
	PermissionRead    Permission = "read"
	PermissionControl Permission = "control"
	PermissionAdmin   Permission = "admin"
)

type ErrorCode string

const (
	ErrorUnsupportedVersion ErrorCode = "UNSUPPORTED_VERSION"
	ErrorPermissionDenied   ErrorCode = "PERMISSION_DENIED"
	ErrorTargetMismatch     ErrorCode = "TARGET_MISMATCH"
	ErrorGenerationMismatch ErrorCode = "GENERATION_MISMATCH"
	ErrorUnavailable        ErrorCode = "UNAVAILABLE"
	ErrorInvalidRequest     ErrorCode = "INVALID_REQUEST"
	ErrorInternal           ErrorCode = "INTERNAL"
)

type ProtocolError struct {
	Code               ErrorCode `json:"code"`
	Message            string    `json:"message"`
	ExpectedVersion    int       `json:"expectedVersion,omitempty"`
	ActualVersion      int       `json:"actualVersion,omitempty"`
	ExpectedGeneration uint64    `json:"expectedGeneration,omitempty"`
	ActualGeneration   uint64    `json:"actualGeneration,omitempty"`
}

func (e *ProtocolError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message == "" {
		return string(e.Code)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func IsCode(err error, code ErrorCode) bool {
	var pe *ProtocolError
	return errors.As(err, &pe) && pe.Code == code
}

type Identity struct {
	DeploymentID    string
	Role            Role
	NodeID          string
	Generation      uint64
	ProtocolVersion int
}

func (i Identity) version() int {
	if i.ProtocolVersion <= 0 {
		return ProtocolVersion
	}
	return i.ProtocolVersion
}

func (i Identity) Handshake(requestID string, permission Permission) Handshake {
	return Handshake{
		ProtocolVersion: i.version(),
		DeploymentID:    i.DeploymentID,
		Role:            i.Role,
		NodeID:          i.NodeID,
		RequestID:       requestID,
		Generation:      i.Generation,
		Permission:      permission,
	}
}

type Handshake struct {
	ProtocolVersion int        `json:"protocolVersion"`
	DeploymentID    string     `json:"deploymentId"`
	Role            Role       `json:"role"`
	NodeID          string     `json:"nodeId,omitempty"`
	RequestID       string     `json:"requestId"`
	Generation      uint64     `json:"generation"`
	Permission      Permission `json:"permission"`
}

type Expectation struct {
	Identity   Identity
	Permission Permission
}

func ValidateHandshake(got Handshake, want Expectation) error {
	expectedVersion := want.Identity.version()
	if got.ProtocolVersion != expectedVersion {
		return &ProtocolError{
			Code:            ErrorUnsupportedVersion,
			Message:         "本机管理通道协议版本不兼容",
			ExpectedVersion: expectedVersion,
			ActualVersion:   got.ProtocolVersion,
		}
	}
	if got.DeploymentID != want.Identity.DeploymentID ||
		got.Role != want.Identity.Role || got.NodeID != want.Identity.NodeID {
		return &ProtocolError{Code: ErrorTargetMismatch, Message: "本机管理通道目标与服务端不一致"}
	}
	if got.RequestID == "" {
		return &ProtocolError{Code: ErrorInvalidRequest, Message: "缺少 requestId"}
	}
	if got.Generation != want.Identity.Generation {
		return &ProtocolError{
			Code:               ErrorGenerationMismatch,
			Message:            "本机管理通道运行代次已变化",
			ExpectedGeneration: want.Identity.Generation,
			ActualGeneration:   got.Generation,
		}
	}
	if want.Permission != "" && !PermissionAllows(got.Permission, want.Permission) {
		return &ProtocolError{Code: ErrorPermissionDenied, Message: "调用方权限不足"}
	}
	return nil
}

func PermissionAllows(granted, required Permission) bool {
	rank := func(p Permission) int {
		switch p {
		case PermissionAdmin:
			return 3
		case PermissionControl:
			return 2
		case PermissionRead:
			return 1
		default:
			return 0
		}
	}
	return rank(required) > 0 && rank(granted) >= rank(required)
}

type Request struct {
	Handshake
	Action  string          `json:"action"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

type Response struct {
	Handshake
	OK      bool            `json:"ok"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Error   *ProtocolError  `json:"error,omitempty"`
}

func NewRequest(identity Identity, permission Permission, action string, payload any) (Request, error) {
	action = strings.TrimSpace(action)
	if action == "" {
		return Request{}, &ProtocolError{Code: ErrorInvalidRequest, Message: "缺少 action"}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return Request{}, fmt.Errorf("编码本机管理请求: %w", err)
	}
	return Request{Handshake: identity.Handshake(uuid.NewString(), permission), Action: action, Payload: raw}, nil
}

func EncodeFrame(w io.Writer, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("编码本机管理帧: %w", err)
	}
	if len(raw) == 0 || len(raw) > MaxFrameSize {
		return fmt.Errorf("本机管理帧大小无效: %d", len(raw))
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(raw)))
	if _, err := w.Write(header[:]); err != nil {
		return fmt.Errorf("写入本机管理帧长度: %w", err)
	}
	if _, err := w.Write(raw); err != nil {
		return fmt.Errorf("写入本机管理帧内容: %w", err)
	}
	return nil
}

func DecodeFrame(r io.Reader, dst any) error {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return fmt.Errorf("读取本机管理帧长度: %w", err)
	}
	size := binary.BigEndian.Uint32(header[:])
	if size == 0 || size > MaxFrameSize {
		return fmt.Errorf("本机管理帧大小无效: %d", size)
	}
	raw := make([]byte, size)
	if _, err := io.ReadFull(r, raw); err != nil {
		return fmt.Errorf("读取本机管理帧内容: %w", err)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("解析本机管理帧: %w", err)
	}
	return nil
}

const localPipePrefix = "\\\\.\\pipe\\"

func Endpoint(runDir, deploymentID string, role Role, nodeID string) string {
	parts := []string{"jianmanager", safePart(deploymentID), safePart(string(role))}
	if nodeID != "" {
		parts = append(parts, safePart(nodeID))
	}
	name := strings.Join(parts, "-")
	if runtime.GOOS == "windows" {
		return localPipePrefix + name
	}
	return filepath.Join(runDir, "ipc", name+".sock")
}

func safePart(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "default"
	}
	var b strings.Builder
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-_")
	if out == "" {
		return "default"
	}
	return out
}

func Listen(address string) (net.Listener, error) {
	if strings.TrimSpace(address) == "" {
		return nil, fmt.Errorf("本机管理端点地址为空")
	}
	return platformListen(address)
}

// 只有这两个查询可用于发现服务的当前代次。预检也必须绑定已核对的 Worker。
func discoversGeneration(action string) bool {
	return action == "status" || action == "health"
}

func actionPermission(role Role, action string) (Permission, error) {
	if discoversGeneration(action) && (role == RoleWorker || role == RoleControlPlane) {
		return PermissionRead, nil
	}
	if role == RoleWorker {
		switch action {
		case "preview_stop":
			return PermissionRead, nil
		case "prepare_stop", "cancel_stop", "commit_stop":
			return PermissionControl, nil
		}
	}
	return "", &ProtocolError{Code: ErrorInvalidRequest, Message: "此组件不支持该本机管理动作"}
}

const commitStopTimeout = 3 * time.Minute

func permissionDenied() error {
	return &ProtocolError{Code: ErrorPermissionDenied, Message: "本机管理通道身份或权限不符"}
}

func targetMismatch() error {
	return &ProtocolError{Code: ErrorTargetMismatch, Message: "本机管理服务进程与目标不一致"}
}
