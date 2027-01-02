package bot

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

const runtimeReadyTimeout = 25 * time.Second

// RuntimeRequest 不包含地址或路径。只有确认过的稳定版可进入更新流程。
type RuntimeRequest struct {
	Update  bool
	Version string
	SHA256  string
}

// ManageRuntime 在分片管理器内处理本地程序更新，保留管理器和现有事件订阅。
func (s *ShardedManager) ManageRuntime(ctx context.Context, client *http.Client, req RuntimeRequest) (RuntimeInfo, error) {
	if req.Update {
		if !s.runtimeUpdate.TryLock() {
			return RuntimeInfo{}, ErrRuntimeBusy
		}
		defer s.runtimeUpdate.Unlock()
	}
	path, err := s.runtimePath()
	if err != nil {
		return RuntimeInfo{}, err
	}
	release := runtimeInstaller{
		path: path, client: client, inspect: inspectRuntimeImage, busy: s.runtimeBusy,
		switchImage: s.switchRuntime,
	}
	return release.manage(ctx, req)
}

func (s *ShardedManager) runtimePath() (string, error) {
	if len(s.shards) == 0 || s.shards[0].binaryPath == "" {
		return "", errors.New("此节点未配置 mcbot")
	}
	path, err := exec.LookPath(s.shards[0].binaryPath)
	if err != nil {
		return "", errors.New("找不到已安装的 mcbot")
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return "", errors.New("无法定位本机 mcbot")
	}
	return path, nil
}

type runtimeInstaller struct {
	path        string
	client      *http.Client
	inspect     func(string) (runtimeBuild, error)
	busy        func() bool
	switchImage func(context.Context, func(stop func(), start func() error) error) error
}

func (r runtimeInstaller) manage(ctx context.Context, req RuntimeRequest) (RuntimeInfo, error) {
	var info RuntimeInfo
	original, err := os.Lstat(r.path)
	if err != nil || !original.Mode().IsRegular() || original.Size() <= 0 || original.Size() > binaryLimit {
		return info, errors.New("待更新的 mcbot 必须是已安装的普通文件")
	}
	installed, err := r.inspect(r.path)
	if err != nil {
		return info, err
	}
	tag, asset, err := latestRuntime(ctx, r.client)
	if err != nil {
		return info, err
	}
	current := installed.version
	info = RuntimeInfo{CurrentVersion: current, LatestVersion: tag, SHA256: asset.Digest,
		Platform: runtime.GOOS + "/" + runtime.GOARCH, UpdateAvailable: newerRuntime(tag, current), Busy: r.busy()}
	_, pseudo := runtimePseudoBase(current)
	if info.UpdateAvailable && pseudo != "" {
		info.UpdateAvailable, err = includesRuntimeCommit(ctx, r.client, installed.revision, tag)
		if err != nil {
			return info, err
		}
	}
	if !req.Update {
		return info, nil
	}
	if tag != req.Version || asset.Digest != req.SHA256 {
		return info, ErrReleaseChanged
	}
	prev, err := imageDigest(r.path)
	if err != nil {
		return info, errors.New("无法校验已安装的 mcbot")
	}
	if current == tag && prev == asset.Digest {
		return info, nil
	}
	if !info.UpdateAvailable {
		return info, errors.New("不能降级或替换摘要不同的同版本程序")
	}
	if info.Busy {
		return info, ErrRuntimeBusy
	}
	staged, err := stageRuntime(ctx, r.client, r.path, tag, asset)
	if err != nil {
		return info, err
	}
	defer os.Remove(staged)
	candidate, err := r.inspect(staged)
	if err != nil || candidate.version != tag {
		return info, errors.New("下载的 mcbot 与确认的发行版或平台不符")
	}
	// 再核对下载文件本身的构建提交，防止标签与制品实际内容不一致。
	if pseudo != "" {
		ok, err := includesRuntimeCommit(ctx, r.client, installed.revision, candidate.revision)
		if err != nil {
			return info, err
		}
		if !ok {
			return info, errors.New("候选 mcbot 未包含当前构建提交，未切换版本")
		}
	}
	err = r.activate(ctx, staged, original, prev, asset.Digest)
	if err != nil {
		return info, err
	}
	info.Updated = true
	info.CurrentVersion = tag
	info.UpdateAvailable = false
	return info, nil
}

