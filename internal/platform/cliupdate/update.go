// Package cliupdate 只替换一键安装器登记的独立命令。它不加载面板配置、身份或用户凭据。
package cliupdate

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

type options struct {
	source, version string
	check, json     bool
}

type result struct {
	Tool      string `json:"tool"`
	Current   string `json:"currentVersion"`
	Target    string `json:"targetVersion"`
	Available bool   `json:"updateAvailable"`
	Changed   bool   `json:"changed"`
}

var (
	stable      = regexp.MustCompile("^(0|[1-9][0-9]*)[.](0|[1-9][0-9]*)[.](0|[1-9][0-9]*)$")
	errRecovery = errors.New("升级尚未完成，请先核对锁目录中的 before、after 和实际程序摘要")
)

func validVersion(version string) bool { return len(version) <= 64 && stable.MatchString(version) }

func compareVersions(a, b string) int {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range x {
		if n := len(x[i]) - len(y[i]); n != 0 {
			return n
		}
		if n := strings.Compare(x[i], y[i]); n != 0 {
			return n
		}
	}
	return 0
}

func parseOptions(args []string) (options, error) {
	var o options
	fs := flag.NewFlagSet("self-update", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&o.check, "check", false, "只检查")
	fs.BoolVar(&o.json, "json", false, "输出 JSON")
	setOutput := func(s string) error {
		switch strings.ToLower(s) {
		case "json":
			o.json = true
		case "text":
			o.json = false
		default:
			return errors.New("只支持 text 或 json")
		}
		return nil
	}
	fs.Func("output", "输出格式", setOutput)
	fs.Func("o", "输出格式", setOutput)
	for key, dst := range map[string]*string{"source": &o.source, "version": &o.version} {
		fs.Func(key, "", func(s string) error {
			if *dst != "" || strings.TrimSpace(s) == "" || strings.HasPrefix(s, "-") {
				return errors.New("参数无效")
			}
			*dst = s
			return nil
		})
	}
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return o, errors.New("请核对 self-update 参数，使用 --help 查看用法")
	}
	if o.version != "" {
		o.version = strings.TrimPrefix(o.version, "v")
		if !validVersion(o.version) {
			return o, errors.New("仅支持正式版本 vX.Y.Z")
		}
	}
	if o.source != "" && o.version == "" {
		return o, errors.New("离线升级必须同时指定 --source 和 --version")
	}
	return o, nil
}

// PrintDistributionID 只响应独立探测，避免用户数据中的同名字符串改变原命令的语义。
func PrintDistributionID(args []string, tool string, full bool, out io.Writer) bool {
	if len(args) != 1 || args[0] != "--distribution-id" {
		return false
	}
	if full {
		tool += "-full"
	}
	fmt.Fprintln(out, tool)
	return true
}

// Command 必须在解析面板地址和读取钥匙串之前分发。所有请求仅使用公开发行接口。
func Command(ctx context.Context, tool, built string, full bool, args []string, out, stderr io.Writer) int {
	if slices.Contains(args, "--help") || slices.Contains(args, "-h") {
		fmt.Fprintf(out, "用法: %s self-update [--check] [--version vX.Y.Z] [--source DIR] [--json]\n仅更新一键安装的独立程序，默认检查最新正式版。--check 不写入。离线目录需包含 checksums.txt 和对应制品并显式指定版本。\n", tool)
		return 0
	}
	o, err := parseOptions(args)
	code := 2
	var res result
	if err == nil {
		code = 4
		var exe string
		exe, err = os.Executable()
		if err == nil {
			var inst installation
			inst, err = identify(tool, built, exe, full)
			if err == nil {
				ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
				defer cancel()
				res, err = inst.run(ctx, o)
				code = 1
			}
		}
	}
	if err != nil {
		if errors.Is(err, errRecovery) {
			code = 5
		}
		if o.json || slices.Contains(args, "--json") {
			_ = json.NewEncoder(out).Encode(map[string]any{"schemaVersion": 1, "operation": "self-update", "tool": tool, "error": err.Error(), "exitCode": code})
		} else {
			fmt.Fprintln(stderr, "错误:", err)
		}
		return code
	}
	if o.json {
		if err := json.NewEncoder(out).Encode(struct {
			Schema    int    `json:"schemaVersion"`
			Operation string `json:"operation"`
			result
		}{1, "self-update", res}); err != nil {
			return 1
		}
	} else {
		state := "已是目标版本"
		if res.Changed {
			state = "已更新，下一次调用生效"
		} else if res.Available {
			state = "可更新"
		}
		fmt.Fprintf(out, "%s %s → %s · %s\n", tool, res.Current, res.Target, state)
	}
	return 0
}

