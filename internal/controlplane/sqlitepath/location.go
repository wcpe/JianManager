// Package sqlitepath 为面板、离线迁移和受管导入提供相同的 SQLite 文件定位规则。
package sqlitepath

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// Location 将已解码的文件路径和查询参数分开，File 是已存在文件的检查结果。
type Location struct {
	File   os.FileInfo
	Path   string
	Query  url.Values
	Memory bool
}

// Parse 将路径和参数拆分。普通文件名中的 #、百分号和空格都是数据。仅 file: URI 支持片段、authority 和路径转义。
// 先拆片段和查询串再解码一次，避免将 %23 误作片段，也避免把查询参数写进文件名。
func Parse(dsn string) (Location, error) {
	var loc Location
	invalid := errors.New("SQLite 连接串无效")
	raw, uri := strings.CutPrefix(dsn, "file:")
	if uri {
		raw, _, _ = strings.Cut(raw, "#")
	}
	path, query, _ := strings.Cut(raw, "?")
	params, err := url.ParseQuery(query)
	if err != nil || (uri && len(params["mode"]) > 1) || strings.ContainsRune(raw, 0) {
		return loc, invalid
	}
	if uri {
		if strings.HasPrefix(path, "//") {
			host, rest, ok := strings.Cut(path[2:], "/")
			if !ok || (host != "" && host != "localhost") {
				return loc, invalid
			}
			path = "/" + rest
		}
		path, err = url.PathUnescape(path)
		if err != nil || strings.ContainsRune(path, 0) {
			return loc, invalid
		}
		if os.PathSeparator == '\\' && len(path) > 3 && path[0] == '/' && path[2] == ':' {
			path = path[1:]
		}
	}
	if !uri {
		// 旧驱动在打开普通文件之前剥离查询串，只自行处理以下参数。
		// 转为绝对 file: URI 时不能意外激活 mode、immutable 等 SQLite 选项。
		for key := range params {
			switch key {
			case "vfs", "_pragma", "_time_format", "_txlock":
			default:
				params.Del(key)
			}
		}
	}
	if path == "" && !(uri && params.Get("mode") == "memory") {
		return loc, invalid
	}
	loc.Memory = path == ":memory:" || params.Get("mode") == "memory"
	loc.Path = path
	loc.Query = params
	return loc, nil
}

// DSN 重新编码一次路径供驱动打开。
func (loc Location) DSN() string {
	path := loc.Path
	if !loc.Memory {
		path = filepath.ToSlash(path)
	}
	name := "file:" + (&url.URL{Path: path}).EscapedPath()
	if len(loc.Query) > 0 {
		name += "?" + loc.Query.Encode()
	}
	return name
}

// Resolve 定位实际磁盘文件。面板启动和离线维护必须使用同一位置和 URI。只有面板初次启动可以创建磁盘库。
// 先让文件系统逐段解析链接，不能用 Join/Clean 提前消除上级目录。
func Resolve(dsn, workDir string, create bool) (Location, error) {
	loc, err := Parse(dsn)
	if err != nil {
		return loc, err
	}
	invalid := errors.New("需要已有的 SQLite 数据库")
	if loc.Memory {
		if !create {
			return loc, invalid
		}
		return loc, nil
	}
	if !filepath.IsAbs(loc.Path) {
		if create {
			workDir, err = os.Getwd()
			if err != nil {
				return loc, err
			}
		}
		if !filepath.IsAbs(workDir) || filepath.VolumeName(loc.Path) != "" || os.IsPathSeparator(loc.Path[0]) {
			return loc, errors.New("相对数据库路径必须用 --work-dir 指定原服务的绝对工作目录")
		}
		loc.Path = workDir + string(filepath.Separator) + loc.Path
	}
	original, err := os.Stat(loc.Path)
	if errors.Is(err, os.ErrNotExist) && create {
		dir, base := filepath.Split(loc.Path)
		if base == "" || base == "." || base == ".." {
			return loc, invalid
		}
		if err := os.MkdirAll(dir, 0755); err != nil {
			return loc, fmt.Errorf("创建数据库目录失败: %w", err)
		}
		parent, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return loc, err
		}
		loc.Path = filepath.Join(parent, base)
		return loc, nil
	}
	if err != nil || !original.Mode().IsRegular() || (!create && original.Size() == 0) {
		return loc, invalid
	}
	loc.Path, err = filepath.EvalSymlinks(loc.Path)
	if err != nil {
		return loc, invalid
	}
	info, err := os.Stat(loc.Path)
	if err != nil || !os.SameFile(original, info) {
		return loc, invalid
	}
	loc.File = info
	return loc, nil
}
