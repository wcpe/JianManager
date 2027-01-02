package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/wcpe/JianManager/internal/version"
)

// Set only for a portable build, independent of what the recipient names the file.
var portableBuild bool

// A portable launcher asks for one explicit target. Do not look for other
// hosts, services or legacy deployments when applying a site-local patch.
func (ui *jmctlTUI) portable(dir string) error {
	fmt.Fprintf(ui.out, "JianManager 离线包 · %s\n", version.Version)
	if dir == "" {
		fallback, err := defaultInstallRoot()
		if err != nil {
			return err
		}
		dir = ui.read("安装或更新目录（空目录新装，已有部署先预览，0 取消）", fallback)
	}
	if ui.err != nil || dir == "" || dir == "0" {
		return ui.inputError()
	}
	root, e := expandInstallRoot(dir)
	if e != nil {
		return e
	}
	if e = rejectInstallLinks(root); e != nil {
		return e
	}
	if _, e = os.Lstat(jmctlManifestPath(root)); errors.Is(e, os.ErrNotExist) {
		if entries, err := os.ReadDir(root); !errors.Is(err, os.ErrNotExist) && (err != nil || len(entries) > 0) {
			return errors.New("目标不是空目录且没有受管安装清单，未修改任何文件。请选空目录或先核对旧部署")
		}
		ui.fresh = true
		ui.packRoot = root
		ui.install(nil, nil)
		return ui.inputError()
	} else if e != nil {
		return e
	}
	c, e := selectJmctlCandidate(ui.discover([]string{root}), root)
	if e != nil || !c.CanManage() || c.Manifest == nil {
		return fmt.Errorf("%w: 无法核对受管部署，请先诊断", errRefused)
	}
	if c.Manifest.PendingInstall != nil {
		ui.resumeInstall(c)
		return ui.inputError()
	}
	fmt.Fprintln(ui.out, "已找到受管部署", root)
	action := ui.choose("先查看变更和服务影响，确认后才执行", "退出", "预览使用此离线包更新", "预览回退到本机备份")
	if action >= 0 {
		ui.fresh = true
		ui.changeVersion([]string{"upgrade", "rollback"}[action], "", root, []string{"--dir", root})
	}
	return ui.inputError()
}

func runPortable(dir string) error {
	if !hasEmbeddedSource() || !isInteractiveTerminal(os.Stdin) || !isInteractiveTerminal(os.Stdout) {
		return fmt.Errorf("%w: 请在交互终端运行离线包，或用 upgrade --dry-run 预览", errUsage)
	}
	ui := interactiveUI()
	return ui.portable(dir)
}

// A receiver can pass a non-executable upload to its installed jmctl. Copy to
// a private file, verifying the expected digest over the exact bytes we run.
func runPack(args []string) error {
	if !supportsGuided() {
		return errUsage
	}
	fs := newFlagSet("pack")
	var file, expected, dir string
	bindTargetValue(fs, "file", "便携包", &file)
	bindTargetValue(fs, "sha256", "来自构建端的 SHA-256", &expected)
	bindTargetValue(fs, "dir", "目标安装目录", &dir)
	if fs.Parse(args) != nil || fs.NArg() != 0 {
		return errUsage
	}
	if file == "" && expected == "" {
		return runPortable(dir)
	}
	if file == "" || len(expected) != 64 || !isLowerHex(expected) {
		return fmt.Errorf("%w: 请提供 --file 便携包 和来自可信构建端的 --sha256", errUsage)
	}
	if !isInteractiveTerminal(os.Stdin) || !isInteractiveTerminal(os.Stdout) {
		return fmt.Errorf("%w: 请在交互终端运行", errUsage)
	}
	staging, err := os.MkdirTemp("", ".jmctl-package-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	image := filepath.Join(staging, installBinaryName("jm-portable"))
	if err = stagePortable(file, image, expected); err != nil {
		return err
	}
	childArgs := []string{"pack"}
	if dir != "" {
		childArgs = append(childArgs, "--dir", dir)
	}
	cmd := exec.Command(image, childArgs...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func stagePortable(file, dest, expected string) error {
	const limit = 1 << 30
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > limit {
		return errors.New("请选择有效的普通便携包文件")
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil || !os.SameFile(info, stat) {
		return errors.New("便携包已变化")
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(f, limit+1))
	closeErr := out.Close()
	if err != nil || closeErr != nil || info.Size() != n || fmt.Sprintf("%x", h.Sum(nil)) != expected {
		return errors.New("便携包 SHA-256 校验失败，已停止")
	}
	if err = checkNativeImage(dest, runtime.GOOS); err != nil {
		return err
	}
	return os.Chmod(dest, 0700)
}
