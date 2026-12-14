package worldbackup

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/wcpe/JianManager/proto/workerpb"
)

var (
	errPath    = errors.New("备份源不符合目录约束")
	errChanged = errors.New("备份源已改变")
)

// 清单按路径有序流式计算，避免为大量区块文件保留整份文件名和指纹表。
type manifest struct {
	files, bytes      int64
	content, metadata [sha256.Size]byte
}

type collector struct {
	ctx               context.Context
	dst               *os.Root
	content, metadata hash.Hash
	buf               []byte
	result            manifest
}

func stageOutside(workDir, scratch string) (string, error) {
	if !filepath.IsAbs(workDir) || !filepath.IsAbs(scratch) || filepath.Dir(workDir) == workDir {
		return "", errPath
	}
	for _, dir := range []string{workDir, scratch} {
		abs, err := filepath.EvalSymlinks(dir)
		if err != nil || abs != filepath.Clean(dir) {
			return "", errPath
		}
	}
	if rel, err := filepath.Rel(workDir, scratch); err == nil && filepath.IsLocal(rel) {
		return "", errPath
	}
	return os.MkdirTemp(scratch, ".world-backup-")
}

func collect(ctx context.Context, req *workerpb.CreateWorldBackupRequest, source string, dst *os.Root) (manifest, error) {
	c := collector{ctx: ctx, dst: dst, content: sha256.New(), metadata: sha256.New(), buf: make([]byte, 128<<10)}
	info, err := os.Lstat(source)
	if err != nil || !info.IsDir() {
		return manifest{}, errPath
	}
	root, err := os.OpenRoot(source)
	if err != nil {
		return manifest{}, errPath
	}
	defer root.Close()
	if actual, err := root.Lstat("."); err != nil || !os.SameFile(info, actual) {
		return manifest{}, errChanged
	}
	for i, group := range [][]string{req.WorldDirs, req.PluginDirs} {
		for _, dir := range group {
			if err := ctx.Err(); err != nil {
				return manifest{}, err
			}
			if err := c.selected(root, dir, i == 0); err != nil {
				return manifest{}, err
			}
		}
	}
	c.content.Sum(c.result.content[:0])
	c.metadata.Sum(c.result.metadata[:0])
	return c.result, nil
}

// 打开并固定每一级目录，逐段拒绝链接，同时检查打开前后是否仍指向同一目录。
func openChild(parent *os.Root, name string, info fs.FileInfo) (*os.Root, error) {
	if !info.IsDir() {
		return nil, errPath
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return nil, errChanged
	}
	actual, err := dir.Lstat(".")
	if err != nil || !os.SameFile(info, actual) {
		_ = dir.Close()
		return nil, errChanged
	}
	return dir, nil
}

func (c *collector) selected(root *os.Root, rel string, world bool) error {
	dir := root
	defer func() {
		if dir != root {
			_ = dir.Close()
		}
	}()
	var info fs.FileInfo
	for part := range strings.SplitSeq(rel, "/") {
		var err error
		info, err = dir.Lstat(part)
		if err != nil {
			return errPath
		}
		child, err := openChild(dir, part, info)
		if err != nil {
			return err
		}
		if dir != root {
			_ = dir.Close()
		}
		dir = child
	}
	if world {
		marker, err := dir.Lstat("level.dat")
		if err != nil || !marker.Mode().IsRegular() || marker.Size() == 0 {
			return errPath
		}
	}
	return c.walk(dir, rel, info)
}

func (c *collector) walk(dir *os.Root, rel string, info fs.FileInfo) error {
	if c.dst != nil {
		if err := c.dst.MkdirAll(filepath.FromSlash(rel), 0700); err != nil {
			return err
		}
	}
	fmt.Fprintf(c.content, "d%q\x00", rel)
	fmt.Fprintf(c.metadata, "%d %d\n", info.ModTime().UnixNano(), info.Mode())
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := c.ctx.Err(); err != nil {
			return err
		}
		name := e.Name()
		child := rel + "/" + name
		item, err := dir.Lstat(name)
		if err != nil {
			return errChanged
		}
		switch {
		case item.IsDir():
			sub, err := openChild(dir, name, item)
			if err != nil {
				return err
			}
			err = c.walk(sub, child, item)
			_ = sub.Close()
			if err != nil {
				return err
			}
		case item.Mode().IsRegular():
			if err := c.file(dir, name, child, item); err != nil {
				return err
			}
		default:
			return errPath
		}
	}
	if !unchanged(dir, ".", info) {
		return errChanged
	}
	return nil
}

func unchanged(dir *os.Root, name string, before fs.FileInfo) bool {
	after, err := dir.Lstat(name)
	return err == nil && os.SameFile(before, after) && before.Mode() == after.Mode() && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
}

func (c *collector) file(parent *os.Root, name, rel string, info fs.FileInfo) error {
	in, err := parent.Open(name)
	if err != nil {
		return errChanged
	}
	defer in.Close()
	opened, err := in.Stat()
	if err != nil || !os.SameFile(info, opened) || !unchanged(parent, name, info) {
		return errChanged
	}
	if !singleLink(in, opened) {
		return errPath
	}
	fmt.Fprintf(c.content, "f%q %d\x00", rel, info.Size())
	fmt.Fprintf(c.metadata, "%d %d\n", info.ModTime().UnixNano(), info.Mode())
	var out *os.File
	var target io.Writer = c.content
	if c.dst != nil {
		out, err = c.dst.OpenFile(filepath.FromSlash(rel), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		target = io.MultiWriter(out, c.content)
	}
	// 复制期间每个缓冲区都响应中断，按初始大小截断增长中的文件，避免追写无界。
	n, err := io.CopyBuffer(target, &contextReader{c.ctx, io.LimitReader(in, info.Size())}, c.buf)
	if out != nil {
		err = errors.Join(err, out.Close())
	}
	if err != nil {
		return err
	}
	if n != info.Size() || !unchanged(parent, name, info) {
		return errChanged
	}
	c.result.files++
	c.result.bytes += n
	return nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
