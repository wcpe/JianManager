package register

import (
	"crypto/sha256"
	"encoding/hex"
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
	controlPlane = normalizeControlPlane(controlPlane)
	if controlPlane == "" {
		return Binding{}, errors.New("控制面地址为空")
	}
	b := Binding{ControlPlane: controlPlane, TLSEnabled: tlsConfig.Enabled, ServerName: strings.TrimSpace(tlsConfig.ServerName), BoundAt: time.Now().UTC()}
	if tlsConfig.Enabled && strings.TrimSpace(tlsConfig.CAFile) != "" {
		fingerprint, err := fileFingerprint(tlsConfig.CAFile)
		if err != nil {
			return Binding{}, fmt.Errorf("读取 TLS CA 文件失败: %w", err)
		}
		b.CAFingerprint = fingerprint
	}
	if _, err := tlsConfig.Dialer(); err != nil {
		return Binding{}, err
	}
	return b, nil
}

// ValidateCurrent 在 Worker 重启前核对当前配置与首次绑定材料，漂移时拒绝自动换绑。
func (b Binding) ValidateCurrent(controlPlane string, tlsConfig grpctransport.ClientTLS) error {
	if strings.TrimSpace(b.ControlPlane) == "" {
		return errors.New("本地面板绑定缺少控制面地址")
	}
	if normalizeControlPlane(controlPlane) != b.ControlPlane {
		return fmt.Errorf("控制面地址发生漂移: 已绑定 %s，当前为 %s", b.ControlPlane, normalizeControlPlane(controlPlane))
	}
	if b.TLSEnabled != tlsConfig.Enabled {
		return errors.New("控制面 TLS 模式发生漂移")
	}
	if strings.TrimSpace(b.ServerName) != strings.TrimSpace(tlsConfig.ServerName) {
		return errors.New("控制面 TLS server name 发生漂移")
	}
	if b.CAFingerprint != "" {
		if strings.TrimSpace(tlsConfig.CAFile) == "" {
			return errors.New("控制面 CA 文件已绑定但当前配置缺失")
		}
		fingerprint, err := fileFingerprint(tlsConfig.CAFile)
		if err != nil {
			return fmt.Errorf("读取当前 TLS CA 文件失败: %w", err)
		}
		if !strings.EqualFold(fingerprint, b.CAFingerprint) {
			return errors.New("控制面 TLS CA 指纹发生漂移")
		}
	}
	if _, err := tlsConfig.Dialer(); err != nil {
		return err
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

func fileFingerprint(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}
