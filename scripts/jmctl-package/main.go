// Command jmctl-package creates both offline formats and the public release
// manifest from the same unmodified light jmctl, control-plane and worker files.
package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/wcpe/JianManager/internal/platform/logasset"
)

type artifact struct {
	Role    string `json:"role"`
	Version string `json:"version"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	File    string `json:"file"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
}

type manifest struct {
	FormatVersion int        `json:"formatVersion"`
	Version       string     `json:"version"`
	OS            string     `json:"os,omitempty"`
	Arch          string     `json:"arch,omitempty"`
	Artifacts     []artifact `json:"artifacts"`
}

func main() {
	verify := flag.Bool("verify", false, "离线校验便携发行目录")
	clean := flag.Bool("clean", false, "回收本地构建产物")
	binaries := flag.Bool("binaries", false, "构建两平台独立控制面与节点")
	portable := flag.Bool("portable", false, "从当前工作树构建便携安装器")
	dist := flag.String("dist", "dist", "已构建的发行目录")
	version := flag.String("version", "dev", "与二进制注入值相同的版本")
	target := flag.String("os", "all", "linux、windows、all 或 manifest（只汇总在线清单）")
	arch := flag.String("arch", "amd64", "目标架构")
	flag.Parse()
	var err error
	modes := 0
	for _, selected := range []bool{*verify, *clean, *binaries, *portable} {
		if selected {
			modes++
		}
	}
	switch {
	case modes > 1 || flag.NArg() != 0:
		err = errors.New("请选择一种构建或核验操作")
	case *verify:
		err = verifySelected(os.Getenv("JMCTL_VERIFY_DIR"))
	case *clean:
		err = cleanGenerated()
	case *binaries:
		err = buildFromSource("all", false)
	case *portable:
		err = newPortable(*target)
	default:
		err = generate(*dist, *version, *target, *arch)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func generate(dist, version, target, arch string) error {
	if arch != "amd64" || !regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9.+_-]*$").MatchString(version) {
		return fmt.Errorf("不支持的架构或版本: %s / %s", arch, version)
	}
	platforms := []string{"linux", "windows"}
	switch target {
	case "linux", "windows":
		platforms = []string{target}
	case "all", "manifest":
	default:
		return fmt.Errorf("不支持的目标: %s", target)
	}
	public := manifest{FormatVersion: 1, Version: version}
	for _, platform := range platforms {
		ext := ""
		if platform == "windows" {
			ext = ".exe"
		}
		local := manifest{FormatVersion: 1, Version: version, OS: platform, Arch: arch}
		for _, role := range []string{"jmctl", "control-plane", "worker"} {
			name := role + "-" + platform + "-" + arch + ext
			entry := artifact{Role: role, Version: version, OS: platform, Arch: arch, File: name}
			f, err := os.Open(filepath.Join(dist, name))
			if err != nil {
				return err
			}
			h := sha256.New()
			entry.Size, err = io.Copy(h, f)
			_ = f.Close()
			if err != nil {
				return err
			}
			if entry.Size == 0 || entry.Size > 1<<30 {
				return fmt.Errorf("发行制品大小异常: %s", name)
			}
			entry.SHA256 = fmt.Sprintf("%x", h.Sum(nil))
			public.Artifacts = append(public.Artifacts, entry)
			entry.File = role + ext
			local.Artifacts = append(local.Artifacts, entry)
		}
		if target != "manifest" {
			if err := packageOffline(dist, local, ext); err != nil {
				return err
			}
		}
	}
	if len(platforms) == 2 {
		data, err := json.MarshalIndent(public, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dist, "manifest.json"), data, 0o644)
	}
	return nil
}

