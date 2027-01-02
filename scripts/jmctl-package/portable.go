package main

import (
	"bytes"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/platform/logasset"
)

type installer struct {
	OS         string     `json:"os"`
	Arch       string     `json:"arch"`
	File       string     `json:"file"`
	SHA        string     `json:"sha256"`
	Size       int64      `json:"size"`
	Service    string     `json:"serviceManager"`
	Components []artifact `json:"components"`
}
type portableRelease struct {
	Format     int         `json:"formatVersion"`
	Product    string      `json:"product"`
	Version    string      `json:"version"`
	Installers []installer `json:"installers"`
}

func hashFile(name string) (string, int64, error) {
	f, e := os.Open(name)
	if e != nil {
		return "", 0, e
	}
	defer f.Close()
	h := sha256.New()
	n, e := io.Copy(h, f)
	return fmt.Sprintf("%x", h.Sum(nil)), n, e
}
func copyFile(src, dst string, mode fs.FileMode) error {
	in, e := os.Open(src)
	if e != nil {
		return e
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return err
	}
	out, e := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if e != nil {
		return e
	}
	_, e = io.Copy(out, in)
	return errors.Join(e, out.Close())
}

func snapshotSources(dst string) error {
	files, err := exec.Command("git", "ls-files", "--cached", "-z", "--", "apps", "internal", "packages", "proto", "scripts", "skill", "LICENSE", "contracts", "companions", "Makefile", "CHANGELOG.md", "go.mod", "go.sum", "package.json", "pnpm-lock.yaml", "pnpm-workspace.yaml", "tsconfig.json", "patches").Output()
	if err != nil {
		return fmt.Errorf("读取源码清单失败: %w", err)
	}
	for _, raw := range bytes.Split(files, []byte{0}) {
		name := string(raw)
		if name == "" {
			continue
		}
		base := filepath.Base(name)
		if strings.HasPrefix(base, ".env") || base == ".npmrc" || strings.Contains("/"+name, "/node_modules/") || strings.Contains("/"+name, "/.tmp/") {
			continue
		}
		if !filepath.IsLocal(name) {
			return errors.New("源码清单路径无效")
		}
		info, err := os.Lstat(name)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || strings.HasSuffix(base, ".map") || strings.HasSuffix(base, ".local") {
			continue
		}
		if err := copyFile(name, filepath.Join(dst, name), 0600); err != nil {
			return err
		}
	}
	return nil
}

func approvedArchive(pkg logasset.Package, offline bool) (string, error) {
	path := os.Getenv("JMCTL_LOG_PACKAGE_" + strings.ToUpper(pkg.OS))
	if path == "" && pkg.OS == "linux" {
		path = os.Getenv("JMCTL_LOG_PACKAGE")
	}
	explicit := path != ""
	if !explicit {
		home, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, "jianmanager", "pack", pkg.FileName)
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if _, e := os.Stat(path); os.IsNotExist(e) && !offline && !explicit {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return "", err
		}
		temp, e := os.CreateTemp(filepath.Dir(path), ".download-*")
		if e != nil {
			return "", e
		}
		defer os.Remove(temp.Name())
		client := http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" || len(via) > 5 {
				return errors.New("日志组件重定向被拒绝")
			}
			return nil
		}}
		resp, e := client.Get("https://github.com/VictoriaMetrics/VictoriaLogs/releases/download/" + logasset.Tag + "/" + pkg.FileName)
		if e != nil {
			temp.Close()
			return "", e
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			temp.Close()
			return "", fmt.Errorf("无法获取 %s，HTTP %d", pkg.FileName, resp.StatusCode)
		}
		h := sha256.New()
		_, e = io.Copy(io.MultiWriter(h, temp), io.LimitReader(resp.Body, 128<<20))
		if closeErr := temp.Close(); e != nil || closeErr != nil || fmt.Sprintf("%x", h.Sum(nil)) != pkg.PackageSHA256 {
			return "", errors.New("下载的日志组件校验失败")
		}
		if e = os.Link(temp.Name(), path); e != nil && !os.IsExist(e) {
			return "", e
		}
	}
	if sha, _, e := hashFile(path); e != nil || sha != pkg.PackageSHA256 {
		return "", fmt.Errorf("需要校验通过的 %s，可用 JMCTL_LOG_PACKAGE_%s 指定", pkg.FileName, strings.ToUpper(pkg.OS))
	}
	return path, nil
}

func runAt(dir string, extra []string, name string, args ...string) error {
	if runtime.GOOS == "windows" && name == "pnpm" {
		// Only the fixed pnpm commands above run via the Windows batch shim.
		args = append([]string{"/d", "/c", "pnpm"}, args...)
		name = "cmd.exe"
	}
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if !strings.HasPrefix(key, "VITE_") && key != "GOOS" && key != "GOARCH" {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, extra...)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		lines := bytes.Split(stdout.Bytes(), []byte("\n"))
		if len(lines) > 25 {
			lines = lines[len(lines)-25:]
		}
		fmt.Fprintln(os.Stderr, string(bytes.Join(lines, []byte("\n"))))
		return fmt.Errorf("%s 失败: %w", name, err)
	}
	return nil
}

