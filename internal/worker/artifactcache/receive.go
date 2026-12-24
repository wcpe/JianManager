package artifactcache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

// ErrIntegrity 表示下发内容不符合声明的长度或摘要。
var ErrIntegrity = errors.New("制品内容不匹配")

// Receive 在缓存分片内接收流，核对通过前不改动已有条目。重新分发也能修复损坏的缓存副本。
func (c *Cache) Receive(ctx context.Context, sha string, meta Meta, write func(io.Writer) error) error {
	if !validSHA(sha) || meta.Size <= 0 {
		return ErrIntegrity
	}
	if cap := c.Cap(); cap > 0 && meta.Size > cap {
		return errors.New("制品超过缓存容量")
	}
	path := c.blobPath(sha)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".receive-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	h := sha256.New()
	err = write(io.MultiWriter(file, h))
	stat, statErr := file.Stat()
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if statErr != nil {
		return statErr
	}
	if closeErr != nil {
		return closeErr
	}
	if stat.Size() != meta.Size || hex.EncodeToString(h.Sum(nil)) != sha {
		return ErrIntegrity
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	meta.CachedAt = time.Now()
	meta.LastUsedAt = meta.CachedAt
	if old, ok := c.readMeta(sha); ok {
		// 目录分发不能破坏旧下载器按核心坐标反查的索引。
		meta.CoreKey = old.CoreKey
		meta.CachedAt = old.CachedAt
	}
	if err := c.writeMeta(sha, meta); err != nil {
		return err
	}
	if err := c.EnforceCap(); err != nil {
		return err
	}
	_, err = os.Stat(path)
	return err
}
