// Package mcbotimage 在安装和受管启动前只读核验本机 mcbot 程序。
package mcbotimage

import (
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ErrPlatform 表示程序文件与当前操作系统或架构不匹配。
var ErrPlatform = errors.New("mcbot 与当前系统或架构不匹配")

// Validate 静态核验程序类型和构建目标。实际协议和分片可用性仍以 Worker 握手为准。
func Validate(path string) error {
	_, err := inspect(path, false)
	return err
}

// Digest 从已核实的同一文件句柄取摘要，安装发布时再比对复制结果。
func Digest(path string) (string, error) {
	return inspect(path, true)
}

func inspect(path string, digest bool) (string, error) {
	if (runtime.GOOS == "windows") != strings.EqualFold(filepath.Ext(path), ".exe") {
		return "", ErrPlatform
	}
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || isLink(st) || st.Size() == 0 {
		return "", errors.New("mcbot 必须是非空普通文件")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", errors.New("无法读取 mcbot 程序")
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(st, current) {
		return "", errors.New("mcbot 文件已变化，请重新选择")
	}
	info, err := buildinfo.Read(f)
	if err != nil {
		return "", errors.New("无法确认 mcbot 的 Go 模块与命令入口")
	}
	if err := validateBuild(info); err != nil {
		return "", err
	}
	if !digest {
		return "", nil
	}
	h := sha256.New()
	if n, err := io.Copy(h, f); err != nil || n != current.Size() {
		return "", errors.New("核对 mcbot 文件摘要失败")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func validateBuild(info *buildinfo.BuildInfo) error {
	if info.Main.Path != "github.com/wcpe/mcbot" || info.Path != "github.com/wcpe/mcbot/cmd/mcbot" {
		return errors.New("mcbot 的 Go 模块或命令入口不匹配")
	}
	var platform, arch string
	for _, setting := range info.Settings {
		switch setting.Key {
		case "GOOS":
			platform = setting.Value
		case "GOARCH":
			arch = setting.Value
		}
	}
	if platform != runtime.GOOS || arch != runtime.GOARCH {
		return ErrPlatform
	}
	return nil
}
