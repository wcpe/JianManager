package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/wcpe/JianManager/internal/platform/logasset"
)

var packVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+-dev\+g[0-9a-f]+\.pack([0-9]{14})$`)
var validSum = regexp.MustCompile("^[a-f0-9]{64}$")

func latestPack(root string) (string, error) {
	entries, e := os.ReadDir(root)
	if e != nil {
		return "", e
	}
	var latest, name string
	var ambiguous bool
	for _, entry := range entries {
		match := packVersion.FindStringSubmatch(entry.Name())
		if match == nil || !entry.IsDir() {
			continue
		}
		if match[1] == latest {
			ambiguous = true
		}
		if match[1] > latest {
			latest, name, ambiguous = match[1], entry.Name(), false
		}
	}
	if ambiguous {
		return "", errors.New("存在同时生成的版本，请用 PACK_DIR 选择")
	}
	if name == "" {
		return "", errors.New("尚无便携构建，请先运行 task pack")
	}
	return filepath.Join(root, name), nil
}

func verifySelected(dir string) error {
	if dir == "" {
		var e error
		dir, e = latestPack(filepath.Join("dist", "portable"))
		if e != nil {
			return e
		}
	}
	return verifyPortable(dir, "")
}

func readRegular(dir, name string, limit int64) ([]byte, error) {
	path := filepath.Join(dir, name)
	info, e := os.Lstat(path)
	if e != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > limit {
		return nil, fmt.Errorf("文件缺失、类型或大小异常：%s", name)
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, info.Size()+1))
	if e != nil || int64(len(raw)) != info.Size() {
		return nil, fmt.Errorf("读取时文件变化：%s", name)
	}
	return raw, nil
}

func byteDigest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

// Verify data without starting an installer or unpacking paths from an archive.
func verifyPortable(dir, expectedVersion string) error {
	raw, e := readRegular(dir, "release.json", 1<<20)
	if e != nil {
		return e
	}
	var r portableRelease
	if json.Unmarshal(raw, &r) != nil || r.Format != 1 || r.Product != "JianManager" || !packVersion.MatchString(r.Version) || expectedVersion != "" && r.Version != expectedVersion || len(r.Installers) < 1 || len(r.Installers) > 2 {
		return errors.New("发行清单版本或目标数量无效")
	}
	sums := map[string]string{"release.json": byteDigest(raw)}
	for _, entry := range r.Installers {
		name := "jianmanager-" + r.Version + "-" + entry.OS + "-amd64" + executableSuffix(entry.OS)
		service, script := "systemd", "install-jm.sh"
		if entry.OS == "windows" {
			service, script = "SCM", "install-jm.ps1"
		}
		pkg, ok := logasset.Approved(entry.OS, entry.Arch)
		if !ok || entry.Arch != "amd64" || entry.File != name || entry.Service != service || sums[name] != "" || len(entry.Components) != 4 {
			return errors.New("发行清单平台、组件或文件名无效")
		}
		data, e := readRegular(dir, script, 1<<20)
		if e != nil {
			return e
		}
		sums[script] = byteDigest(data)
		image, e := readRegular(dir, name, 1<<30)
		if e != nil {
			return e
		}
		if int64(len(image)) != entry.Size || byteDigest(image) != entry.SHA {
			return fmt.Errorf("%s 安装器摘要或长度不符", entry.OS)
		}
		if e = checkTargetReader(bytes.NewReader(image), entry.OS, "jmctl"); e != nil {
			return fmt.Errorf("%s 程序平台或身份错误", entry.OS)
		}
		sums[name] = entry.SHA
		if e = verifyArchiveContents(image, r.Version, entry, pkg); e != nil {
			return fmt.Errorf("%s 内嵌制品核验失败：%w", entry.OS, e)
		}
	}
	lines, e := readRegular(dir, "checksums.txt", 1<<20)
	if e != nil {
		return e
	}
	for _, line := range strings.Split(strings.TrimSuffix(string(lines), "\n"), "\n") {
		sum, name, ok := strings.Cut(strings.TrimSuffix(line, "\r"), "  ")
		if !ok || !validSum.MatchString(sum) || sums[name] != sum {
			return errors.New("checksums.txt 摘要不符、条目重复或含未知文件")
		}
		delete(sums, name)
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		return e
	}
	if len(sums) != 0 || len(entries) != 2+2*len(r.Installers) {
		return errors.New("发行目录文件与校验清单不完全匹配")
	}
	for _, entry := range r.Installers {
		fmt.Printf("已核验 %s/%s · %s · 控制面、Worker、jmctl、VictoriaLogs 和引导脚本\n", entry.OS, entry.Arch, r.Version)
	}
	return nil
}

// The go:embed ZIP has six entries and no comment. Locate its central
// directory using the EOCD lengths; embedded worker and log data can themselves contain ZIPs.
func findPayload(image []byte, prefix string) (*zip.Reader, error) {
	for pos, tries := 0, 0; tries < 64; tries++ {
		offset := bytes.Index(image[pos:], []byte("PK\x05\x06"))
		if offset < 0 {
			break
		}
		end := pos + offset
		pos = end + 4
		if len(image)-end < 22 {
			break
		}
		footer := image[end : end+22]
		if binary.LittleEndian.Uint16(footer[10:]) != 6 || binary.LittleEndian.Uint16(footer[20:]) != 0 {
			continue
		}
		start := int64(end) - int64(binary.LittleEndian.Uint32(footer[12:])) - int64(binary.LittleEndian.Uint32(footer[16:]))
		if start < 0 || !bytes.HasPrefix(image[start:], []byte("PK\x03\x04")) {
			continue
		}
		payload := image[start : end+22]
		reader, e := zip.NewReader(bytes.NewReader(payload), int64(len(payload)))
		if e == nil && len(reader.File) == 6 && reader.File[0].Name == prefix {
			return reader, nil
		}
	}
	return nil, errors.New("未找到当前平台的离线 ZIP")
}

func verifyArchiveContents(image []byte, version string, entry installer, pkg logasset.Package) error {
	prefix := "jmctl-full-" + entry.OS + "-amd64/"
	ext := executableSuffix(entry.OS)
	z, e := findPayload(image, prefix+"jmctl"+ext)
	if e != nil {
		return e
	}
	for i, role := range []string{"jmctl", "control-plane", "worker"} {
		file, a := z.File[i], entry.Components[i]
		if a.Role != role || a.Version != version || a.OS != entry.OS || a.Arch != entry.Arch || a.File != role+ext || file.Name != prefix+a.File || !file.Mode().IsRegular() || a.Size < 1 || a.Size > 1<<30 || file.UncompressedSize64 != uint64(a.Size) {
			return fmt.Errorf("%s 角色或版本无效", role)
		}
		in, err := file.Open()
		if err != nil {
			return err
		}
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(in, a.Size+1))
		in.Close()
		if err != nil || n != a.Size || fmt.Sprintf("%x", h.Sum(nil)) != a.SHA256 {
			return fmt.Errorf("%s 内嵌摘要不符", role)
		}
	}
	for i, name := range []string{"manifest.json", "checksums.txt", "README.txt"} {
		file := z.File[3+i]
		if file.Name != prefix+name || !file.Mode().IsRegular() || file.UncompressedSize64 > 1<<20 {
			return errors.New("离线包附加文件无效")
		}
	}
	in, e := z.File[3].Open()
	if e != nil {
		return e
	}
	raw, e := io.ReadAll(io.LimitReader(in, 1<<20))
	in.Close()
	var m manifest
	if e != nil || json.Unmarshal(raw, &m) != nil || m.FormatVersion != 1 || m.Version != version || m.OS != entry.OS || m.Arch != entry.Arch || !slices.Equal(m.Artifacts, entry.Components[:3]) {
		return errors.New("内外制品清单不一致")
	}
	logs := entry.Components[3]
	if logs.Role != "victoria-logs" || logs.OS != entry.OS || logs.Arch != entry.Arch || logs.File != pkg.FileName || logs.Version != logasset.Tag || logs.SHA256 != pkg.PackageSHA256 || logs.Size < 1 || logs.Size > 128<<20 {
		return errors.New("日志组件清单与批准版本不符")
	}
	magic := []byte{0x1f, 0x8b, 8}
	if entry.OS == "windows" {
		magic = []byte("PK\x03\x04")
	}
	for pos, tries := 0, 0; tries < 64; tries++ {
		index := bytes.Index(image[pos:], magic)
		if index < 0 {
			break
		}
		start := pos + index
		end := start + int(logs.Size)
		if end > len(image) {
			break
		}
		if byteDigest(image[start:end]) == logs.SHA256 {
			return nil
		}
		pos = start + len(magic)
	}
	return errors.New("未找到通过核验的日志安装归档")
}