// 在空闲门禁内复核原文件与候选制品，校验失败时不停止现有分片。
func (r runtimeInstaller) activate(ctx context.Context, staged string, original os.FileInfo, prev, expected string) error {
	if err := os.Chmod(staged, original.Mode().Perm()); err != nil {
		return errors.New("无法保留 mcbot 文件权限")
	}
	return r.switchImage(ctx, func(stop func(), start func() error) error {
		now, err := os.Lstat(r.path)
		if err != nil || !os.SameFile(original, now) || now.Mode() != original.Mode() {
			return ErrReleaseChanged
		}
		digest, err := imageDigest(r.path)
		if err != nil || digest != prev {
			return ErrReleaseChanged
		}
		candidate, err := os.Lstat(staged)
		if err != nil || !candidate.Mode().IsRegular() || candidate.Size() <= 0 || candidate.Size() > binaryLimit {
			return ErrReleaseChanged
		}
		if digest, err = imageDigest(staged); err != nil || digest != expected {
			return ErrReleaseChanged
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		return replaceRuntime(r.path, staged, stop, start)
	})
}

// 文件替换和备份均在安装目录中完成。旧文件存在可恢复的硬链接后才停止分片。
func replaceRuntime(path, staged string, stop func(), start func() error) error {
	backup := path + ".previous"
	pending := staged + ".previous"
	if err := os.Link(path, pending); err != nil {
		return errors.New("无法创建 mcbot 回滚副本，未切换版本")
	}
	defer os.Remove(pending)
	if err := os.Rename(pending, backup); err != nil {
		return errors.New("无法保存 mcbot 回滚副本，未切换版本")
	}
	stop()
	if err := os.Rename(staged, path); err != nil {
		if start() != nil {
			return errors.New("替换失败，原程序仍在但未能重新就绪")
		}
		return errors.New("替换失败，原程序已重新就绪")
	}
	if start() == nil {
		return nil
	}
	stop()
	if err := os.Rename(backup, path); err != nil {
		return errors.New("新版未就绪且回滚失败，原程序已保留在同目录的 .previous 备份")
	}
	if start() != nil {
		return errors.New("已恢复原 mcbot 文件，但分片未能重新就绪")
	}
	return errors.New("新版 mcbot 未就绪，已回滚并验证原版本可用")
}

func (s *ShardedManager) runtimeBusy() bool {
	for _, sh := range s.shards {
		sh.mu.Lock()
		busy := sh.starting || sh.stopping || sh.hasDesiredRunningLocked() || sh.capacity.ActiveBots > 0 || sh.capacity.ConnectingBots > 0 || len(sh.pending) > 0 || (sh.running && !sh.capacity.Ready)
		sh.mu.Unlock()
		if busy {
			return true
		}
	}
	return false
}

// 只在真正要切换时排他。已经提交的批次不会被抢断，状态不明时不猜测空闲。
func (s *ShardedManager) switchRuntime(ctx context.Context, change func(func(), func() error) error) error {
	if !s.runtimeGate.TryLock() {
		return ErrRuntimeBusy
	}
	defer s.runtimeGate.Unlock()
	if s.rootCtx.Err() != nil || s.runtimeBusy() {
		return ErrRuntimeBusy
	}
	for i, sh := range s.shards {
		if !sh.IsRunning() {
			continue
		}
		snapshotCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		result, err := sh.RequestFleetSnapshot(snapshotCtx, fmt.Sprintf("runtime-check-%d-%d", i, time.Now().UnixNano()))
		cancel()
		if err != nil || result == nil {
			return ErrRuntimeBusy
		}
		for _, bot := range result.Bots {
			switch bot.Status {
			case "stopped", "disconnected", "failed", "kicked":
			default:
				return ErrRuntimeBusy
			}
		}
	}
	if s.runtimeBusy() {
		return ErrRuntimeBusy
	}
	return change(s.stopRuntimeShards, s.startRuntimeShards)
}

func (s *ShardedManager) stopRuntimeShards() {
	for i, sh := range s.shards {
		sh.Stop()
		s.mu.Lock()
		cancel := s.shardCancels[i]
		s.shardCancels[i] = nil
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
}

// 切换开始后客户端断开也要完成就绪验证或回滚。逐片复用正常的握手和容量代次。
func (s *ShardedManager) startRuntimeShards() error {
	ctx, cancel := context.WithTimeout(s.rootCtx, runtimeReadyTimeout)
	defer cancel()
	for i, sh := range s.shards {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.launchShard(i); err != nil {
			return err
		}
		if err := sh.WaitReady(ctx); err != nil {
			return err
		}
		s.recordShardReady(i)
	}
	if !s.CapacitySnapshot().Ready {
		return ErrRuntimeBusy
	}
	return nil
}
