package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const jmctlManifestFile = "install.json"

// jmctlManifest 描述一个由 jmctl 创建的本机部署。清单只包含定位和完整性信息，不保存凭据。
type jmctlManifest struct {
	ImportedFrom   string                   `json:"importedFrom,omitempty"`
	SchemaVersion  int                      `json:"schemaVersion"`
	DeploymentID   string                   `json:"deploymentId"`
	Alias          string                   `json:"alias,omitempty"`
	InstallRoot    string                   `json:"installRoot"`
	ServiceScope   string                   `json:"serviceScope,omitempty"`
	Owner          string                   `json:"owner,omitempty"`
	Components     []jmctlManifestComponent `json:"components"`
	Revision       int64                    `json:"revision"`
	LastOperation  *jmctlManifestOperation  `json:"lastOperation,omitempty"`
	PendingUpgrade *upgradePending          `json:"pendingUpgrade,omitempty"`
	PendingInstall *pendingInstall          `json:"pendingInstall,omitempty"`

	// 只记已核验的 Worker 版本相对路径及摘要，供存活的 Windows wrapper 验明归属。
	RetainedWorkerImages map[string]string `json:"retainedWorkerImages,omitempty"`
}

// jmctlManifestComponent 是组件安装事实。ProgramPath、ConfigPath 和 DataPath 必须是相对安装根的路径。
type jmctlManifestComponent struct {
	ServiceScope           string           `json:"serviceScope,omitempty"`
	Role                   string           `json:"role"`
	NodeName               string           `json:"nodeName,omitempty"`
	ServiceName            string           `json:"serviceName,omitempty"`
	Managed                bool             `json:"managed"`
	ProgramPath            string           `json:"programPath"`
	SourceType             string           `json:"sourceType,omitempty"`
	Version                string           `json:"version,omitempty"`
	SHA256                 string           `json:"sha256,omitempty"`
	EmergencySHA256        string           `json:"emergencySha256,omitempty"`
	PreviousVersion        *upgradeRevision `json:"previousVersion,omitempty"`
	ConfigPath             string           `json:"configPath,omitempty"`
	DataPath               string           `json:"dataPath,omitempty"`
	AutoStart              bool             `json:"autoStart"`
	DisableAutostart       bool             `json:"disableAutostart,omitempty"`
	Running                bool             `json:"running,omitempty"`
	InstallPhase           string           `json:"installPhase,omitempty"`
	ControlPlaneAddress    string           `json:"controlPlaneAddress,omitempty"`
	GRPCBind               string           `json:"grpcBind,omitempty"`
	TLSMode                string           `json:"tlsMode,omitempty"`
	TLSServerName          string           `json:"tlsServerName,omitempty"`
	TLSMaterialFingerprint string           `json:"tlsMaterialFingerprint,omitempty"`
}

// jmctlManifestOperation 保存中断续办所需的非秘密状态。
type jmctlManifestOperation struct {
	AffectedWorker string              `json:"affectedWorker,omitempty"`
	DaemonGaps     []daemonTakeoverGap `json:"daemonGaps,omitempty"`
	ID             string              `json:"id"`
	Kind           string              `json:"kind"`
	Phase          string              `json:"phase"`
	Version        string              `json:"version,omitempty"`
	SourceType     string              `json:"sourceType,omitempty"`
	StartedAt      time.Time           `json:"startedAt"`
	UpdatedAt      time.Time           `json:"updatedAt"`
}

// 已补偿或未执行的升级也属于终态。仍有检查点时，以待办记录为准。
func (m *jmctlManifest) hasPendingOperation() bool {
	if m.PendingUpgrade != nil || m.PendingInstall != nil {
		return true
	}
	if m.LastOperation == nil {
		return false
	}
	switch m.LastOperation.Phase {
	case "complete", "cancelled", "recovered":
		return false
	case "partial":
		return m.LastOperation.Kind != "upgrade" && m.LastOperation.Kind != "rollback"
	default:
		return true
	}
}

var (
	errJmctlManifestNotFound = errors.New("jmctl 安装清单不存在")
	errJmctlManifestUnsafe   = errors.New("jmctl 安装清单路径不安全")
)

func jmctlManifestPath(root string) string { return filepath.Join(root, jmctlManifestFile) }

// loadJmctlManifest 读取并校验安装清单。它不会创建或修复文件。
func loadJmctlManifest(root string) (*jmctlManifest, error) {
	root, err := filepath.Abs(strings.TrimSpace(root))
	if err != nil || root == "." || root == string(filepath.Separator) {
		return nil, fmt.Errorf("解析安装根失败: %w", err)
	}
	path := jmctlManifestPath(root)
	if err := rejectInstallLinks(path); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errJmctlManifestNotFound
		}
		return nil, fmt.Errorf("读取安装清单失败: %w", err)
	}
	var manifest jmctlManifest
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&manifest); err != nil {
		return nil, fmt.Errorf("解析安装清单失败: %w", err)
	}
	if dec.Decode(new(any)) != io.EOF {
		return nil, errors.New("安装清单包含多余内容")
	}
	if err := validateJmctlManifest(root, &manifest); err != nil {
		return nil, err
	}
	return &manifest, nil
}

