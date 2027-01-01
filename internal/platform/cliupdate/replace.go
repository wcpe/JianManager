package cliupdate

import (
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

type receipt struct{ version, digest string }

var ownedBackupDigest = regexp.MustCompile("^[0-9a-f]{64}$")

func (r receipt) text() string { return r.version + " " + r.digest + "\n" }

var receiptLine = regexp.MustCompile("^([0-9.]+) ([0-9a-f]{64})\n$")

func readReceipt(path string) (receipt, error) {
	f, err := openRegular(path, 256)
	if err != nil {
		return receipt{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 257))
	parts := receiptLine.FindSubmatch(data)
	if err != nil || parts == nil || !validVersion(string(parts[1])) {
		return receipt{}, errors.New("独立安装收据格式无效")
	}
	return receipt{string(parts[1]), string(parts[2])}, nil
}

func checkStandalone(dir string) error { return checkPath(dir, true) }

func checkPath(dir string, standalone bool) error {
	for {
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || isLink(info) {
			return errors.New("命令或发行目录不可用或包含链接")
		}
		if standalone {
			if _, err := os.Lstat(filepath.Join(dir, "install.json")); !errors.Is(err, os.ErrNotExist) {
				return errors.New("受管部署及其应急副本请使用 jmctl upgrade，拒绝直接替换")
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
}

func openRegular(path string, max int64) (*os.File, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || isLink(st) || st.Size() == 0 || st.Size() > max {
		return nil, errors.New("文件不是受支持的普通文件或大小无效")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	now, err := f.Stat()
	if err != nil || !os.SameFile(st, now) {
		f.Close()
		return nil, errors.New("文件已变化")
	}
	return f, nil
}

func verifyDigest(path, want string) error {
	f, err := openRegular(path, maxBinary)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxBinary+1))
	if err != nil || n > maxBinary || fmt.Sprintf("%x", h.Sum(nil)) != want {
		return errors.New("程序摘要不匹配，拒绝替换")
	}
	return nil
}

func (i installation) verify() error {
	if err := checkStandalone(filepath.Dir(i.exe)); err != nil {
		return err
	}
	r, err := readReceipt(i.receipt)
	if err != nil || r != i.current {
		return errors.New("独立安装收据已变化")
	}
	return verifyDigest(i.exe, i.current.digest)
}

func cleanupOwnedBackups(exe string) {
	entries, err := os.ReadDir(filepath.Dir(exe))
	if err != nil {
		return
	}
	base := filepath.Base(exe)
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, base+".") || !strings.HasSuffix(name, ".old") {
			continue
		}
		digest := strings.TrimSuffix(strings.TrimPrefix(name, base+"."), ".old")
		if !ownedBackupDigest.MatchString(digest) {
			continue
		}
		path := filepath.Join(filepath.Dir(exe), name)
		if verifyDigest(path, digest) == nil {
			_ = os.Remove(path)
		}
	}
}

func matchesBuild(info *buildinfo.BuildInfo, tool string) bool {
	const module = "github.com/wcpe/JianManager"
	if info.Main.Path != module || info.Path != module+"/apps/"+tool {
		return false
	}
	var platform, arch string
	for _, s := range info.Settings {
		switch s.Key {
		case "GOOS":
			platform = s.Value
		case "GOARCH":
			arch = s.Value
		case "-tags":
			if strings.Contains(s.Value, "jmctl_full") {
				return false
			}
		}
	}
	return platform == runtime.GOOS && arch == runtime.GOARCH
}

type versionOutput struct{ data []byte }

func (o *versionOutput) Write(p []byte) (int, error) {
	if len(o.data)+len(p) > 128 {
		return 0, errors.New("版本输出超出限制")
	}
	o.data = append(o.data, p...)
	return len(p), nil
}

// 只在校验摘要、程序入口、平台和架构后调用。版本由构建参数注入，
// 不可从本地包文件名推断，也不得向验证进程传递主机配置及登录凭据。
func probeProgram(ctx context.Context, path, tool, want string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if !probeValue(ctx, path, "--distribution-id", tool) {
		return errors.New("发行程序类型不符，拒绝替换")
	}
	if !probeValue(ctx, path, "--version", want) {
		return errors.New("无法核实发行程序的实际版本")
	}
	return nil
}

func probeValue(ctx context.Context, path, flag, want string) bool {
	cmd := exec.CommandContext(ctx, path, flag)
	cmd.Dir = filepath.Dir(path)
	cmd.WaitDelay = time.Second
	cmd.Env = []string{}
	if runtime.GOOS == "windows" {
		cmd.Env = append(cmd.Env, "SystemRoot="+os.Getenv("SystemRoot"))
	}
	var output versionOutput
	cmd.Stdout = &output
	return cmd.Run() == nil && strings.TrimSuffix(strings.TrimSuffix(string(output.data), "\n"), "\r") == want
}

func stage(path string, r io.Reader, mode os.FileMode, limit int64) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(r, limit+1))
	if err == nil && (n == 0 || n > limit) {
		err = errors.New("发行文件大小不符")
	}
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