func packageOffline(dist string, m manifest, ext string) error {
	temp, err := os.MkdirTemp(dist, ".jmctl-package-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)

	base := "jmctl-full-" + m.OS + "-" + m.Arch
	archive := base + ".zip"
	if err := writeArchive(filepath.Join(temp, archive), dist, m, ext); err != nil {
		return err
	}
	overlay := filepath.Join(temp, "overlay.json")
	assets := map[string]string{"apps/jmctl/offline.zip": filepath.Join(temp, archive)}
	tags := "jmctl_full"
	if os.Getenv("JMCTL_PORTABLE") == "1" {
		tags += ",jmctl_portable"
	}
	if pkg, ok := logasset.Approved(m.OS, m.Arch); ok {
		file := filepath.Join(dist, pkg.FileName)
		supplied := os.Getenv("JMCTL_LOG_PACKAGE_" + strings.ToUpper(m.OS))
		if supplied == "" && m.OS == "linux" {
			supplied = os.Getenv("JMCTL_LOG_PACKAGE")
		}
		if supplied != "" {
			file = supplied
		}
		if b, e := os.ReadFile(file); e == nil {
			if fmt.Sprintf("%x", sha256.Sum256(b)) != pkg.PackageSHA256 {
				return errors.New("本地日志组件校验失败")
			}
			assets["apps/jmctl/approved-log-package"] = file
			tags += ",jmctl_logs"
		} else if os.Getenv("JMCTL_PORTABLE") == "1" || supplied != "" || !os.IsNotExist(e) {
			return e
		}
	}
	replace, err := json.Marshal(map[string]map[string]string{"Replace": assets})
	if err != nil {
		return err
	}
	if err := os.WriteFile(overlay, replace, 0o600); err != nil {
		return err
	}
	// 不向源码树写入任何资产，也不让并行的轻量版或其他平台构建读到当前归档。
	cmd := exec.Command("go", "build", "-trimpath", "-tags="+tags, "-overlay="+overlay,
		"-ldflags", "-s -w -X github.com/wcpe/JianManager/internal/version.Version="+m.Version,
		"-o", filepath.Join(temp, base+ext), "./apps/jmctl")
	cmd.Env = append(os.Environ(), "GOOS="+m.OS, "GOARCH="+m.Arch, "CGO_ENABLED=0")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	if m.OS == "linux" {
		archive = base + ".tar.gz"
		if err := writeArchive(filepath.Join(temp, archive), dist, m, ext); err != nil {
			return err
		}
	}
	for _, name := range []string{archive, base + ext} {
		dst := filepath.Join(dist, name)
		if err := os.Rename(filepath.Join(temp, name), dst); err != nil {
			return err
		}
		fmt.Println(dst)
	}
	return nil
}

func writeArchive(dst, dist string, m manifest, ext string) (err error) {
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	closeFile := func(c io.Closer) { err = errors.Join(err, c.Close()) }
	defer closeFile(out)
	var create func(string, os.FileMode, int64) (io.Writer, error)
	if strings.HasSuffix(dst, ".zip") {
		zw := zip.NewWriter(out)
		defer closeFile(zw)
		create = func(name string, mode os.FileMode, _ int64) (io.Writer, error) {
			header := &zip.FileHeader{Name: name, Method: zip.Deflate}
			header.SetMode(mode)
			return zw.CreateHeader(header)
		}
	} else {
		gz := gzip.NewWriter(out)
		defer closeFile(gz)
		tw := tar.NewWriter(gz)
		defer closeFile(tw)
		create = func(name string, mode os.FileMode, size int64) (io.Writer, error) {
			return tw, tw.WriteHeader(&tar.Header{Name: name, Mode: int64(mode), Size: size})
		}
	}

	prefix := "jmctl-full-" + m.OS + "-" + m.Arch + "/"
	var sums strings.Builder
	for _, entry := range m.Artifacts {
		w, err := create(prefix+entry.File, 0o755, entry.Size)
		if err != nil {
			return err
		}
		path := filepath.Join(dist, entry.Role+"-"+m.OS+"-"+m.Arch+ext)
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		h := sha256.New()
		n, err := io.Copy(io.MultiWriter(w, h), f)
		_ = f.Close()
		if err != nil {
			return err
		}
		if n != entry.Size || fmt.Sprintf("%x", h.Sum(nil)) != entry.SHA256 {
			return fmt.Errorf("打包时制品已变化: %s", path)
		}
		fmt.Fprintf(&sums, "%s  %s\n", entry.SHA256, entry.File)
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	fmt.Fprintf(&sums, "%x  manifest.json\n", sha256.Sum256(data))
	extras := []struct{ name, data string }{
		{"manifest.json", string(data)},
		{"checksums.txt", sums.String()},
		{"README.txt", fmt.Sprintf("JianManager %s %s/%s\nRun ./jmctl%s install all --source . --dir <new-directory>\n", m.Version, m.OS, m.Arch, ext)},
	}
	for _, file := range extras {
		w, err := create(prefix+file.name, 0o644, int64(len(file.data)))
		if err != nil {
			return err
		}
		if _, err := io.WriteString(w, file.data); err != nil {
			return err
		}
	}
	return nil
}
