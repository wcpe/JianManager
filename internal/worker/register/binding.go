package register

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/platform/grpctransport"
)

const bindingFileName = "node-binding.json"

// Binding 保存 Worker 首次连接的非秘密面板绑定材料。它不保存 node_secret 或任何会话令牌。
type Binding struct {
	ControlPlane  string    `json:"controlPlane"`
	TLSEnabled    bool      `json:"tlsEnabled"`
	ServerName    string    `json:"serverName,omitempty"`
	CAFingerprint string    `json:"caFingerprint,omitempty"`
	BoundAt       time.Time `json:"boundAt"`
}

func BindingPath(etcDir string) string { return filepath.Join(etcDir, bindingFileName) }

// NewBinding 从当前生效配置构造绑定材料，并在 TLS 启用时校验 CA 文件。
func NewBinding(controlPlane string, tlsConfig grpctransport.ClientTLS) (Binding, error) {
	dialer, err := tlsConfig.Dialer()
	if err != nil {
		return Binding{}, err
	}
	return BindingFromDialer(controlPlane, dialer)
}

// BindingFromDialer 使用实际连接的凭据快照，避免证书轮换时再次读取另一份 CA。
func BindingFromDialer(controlPlane string, dialer grpctransport.Dialer) (Binding, error) {
	controlPlane = normalizeControlPlane(controlPlane)
	if controlPlane == "" {
		return Binding{}, errors.New("控制面地址为空")
	}
	enabled, name, fingerprint := dialer.TLSIdentity()
	return Binding{ControlPlane: controlPlane, TLSEnabled: enabled, ServerName: name, CAFingerprint: fingerprint, BoundAt: time.Now().UTC()}, nil
}

// ValidateCurrent 在 Worker 重启前核对当前配置与首次绑定材料，漂移时拒绝自动换绑。
func (b Binding) ValidateCurrent(controlPlane string, tlsConfig grpctransport.ClientTLS) error {
	dialer, err := tlsConfig.Dialer()
	if err != nil {
		return err
	}
	return b.ValidateDialer(controlPlane, dialer)
}

// ValidateDialer 首注册与重连使用同一份 TLS 快照，系统根和显式 CA 之间也禁止自动切换。
func (b Binding) ValidateDialer(controlPlane string, dialer grpctransport.Dialer) error {
	enabled, name, fingerprint := dialer.TLSIdentity()
	if strings.TrimSpace(b.ControlPlane) == "" {
		return errors.New("本地面板绑定缺少控制面地址")
	}
	if normalizeControlPlane(controlPlane) != b.ControlPlane {
		return fmt.Errorf("控制面地址发生漂移: 已绑定 %s，当前为 %s", b.ControlPlane, normalizeControlPlane(controlPlane))
	}
	if b.TLSEnabled != enabled {
		return errors.New("控制面 TLS 模式发生漂移")
	}
	if strings.TrimSpace(b.ServerName) != name {
		return errors.New("控制面 TLS server name 发生漂移")
	}
	if !strings.EqualFold(fingerprint, b.CAFingerprint) {
		return errors.New("控制面 TLS CA 指纹发生漂移")
	}
	return nil
}

func LoadBinding(etcDir string) (*Binding, error) {
	data, err := os.ReadFile(BindingPath(etcDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取面板绑定文件失败: %w", err)
	}
	var binding Binding
	if err := json.Unmarshal(data, &binding); err != nil {
		return nil, fmt.Errorf("解析面板绑定文件失败: %w", err)
	}
	if strings.TrimSpace(binding.ControlPlane) == "" || binding.BoundAt.IsZero() {
		return nil, errors.New("面板绑定文件缺少控制面地址或绑定时间")
	}
	return &binding, nil
}

func SaveBinding(etcDir string, binding Binding) error {
	if strings.TrimSpace(binding.ControlPlane) == "" || binding.BoundAt.IsZero() {
		return errors.New("面板绑定材料不完整")
	}
	if err := os.MkdirAll(etcDir, 0o755); err != nil {
		return fmt.Errorf("创建绑定目录失败: %w", err)
	}
	data, err := json.MarshalIndent(binding, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化面板绑定失败: %w", err)
	}
	tmp := BindingPath(etcDir) + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("写入面板绑定失败: %w", err)
	}
	if err := os.Rename(tmp, BindingPath(etcDir)); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("提交面板绑定失败: %w", err)
	}
	return nil
}

func normalizeControlPlane(value string) string { return strings.ToLower(strings.TrimSpace(value)) }
