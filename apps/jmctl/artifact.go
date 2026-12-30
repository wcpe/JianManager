package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// ArtifactEntry describes one verified release file in a local manifest.
type ArtifactEntry struct {
	Role    string `json:"role"`
	Version string `json:"version"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	File    string `json:"file"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size,omitempty"`
}

// ArtifactManifest is the local, content-addressed input used by offline install.
type ArtifactManifest struct {
	FormatVersion int             `json:"formatVersion"`
	Version       string          `json:"version"`
	OS            string          `json:"os,omitempty"`
	Arch          string          `json:"arch,omitempty"`
	Artifacts     []ArtifactEntry `json:"artifacts"`
}

// 校验输入原文，不能先 Clean 掉 ".." 或把 Windows 设备、数据流解释成文件。
var installVersionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+_-]{0,127}$`)

func validInstallVersion(version string) bool {
	return installVersionPattern.MatchString(version) && !strings.Contains(version, "..") && !strings.HasSuffix(version, ".") && !installDeviceName(version)
}

func installDeviceName(name string) bool {
	base, _, _ := strings.Cut(strings.ToLower(name), ".")
	switch base {
	case "con", "prn", "aux", "nul", "conin$", "conout$":
		return true
	}
	return len(base) == 4 && (strings.HasPrefix(base, "com") || strings.HasPrefix(base, "lpt")) && base[3] >= '1' && base[3] <= '9'
}

func validArtifactFile(name string) bool {
	if name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00\r\n\t") || strings.EqualFold(name, "manifest.json") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.TrimSpace(part) != part || strings.HasSuffix(part, ".") || installDeviceName(part) {
			return false
		}
	}
	return true
}

// rejectInstallLinks 拒绝任一层链接或 Windows 重分析点，包括末端悬空链接。尚未创建的子路径允许通过。
func rejectInstallLinks(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("需要绝对路径: %s", path)
	}
	path = filepath.Clean(path)
	if parent := filepath.Dir(path); parent != path {
		if err := rejectInstallLinks(parent); err != nil {
			return err
		}
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("检查路径失败: %w", err)
	}
	if isInstallLink(info) {
		return fmt.Errorf("拒绝链接路径: %s", path)
	}
	return nil
}

// LoadArtifactManifest reads manifest.json from a trusted local source directory.
// It never downloads or falls back to a network source.
func LoadArtifactManifest(source string) (ArtifactManifest, error) {
	source, err := filepath.Abs(strings.TrimSpace(source))
	if err != nil {
		return ArtifactManifest{}, fmt.Errorf("解析制品目录失败: %w", err)
	}
	manifestPath := filepath.Join(source, "manifest.json")
	if err := rejectInstallLinks(manifestPath); err != nil {
		return ArtifactManifest{}, err
	}
	info, err := os.Stat(source)
	if err != nil {
		return ArtifactManifest{}, fmt.Errorf("制品目录不可读: %w", err)
	}
	if !info.IsDir() {
		return ArtifactManifest{}, fmt.Errorf("制品来源不是目录: %s", source)
	}
	info, err = os.Lstat(manifestPath)
	if err != nil {
		return ArtifactManifest{}, fmt.Errorf("读取 manifest.json 失败: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() > 4<<20 {
		return ArtifactManifest{}, errors.New("manifest.json 非普通文件或超过 4 MiB")
	}
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return ArtifactManifest{}, fmt.Errorf("读取 manifest.json 失败: %w", err)
	}
	var manifest ArtifactManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return ArtifactManifest{}, fmt.Errorf("解析 manifest.json 失败: %w", err)
	}
	if manifest.FormatVersion != 1 || !validInstallVersion(manifest.Version) || len(manifest.Artifacts) == 0 {
		return ArtifactManifest{}, errors.New("manifest 格式、版本或制品列表无效")
	}
	seen := make(map[string]struct{}, len(manifest.Artifacts))
	paths := make(map[string]bool, len(manifest.Artifacts))
	for i := range manifest.Artifacts {
		entry := &manifest.Artifacts[i]
		entry.Role = strings.ToLower(strings.TrimSpace(entry.Role))
		entry.OS = strings.ToLower(strings.TrimSpace(entry.OS))
		entry.Arch = strings.ToLower(strings.TrimSpace(entry.Arch))
		if entry.OS == "" {
			entry.OS = manifest.OS
		}
		if entry.Arch == "" {
			entry.Arch = manifest.Arch
		}
		if entry.Version == "" {
			entry.Version = manifest.Version
		}
		if entry.Version != manifest.Version || entry.Size < 0 ||
			(manifest.OS != "" && entry.OS != manifest.OS) || (manifest.Arch != "" && entry.Arch != manifest.Arch) {
			return ArtifactManifest{}, fmt.Errorf("manifest 第 %d 项版本、平台或大小无效", i+1)
		}
		entry.SHA256 = strings.ToLower(strings.TrimSpace(entry.SHA256))
		if entry.Role == "" || !validArtifactFile(entry.File) {
			return ArtifactManifest{}, fmt.Errorf("manifest 第 %d 项路径或角色无效", i+1)
		}
		if len(entry.SHA256) != sha256.Size*2 {
			return ArtifactManifest{}, fmt.Errorf("manifest 第 %d 项 SHA-256 无效", i+1)
		}
		if _, err := hex.DecodeString(entry.SHA256); err != nil {
			return ArtifactManifest{}, fmt.Errorf("manifest 第 %d 项 SHA-256 无效: %w", i+1, err)
		}
		key := entry.Role + "\x00" + entry.OS + "\x00" + entry.Arch
		if _, ok := seen[key]; ok {
			return ArtifactManifest{}, fmt.Errorf("manifest 存在重复制品: %s", entry.Role)
		}
		seen[key] = struct{}{}
		name := strings.ToLower(entry.File)
		if paths[name] {
			return ArtifactManifest{}, fmt.Errorf("manifest 中多个组件引用同一制品: %s", entry.File)
		}
		paths[name] = true
	}
	return manifest, nil
}

// SelectArtifact chooses a role for the requested target platform.
func (m ArtifactManifest) SelectArtifact(role, goos, goarch string) (ArtifactEntry, error) {
	role = strings.ToLower(strings.TrimSpace(role))
	goos = strings.ToLower(strings.TrimSpace(goos))
	goarch = strings.ToLower(strings.TrimSpace(goarch))
	var selected *ArtifactEntry
	for _, entry := range m.Artifacts {
		if entry.Role != role {
			continue
		}
		if entry.OS != "" && strings.ToLower(entry.OS) != goos {
			continue
		}
		if entry.Arch != "" && strings.ToLower(entry.Arch) != goarch {
			continue
		}
		if entry.Version != "" && entry.Version != m.Version {
			return ArtifactEntry{}, fmt.Errorf("制品 %s 版本与 manifest 不一致", role)
		}
		if selected != nil {
			return ArtifactEntry{}, fmt.Errorf("manifest 存在多份可匹配的 %s 制品", role)
		}
		selected = &entry
	}
	if selected != nil {
		return *selected, nil
	}
	return ArtifactEntry{}, fmt.Errorf("manifest 缺少 %s/%s/%s 制品", role, goos, goarch)
}

// VerifyArtifact checks regular-file, optional size, and SHA-256 before install.
func VerifyArtifact(source string, entry ArtifactEntry) (string, error) {
	source, err := filepath.Abs(source)
	if err != nil {
		return "", fmt.Errorf("解析制品目录失败: %w", err)
	}
	path := filepath.Join(source, filepath.FromSlash(entry.File))
	if !validArtifactFile(entry.File) || !pathWithin(source, path) {
		return "", errors.New("制品路径越界")
	}
	if err := rejectInstallLinks(path); err != nil {
		return "", err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("制品文件不存在: %s: %w", entry.File, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("制品不是普通文件: %s", entry.File)
	}
	if entry.Size > 0 && info.Size() != entry.Size {
		return "", fmt.Errorf("制品大小不匹配: %s", entry.File)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("打开制品失败: %w", err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("计算制品摘要失败: %w", err)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, entry.SHA256) {
		return "", fmt.Errorf("制品摘要不匹配: %s", entry.File)
	}
	return path, nil
}

func pathWithin(root, candidate string) bool {
	root, err1 := filepath.Abs(root)
	candidate, err2 := filepath.Abs(candidate)
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(root, candidate)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

func targetOSArch() (string, string) { return runtime.GOOS, runtime.GOARCH }