type installation struct {
	tool, exe, receipt, lock, asset string
	current                         receipt
	client                          *http.Client
}

func identify(tool, built, exe string, full bool) (installation, error) {
	var inst installation
	if tool != "jm" && tool != "jmctl" || !filepath.IsAbs(exe) {
		return inst, errors.New("无法核实当前程序")
	}
	dir := filepath.Dir(exe)
	if os.Getenv("JIANMANAGER_CLI_SOURCE") == "container" {
		return inst, errors.New("容器内请用原镜像渠道更新并重新创建容器")
	}
	if os.Getenv("JIANMANAGER_CLI_SOURCE") == "npm" || strings.Contains(strings.ToLower(filepath.ToSlash(exe)), "/node_modules/") {
		return inst, fmt.Errorf("请使用原包管理器升级，例如 npm install -g @wcpe/%s@latest", tool)
	}
	if full {
		return inst, errors.New("full 离线安装器不支持自更新，请下载新版 full")
	}
	if err := checkStandalone(dir); err != nil {
		return inst, err
	}
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	nameMatches := filepath.Base(exe) == tool+ext
	if runtime.GOOS == "windows" {
		nameMatches = strings.EqualFold(filepath.Base(exe), tool+ext)
	}
	if !nameMatches || !validVersion(built) {
		return inst, errors.New("当前程序名称或构建版本不符合正式安装记录，请使用独立安装脚本")
	}
	if !supported(tool, runtime.GOOS, runtime.GOARCH) {
		return inst, errors.New("当前系统或架构没有对应的发行制品")
	}
	inst = installation{tool: tool, exe: exe, receipt: filepath.Join(dir, "."+tool+".install"), asset: tool + "-" + runtime.GOOS + "-" + runtime.GOARCH + ext}
	inst.lock = inst.receipt + ".lock"
	if _, err := os.Lstat(inst.lock); !errors.Is(err, os.ErrNotExist) {
		return inst, fmt.Errorf("存在安装或更新锁 %s，请核对操作和恢复记录", inst.lock)
	}
	r, err := readReceipt(inst.receipt)
	if err != nil || r.version != built {
		return inst, errors.New("未找到匹配的独立安装收据，请使用原安装脚本或包管理器升级")
	}
	inst.current = r
	if err := inst.verify(); err != nil {
		return inst, err
	}
	cleanupOwnedBackups(inst.exe)
	return inst, nil
}

func supported(tool, osName, arch string) bool {
	switch osName {
	case "windows":
		return arch == "amd64"
	case "linux":
		return arch == "amd64" || tool == "jm" && arch == "arm64"
	case "darwin":
		return tool == "jm" && (arch == "amd64" || arch == "arm64")
	}
	return false
}

func (i installation) run(ctx context.Context, o options) (result, error) {
	res := result{Tool: i.tool, Current: i.current.version}
	src, err := resolve(ctx, o, i.client)
	if err != nil {
		return res, err
	}
	res.Target = src.version
	switch cmp := compareVersions(res.Target, res.Current); {
	case cmp < 0:
		return res, errors.New("拒绝降级独立命令")
	case cmp > 0:
		res.Available = true
	}
	data, err := src.read(ctx, "checksums.txt", 1<<20)
	if err != nil {
		return res, err
	}
	digest, err := checksum(data, i.asset)
	if err != nil {
		return res, err
	}
	if o.check {
		if err := verifySourceArtifact(ctx, src, i.asset, digest); err != nil {
			return res, err
		}
	}
	if !res.Available {
		if digest != i.current.digest {
			return res, errors.New("同版本发行摘要不符，拒绝覆盖")
		}
		return res, nil
	}
	if digest == i.current.digest {
		return res, errors.New("目标版本和当前版本的程序摘要相同，无法核实版本")
	}
	if o.check {
		return res, nil
	}
	if err := i.install(ctx, src, receipt{res.Target, digest}); err != nil {
		return res, err
	}
	res.Changed = true
	return res, nil
}

func verifySourceArtifact(ctx context.Context, src source, name, want string) error {
	stream, err := src.open(ctx, name, maxBinary)
	if err != nil {
		return fmt.Errorf("无法读取待更新制品 %s: %w", name, err)
	}
	defer stream.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(stream, maxBinary+1))
	if err != nil || n == 0 || n > maxBinary {
		return fmt.Errorf("待更新制品 %s 大小或读取无效", name)
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != want {
		return fmt.Errorf("待更新制品 %s 摘要不匹配", name)
	}
	return nil
}
