package grpc

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"github.com/wcpe/JianManager/internal/platform/pluginconfig"
)

// Walk components one at a time. os.Root alone allows symlinks that happen to
// stay in the root, whereas plugin declarations must name the actual file.
func pluginDir(base, rel string, create bool) (*os.Root, error) {
	info, err := os.Lstat(base)
	if err != nil || !info.IsDir() {
		return nil, pluginconfig.ErrForbidden
	}
	dir, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	for part := range strings.SplitSeq(rel, "/") {
		next, err := dir.Lstat(part)
		if create && errors.Is(err, fs.ErrNotExist) {
			if err = dir.Mkdir(part, 0700); err == nil || errors.Is(err, fs.ErrExist) {
				next, err = dir.Lstat(part)
			}
		}
		if err != nil || !next.IsDir() {
			dir.Close()
			return nil, pluginconfig.ErrForbidden
		}
		child, err := dir.OpenRoot(part)
		dir.Close()
		if err != nil {
			return nil, err
		}
		current, err := child.Stat(".")
		if err != nil || !os.SameFile(next, current) {
			child.Close()
			return nil, pluginconfig.ErrChanged
		}
		dir = child
	}
	return dir, nil
}

type pluginSnapshot struct {
	info  fs.FileInfo
	raw   []byte
	token string
}

func readPluginFile(dir *os.Root, file, generation, relative string) (pluginSnapshot, error) {
	var z pluginSnapshot
	info, err := dir.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > gitopsconfig.MaxFileBytes {
		return z, pluginconfig.ErrForbidden
	}
	f, err := dir.Open(file)
	if err != nil {
		return z, err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || !sameSampleFile(before, info) {
		return z, pluginconfig.ErrChanged
	}
	data, err := io.ReadAll(io.LimitReader(f, gitopsconfig.MaxFileBytes+1))
	if err != nil || int64(len(data)) != info.Size() {
		return z, pluginconfig.ErrChanged
	}
	after, err := dir.Lstat(file)
	if err != nil || !sameSampleFile(info, after) {
		return z, pluginconfig.ErrChanged
	}
	// Do not expose unsalted fingerprints of site-specific configuration.
	mac := hmac.New(sha256.New, []byte(sampleBootID))
	fmt.Fprintf(mac, "%s\x00%s\x00%d\x00%d\x00", generation, relative, info.ModTime().UnixNano(), info.Mode())
	mac.Write(data)
	return pluginSnapshot{info: info, raw: data, token: hex.EncodeToString(mac.Sum(nil))}, nil // privacy-guard:allow generic-secret-assign，HMAC 加盐快照摘要，不是凭据
}
func writePluginExclusive(dir *os.Root, name string, content []byte, perm fs.FileMode) error {
	f, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(content); err == nil {
		err = f.Chmod(perm)
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		_ = dir.Remove(name)
	}
	return err
}

func replacePluginFile(base, generation, rel string, expected pluginSnapshot, next []byte, valid func() bool) error {
	dir, err := pluginDir(base, path.Dir(rel), false)
	if err != nil {
		return err
	}
	defer dir.Close()
	tmp := ".jm-" + uuid.NewString() + ".tmp"
	if err = writePluginExclusive(dir, tmp, next, expected.info.Mode().Perm()); err != nil {
		return err
	}
	defer dir.Remove(tmp)
	current, err := readPluginFile(dir, path.Base(rel), generation, rel)
	if err != nil || !sameSampleFile(current.info, expected.info) || !bytes.Equal(current.raw, expected.raw) || !valid() {
		return pluginconfig.ErrChanged
	}
	return dir.Rename(tmp, path.Base(rel))
}

type pluginJob struct {
	plan       pluginconfig.Plan
	before     pluginSnapshot
	projection pluginconfig.Projection
	written    *pluginSnapshot
}

func (s *Server) backupPlugins(base, instance string, jobs []pluginJob) (string, error) {
	if s.root == nil {
		return "", pluginconfig.ErrForbidden
	}
	backup := "var/plugin-config-backups/" + pluginconfig.Digest([]byte(instance))
	rel, err := filepath.Rel(base, filepath.Join(s.root.Base(), filepath.FromSlash(backup)))
	if err != nil || filepath.IsLocal(rel) {
		return "", pluginconfig.ErrForbidden
	}
	parent, err := pluginDir(s.root.Base(), backup, true)
	if err != nil {
		return "", err
	}
	defer parent.Close()
	id := uuid.NewString()
	if err = parent.Mkdir(id, 0700); err != nil {
		return "", err
	}
	dir, err := parent.OpenRoot(id)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	for _, j := range jobs {
		if len(j.projection.Changed) == 0 {
			continue
		}
		name := pluginconfig.Digest([]byte(j.plan.Path)) + ".bak"
		if err = writePluginExclusive(dir, name, j.before.raw, 0600); err != nil {
			return "", err
		}
	}
	return id, nil
}
func pluginFile(base, gen, rel string) (pluginSnapshot, error) {
	dir, err := pluginDir(base, path.Dir(rel), false)
	if err != nil {
		return pluginSnapshot{}, err
	}
	defer dir.Close()
	return readPluginFile(dir, path.Base(rel), gen, rel)
}

// On partial failure only restore files still identical to the versions we
// wrote. A subsequent operator edit wins even while compensating the batch.
func restorePlugins(base, gen string, jobs []pluginJob, valid func() bool) bool {
	ok := true
	for i := len(jobs) - 1; i >= 0; i-- {
		j := &jobs[i]
		if j.written == nil {
			continue
		}
		if err := replacePluginFile(base, gen, j.plan.Path, *j.written, j.before.raw, valid); err != nil {
			ok = false
			continue
		}
		got, err := pluginFile(base, gen, j.plan.Path)
		if err != nil || !bytes.Equal(got.raw, j.before.raw) {
			ok = false
		}
	}
	return ok
}