// 与原生安装脚本持有同一目录锁。只清理由本次更新创建的文件，故障需要人工恢复时保留证据。
func (i installation) install(ctx context.Context, src source, next receipt) (err error) {
	if err = os.Mkdir(i.lock, 0700); err != nil {
		return fmt.Errorf("无法取得独立安装锁，请先核对安装状态: %w", err)
	}
	defer func() {
		if errors.Is(err, errRecovery) {
			return
		}
		for _, name := range []string{"next" + filepath.Ext(i.exe), "before", "after", "commit"} {
			_ = os.Remove(filepath.Join(i.lock, name))
		}
		if removeErr := os.Remove(i.lock); removeErr != nil {
			err = errors.Join(err, errRecovery, removeErr)
		}
	}()
	if err = i.verify(); err != nil {
		return err
	}
	f, err := src.open(ctx, i.asset, maxBinary)
	if err != nil {
		return err
	}
	staged := filepath.Join(i.lock, "next"+filepath.Ext(i.exe))
	if err = errors.Join(stage(staged, f, 0755, maxBinary), f.Close()); err != nil {
		return err
	}
	if err = verifyDigest(staged, next.digest); err != nil {
		return err
	}
	info, err := buildinfo.ReadFile(staged)
	if err != nil || !matchesBuild(info, i.tool) {
		return errors.New("发行程序入口、系统或架构不符")
	}
	if err = probeProgram(ctx, staged, i.tool, next.version); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return i.publish(staged, next, os.Rename)
}

func (i installation) publish(staged string, next receipt, commit func(string, string) error) error {
	for _, file := range []struct {
		name  string
		value receipt
	}{{"before", i.current}, {"after", next}, {"commit", next}} {
		if err := stage(filepath.Join(i.lock, file.name), strings.NewReader(file.value.text()), 0600, 256); err != nil {
			return err
		}
	}
	if err := i.verify(); err != nil {
		return err
	}
	if err := verifyDigest(staged, next.digest); err != nil {
		return err
	}
	backup := i.exe + "." + i.current.digest + ".old"
	if err := swapProgram(i.exe, staged, backup); err != nil {
		return err
	}
	if err := commit(filepath.Join(i.lock, "commit"), i.receipt); err != nil {
		// 未能提交收据时仅允许回退本次写入且摘要已知的入口。
		if verifyDigest(i.exe, next.digest) != nil || verifyDigest(backup, i.current.digest) != nil {
			return errors.Join(errRecovery, err)
		}
		if revertErr := os.Rename(backup, i.exe); revertErr != nil {
			return errors.Join(errRecovery, err, revertErr)
		}
		return err
	}
	i.current = next
	if err := i.verify(); err != nil {
		return errors.Join(errRecovery, err)
	}
	// Windows 运行中的旧映像可能仍被内核占用，退出后可按摘要清理。
	_ = os.Remove(backup)
	return nil
}