func validateJmctlManifest(root string, manifest *jmctlManifest) error {
	if manifest == nil || manifest.SchemaVersion != 1 || strings.TrimSpace(manifest.DeploymentID) == "" {
		return fmt.Errorf("安装清单缺少有效 schemaVersion 或 deploymentId")
	}
	if !filepath.IsAbs(manifest.InstallRoot) {
		return errors.New("安装清单缺少绝对安装根")
	}
	if manifest.InstallRoot != "" {
		declared, err := filepath.Abs(manifest.InstallRoot)
		if err != nil || !sameJmctlPath(declared, root) {
			return fmt.Errorf("安装清单 installRoot 与实际目录不一致")
		}
	}
	if !validPlatformServiceScope(runtime.GOOS, manifest.ServiceScope) {
		return errors.New("安装清单服务范围无效")
	}
	seen := map[string]bool{}
	for i := range manifest.Components {
		c := &manifest.Components[i]
		if c.Managed && (!validPlatformServiceScope(runtime.GOOS, c.ServiceScope) ||
			(c.ServiceScope == "user") != (manifest.ServiceScope == "user")) {
			return fmt.Errorf("安装清单组件 %s 服务范围与部署不一致", c.Role)
		}
		if strings.TrimSpace(c.Role) == "" || strings.TrimSpace(c.ProgramPath) == "" {
			return fmt.Errorf("安装清单组件 %d 缺少 role 或 programPath", i)
		}
		abs, err := jmctlSafePath(root, c.ProgramPath)
		if err != nil || abs == root {
			return fmt.Errorf("安装清单组件 %s 的 programPath 不安全", c.Role)
		}
		key := strings.ToLower(c.Role + "\x00" + c.NodeName)
		if seen[key] {
			return fmt.Errorf("安装清单存在重复组件 %s/%s", c.Role, c.NodeName)
		}
		seen[key] = true
		for _, rel := range []string{c.ConfigPath, c.DataPath} {
			if rel != "" {
				if _, err := jmctlSafePath(root, rel); err != nil {
					return fmt.Errorf("安装清单组件 %s 的路径不安全", c.Role)
				}
			}
		}
		if c.SHA256 != "" && (len(c.SHA256) != sha256.Size*2 || !isLowerHex(c.SHA256)) {
			return fmt.Errorf("安装清单组件 %s 的 sha256 无效", c.Role)
		}
	}
	return nil
}

func sameJmctlPath(a, b string) bool {
	aa, errA := filepath.Abs(a)
	bb, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(aa), filepath.Clean(bb))
	}
	return filepath.Clean(aa) == filepath.Clean(bb)
}

func jmctlSafePath(root, rel string) (string, error) {
	if strings.TrimSpace(rel) == "" || filepath.IsAbs(rel) {
		return "", errJmctlManifestUnsafe
	}
	clean := filepath.Clean(rel)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errJmctlManifestUnsafe
	}
	abs, err := filepath.Abs(filepath.Join(root, clean))
	if err != nil || !pathWithinJmctlRoot(root, abs) {
		return "", errJmctlManifestUnsafe
	}
	if err := rejectInstallLinks(abs); err != nil {
		return "", err
	}
	return abs, nil
}

func pathWithinJmctlRoot(root, child string) bool {
	r, errR := filepath.Abs(root)
	c, errC := filepath.Abs(child)
	if errR != nil || errC != nil {
		return false
	}
	rel, err := filepath.Rel(r, c)
	return err == nil && filepath.IsLocal(rel)
}

func isLowerHex(s string) bool {
	if s == "" || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// writeJmctlManifest 写入清单，采用同目录临时文件和原子替换。
func writeJmctlManifest(root string, manifest *jmctlManifest) error {
	return writeManifestFile(root, manifest, false)
}

func writeManifestFile(root string, manifest *jmctlManifest, firstInstall bool) error {
	if manifest == nil {
		return errors.New("安装清单为空")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	if manifest.InstallRoot == "" {
		manifest.InstallRoot = abs
	}
	if err := validateJmctlManifest(abs, manifest); err != nil {
		return err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return fmt.Errorf("创建安装根失败: %w", err)
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("编码安装清单失败: %w", err)
	}
	data = append(data, '\n')
	pattern := ".install.json-*"
	if firstInstall {
		if manifest.PendingInstall == nil {
			return errors.New("首次安装缺少待办记录")
		}
		pattern = initialInstallPrefix(manifest.PendingInstall.Plan) + "*"
	}
	tmp, err := os.CreateTemp(abs, pattern)
	if err != nil {
		return fmt.Errorf("创建安装清单临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err = tmp.Chmod(0o600); err == nil {
		_, err = tmp.Write(data)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("写入安装清单失败: %w", err)
	}
	if manifest.LastOperation != nil && manifest.LastOperation.Kind == "install" {
		err = publishInstallPath(tmpName, jmctlManifestPath(abs), !firstInstall)
	} else {
		err = os.Rename(tmpName, jmctlManifestPath(abs))
	}
	if err != nil {
		return fmt.Errorf("替换安装清单失败: %w", err)
	}
	return nil
}

func sha256File(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", n, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