func checkTarget(file, platform, role string) error {
	f, e := os.Open(file)
	if e != nil {
		return e
	}
	defer f.Close()
	return checkTargetReader(f, platform, role)
}

func checkTargetReader(in io.ReaderAt, platform, role string) error {
	b, e := buildinfo.Read(in)
	if e != nil {
		return e
	}
	settings := map[string]string{}
	for _, v := range b.Settings {
		settings[v.Key] = v.Value
	}
	if settings["GOOS"] != platform || settings["GOARCH"] != "amd64" || b.Path != "github.com/wcpe/JianManager/apps/"+role {
		return errors.New("程序角色或目标架构与构建计划不符")
	}
	return nil
}

func copyWeb(src string) error {
	dir := filepath.Join(src, "apps", "control-plane-web", "dist")
	return filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return errors.New("Web 构建产物必须为普通文件")
		}
		rel, e := filepath.Rel(dir, path)
		if e != nil {
			return e
		}
		return copyFile(path, filepath.Join(src, "internal", "controlplane", "embed", "dist", rel), 0600)
	})
}

func newPortable(target string) error { return buildFromSource(target, true) }
func buildFromSource(target string, portable bool) error {
	if target != "all" && target != "linux" && target != "windows" {
		return errors.New("目标需为 all、linux 或 windows")
	}
	data, e := exec.Command("node", "scripts/release-metadata.mjs", "--print-version").Output()
	if e != nil {
		return e
	}
	version := strings.TrimSpace(string(data))
	outputDir := "dist"
	if portable {
		base := version
		if !strings.Contains(base, "-dev+") {
			commit, e := exec.Command("git", "rev-parse", "--short=9", "HEAD").Output()
			if e != nil {
				return e
			}
			base += "-dev+g" + strings.TrimSpace(string(commit))
		}
		if !regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+-dev\+g[0-9a-f]+$`).MatchString(base) {
			return errors.New("不能识别仓库版本")
		}
		version = base + ".pack" + time.Now().UTC().Format("20060102150405")
		outputDir = filepath.Join("dist", "portable")
	}
	root, e := filepath.Abs(outputDir)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(root, 0700); e != nil {
		return e
	}
	dst := filepath.Join(root, version)
	if _, e = os.Lstat(dst); portable && !os.IsNotExist(e) {
		return errors.New("此构建版本已存在，请稍后重试")
	}
	scratch, e := os.MkdirTemp(root, ".build-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(scratch)
	src, bin, out := filepath.Join(scratch, "src"), filepath.Join(scratch, "bin"), filepath.Join(scratch, "release")
	for _, d := range []string{bin, out} {
		if e = os.Mkdir(d, 0700); e != nil {
			return e
		}
	}
	fmt.Println("1/4 准备", version)
	if e = snapshotSources(src); e != nil {
		return e
	}
	env := []string{"CGO_ENABLED=0", "GOWORK=off", "GOFLAGS=-buildvcs=false", "APP_VERSION=" + version, "VITE_MOCK=0", "JMCTL_PORTABLE=1"}
	offline := os.Getenv("PACK_OFFLINE") == "1"
	npm := []string{"install", "--frozen-lockfile", "--reporter=append-only"}
	if offline {
		env = append(env, "GOPROXY=off")
		npm = append(npm, "--offline")
	}
	platforms := []string{"linux", "windows"}
	if target != "all" {
		platforms = []string{target}
	}
	if portable {
		for _, platform := range platforms {
			pkg, _ := logasset.Approved(platform, "amd64")
			file, err := approvedArchive(pkg, offline)
			if err != nil {
				return err
			}
			env = append(env, "JMCTL_LOG_PACKAGE_"+strings.ToUpper(platform)+"="+file)
		}
	}
	fmt.Println("2/4 构建 Web、节点与本机管理工具")
	if e = runAt(src, env, "pnpm", npm...); e != nil {
		return e
	}
	if e = runAt(src, env, "pnpm", "--filter", "control-plane-web", "build"); e != nil {
		return e
	}
	if e = copyWeb(src); e != nil {
		return e
	}
	flags := "-s -w -X github.com/wcpe/JianManager/internal/version.Version=" + version
	// A panel can distribute either platform's node and rescue tool.
	for _, role := range []string{"worker", "jmctl", "control-plane"} {
		embed := filepath.Join(src, "internal", "controlplane", "embed", role)
		targets := []string{"linux", "windows"}
		if role == "control-plane" {
			targets = platforms
		}
		for _, osName := range targets {
			name := role + "-" + osName + "-amd64" + executableSuffix(osName)
			file := filepath.Join(bin, name)
			if e = runAt(src, append(env, "GOOS="+osName, "GOARCH=amd64"), "go", "build", "-trimpath", "-ldflags", flags, "-o", file, "./apps/"+role); e != nil {
				return e
			}
			if e = checkTarget(file, osName, role); e != nil {
				return e
			}
			if role != "control-plane" {
				if e = copyFile(file, filepath.Join(embed, name), 0700); e != nil {
					return e
				}
			}
		}
		if role != "control-plane" {
			if e = runAt(src, env, "go", "run", "./scripts/embed-worker-manifest.go", "--dir", embed, "--version", version, "--prefix", role); e != nil {
				return e
			}
		}
	}
	if !portable {
		return publishBinaries(root, bin)
	}
	fmt.Println("3/4 生成原生便携安装器")
	if e = runAt(src, env, "go", "run", "./scripts/jmctl-package", "-dist", bin, "-version", version, "-os", target); e != nil {
		return e
	}
	fmt.Println("4/4 核对平台和组件清单")
	release := portableRelease{Format: 1, Product: "JianManager", Version: version}
	for _, platform := range platforms {
		entry, err := portableEntry(platform, version, bin, out)
		if err != nil {
			return err
		}
		release.Installers = append(release.Installers, entry)
		script := "install-jm.sh"
		if platform == "windows" {
			script = "install-jm.ps1"
		}
		if e = copyFile(filepath.Join(src, "scripts", script), filepath.Join(out, script), 0700); e != nil {
			return e
		}
	}
	raw, e := json.MarshalIndent(release, "", "  ")
	if e != nil {
		return e
	}
	if e = os.WriteFile(filepath.Join(out, "release.json"), append(raw, '\n'), 0600); e != nil {
		return e
	}
	files, e := os.ReadDir(out)
	if e != nil {
		return e
	}
	var checks strings.Builder
	for _, f := range files {
		sum, _, err := hashFile(filepath.Join(out, f.Name()))
		if err != nil {
			return err
		}
		fmt.Fprintf(&checks, "%s  %s\n", sum, f.Name())
	}
	if e = os.WriteFile(filepath.Join(out, "checksums.txt"), []byte(checks.String()), 0600); e != nil {
		return e
	}
	if e = verifyPortable(out, version); e != nil {
		return e
	}
	if e = os.Rename(out, dst); e != nil {
		return e
	}
	fmt.Println("已生成", filepath.Join("dist", "portable", version))
	for _, a := range release.Installers {
		fmt.Printf("%s  %s\n", a.SHA, a.File)
	}
	return nil
}

func executableSuffix(platform string) string {
	if platform == "windows" {
		return ".exe"
	}
	return ""
}

func portableEntry(platform, version, bin, out string) (installer, error) {
	suffix := "-" + platform + "-amd64" + executableSuffix(platform)
	name := "jianmanager-" + version + suffix
	entry := installer{OS: platform, Arch: "amd64", Service: "systemd", File: name}
	if platform == "windows" {
		entry.Service = "SCM"
	}
	dst := filepath.Join(out, name)
	if err := os.Rename(filepath.Join(bin, "jmctl-full"+suffix), dst); err != nil {
		return entry, err
	}
	if err := checkTarget(dst, platform, "jmctl"); err != nil {
		return entry, err
	}
	if platform == runtime.GOOS && runtime.GOARCH == "amd64" {
		for arg, want := range map[string]string{"--version": version, "--distribution-id": "jmctl-full"} {
			actual, e := exec.Command(dst, arg).Output()
			if e != nil || strings.TrimSpace(string(actual)) != want {
				return entry, errors.New("目标程序版本或身份异常")
			}
		}
	}
	var e error
	entry.SHA, entry.Size, e = hashFile(dst)
	if e != nil {
		return entry, e
	}
	for _, role := range []string{"jmctl", "control-plane", "worker"} {
		sum, size, err := hashFile(filepath.Join(bin, role+suffix))
		if err != nil {
			return entry, err
		}
		entry.Components = append(entry.Components, artifact{Role: role, Version: version, OS: platform, Arch: "amd64", File: role + executableSuffix(platform), Size: size, SHA256: sum})
	}
	pkg, _ := logasset.Approved(platform, "amd64")
	path, e := approvedArchive(pkg, true)
	if e != nil {
		return entry, e
	}
	info, e := os.Stat(path)
	if e != nil {
		return entry, e
	}
	entry.Components = append(entry.Components, artifact{Role: "victoria-logs", Version: logasset.Tag, OS: platform, Arch: "amd64", File: pkg.FileName, Size: info.Size(), SHA256: pkg.PackageSHA256})
	return entry, nil
}
