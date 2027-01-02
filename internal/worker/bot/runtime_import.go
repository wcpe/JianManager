package bot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/wcpe/JianManager/internal/platform/mcbotartifact"
)

// 节点授权只从启动配置读取。RPC 传入的摘要是核对条件，不能用来授予安装权限。
var ErrRuntimeUnapproved = errors.New("节点未批准该机器人制品")
var ErrRuntimeInvalid = errors.New("机器人制品校验未通过")

// InstallApprovedRuntime 仅切换已安装的引擎，沿用正式升级的互斥、就绪检查和回滚。
func (s *ShardedManager) InstallApprovedRuntime(ctx context.Context, version, digest string, size int64, src io.Reader) (bool, error) {
	if !mcbotartifact.Valid(version, digest, size) || s.approvedSHA256 != digest {
		return false, ErrRuntimeUnapproved
	}
	if !s.runtimeUpdate.TryLock() {
		return false, ErrRuntimeBusy
	}
	defer s.runtimeUpdate.Unlock()
	if s.runtimeBusy() {
		return false, ErrRuntimeBusy
	}
	path, err := s.runtimePath()
	if err != nil {
		return false, err
	}
	r := runtimeInstaller{path: path, inspect: inspectApprovedBuild, switchImage: s.switchRuntime}
	return r.installApproved(ctx, version, digest, size, src)
}

func (r runtimeInstaller) installApproved(ctx context.Context, version, digest string, size int64, src io.Reader) (bool, error) {
	original, err := os.Lstat(r.path)
	if err != nil || !original.Mode().IsRegular() || original.Size() <= 0 || original.Size() > binaryLimit {
		return false, ErrRuntimeInvalid
	}
	prev, err := imageDigest(r.path)
	if err != nil {
		return false, ErrReleaseChanged
	}
	f, err := os.CreateTemp(filepath.Dir(r.path), ".mcbot-import-*")
	if err != nil {
		return false, errors.New("无法暂存机器人制品")
	}
	staged := f.Name()
	defer os.Remove(staged)
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(src, size+1))
	syncErr := f.Sync()
	closeErr := f.Close()
	if copyErr != nil || syncErr != nil || closeErr != nil || n != size || hex.EncodeToString(h.Sum(nil)) != digest {
		return false, ErrRuntimeInvalid
	}
	build, err := r.inspect(staged)
	if err != nil || build.version != version {
		return false, ErrRuntimeInvalid
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if prev == digest {
		// 重放不能覆盖上一份可回滚的程序或改变当前分片代次。
		now, e := os.Lstat(r.path)
		if e != nil || !os.SameFile(original, now) || now.Mode() != original.Mode() {
			return false, ErrReleaseChanged
		}
		if current, e := imageDigest(r.path); e != nil || current != prev {
			return false, ErrReleaseChanged
		}
		return false, nil
	}
	if err := r.activate(ctx, staged, original, prev, digest); err != nil {
		return false, err
	}
	return true, nil
}
