package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/database"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// 不同服务实例可能操作同一个数据根。只让同类型同摘要的发布和删除互相等待，
// 共享表的内部锁仅覆盖一次键的登记或删除。每次占用一个键，禁止嵌套占用或带着资格做内容校验。
var catalogWrites sync.Map

func (s *AssetService) reserveCatalogWrite(kind model.AssetType, digest string) func() {
	key := struct {
		root string
		kind model.AssetType
		sha  string
	}{s.root.Base(), kind, digest}
	done := make(chan struct{})
	for {
		other, busy := catalogWrites.LoadOrStore(key, done)
		if !busy {
			return sync.OnceFunc(func() {
				catalogWrites.Delete(key)
				close(done)
			})
		}
		<-other.(chan struct{})
	}
}

// linkCatalogFile 只在缺失时以硬链接发布已关闭的完整暂存文件。遇到已有路径交给调用方校验。
func (s *AssetService) linkCatalogFile(a *model.Asset, tmpPath string) (bool, error) {
	if !filepath.IsLocal(a.RelPath) {
		return false, ErrCatalogAssetUnavailable
	}
	root, err := os.OpenRoot(s.root.Base())
	if err != nil {
		return false, ErrCatalogAssetUnavailable
	}
	defer root.Close()
	if err := root.MkdirAll(filepath.Dir(a.RelPath), 0o755); err != nil {
		return false, ErrCatalogAssetUnavailable
	}
	err = root.Link(s.root.Rel(tmpPath), a.RelPath)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, ErrCatalogAssetUnavailable
	}
	return true, nil
}

func sameCatalogFile(before os.FileInfo, path string) bool {
	after, err := os.Lstat(path)
	return err == nil && os.SameFile(before, after) && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
}

func (s *AssetService) reuseCatalogAsset(a *model.Asset, tmpPath string, size int64, release func()) (*model.Asset, error) {
	if size != a.Size {
		s.markCatalogUnavailable(a.ID)
		return nil, ErrChecksumMismatch
	}
	published, err := s.linkCatalogFile(a, tmpPath)
	if err != nil {
		return nil, err
	}
	if !published {
		release()
		info, err := s.checkCatalogFile(context.Background(), a, true)
		release = s.reserveCatalogWrite(a.Type, a.SHA256)
		defer release()
		if err != nil {
			return nil, err
		}
		if !sameCatalogFile(info, s.AbsPath(a)) {
			err = ErrCatalogAssetUnavailable
		}
		if err != nil {
			// 只有本次确认现存对象有异常时记账，不能把锁或参数校验失败当成内容不可用。
			s.markCatalogUnavailable(a.ID)
			return nil, err
		}
	}
	var result *model.Asset
	err = database.WithLockedAsset(s.db, a.ID, func(tx *gorm.DB, current *model.Asset) error {
		if !sameCatalogAsset(a, current) {
			return ErrCatalogAssetUnavailable
		}
		now := time.Now()
		current.LastUsedAt = &now
		result = current
		return tx.Model(current).Update("last_used_at", &now).Error
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrAssetNotFound
	}
	if err != nil {
		return nil, err
	}
	s.markCatalogHealthy(a.ID)
	return result, nil
}

func sameCatalogAsset(a, b *model.Asset) bool {
	return a.ID == b.ID && a.Type == b.Type && a.SHA256 == b.SHA256 && a.Size == b.Size && a.RelPath == b.RelPath &&
		a.StorageState == b.StorageState && a.StorageBackend == b.StorageBackend && a.StorageChannelID == b.StorageChannelID
}

type catalogHealthKey struct {
	root string
	id   uint
}

type catalogHealthState struct {
	revision      uint64
	lastResultSeq uint64
	unavailable   bool
	checks        map[*catalogCheck]struct{}
}

type catalogCheck struct {
	key      catalogHealthKey
	state    *catalogHealthState
	seq      uint64
	revision uint64
	full     bool
}

// 进程内可用性视图只做短临界的内存操作；读取文件和数据库都在锁外。
var catalogHealth = struct {
	sync.Mutex
	seq    uint64
	states map[catalogHealthKey]*catalogHealthState
}{states: map[catalogHealthKey]*catalogHealthState{}}

func (s *AssetService) healthKey(id uint) catalogHealthKey {
	root := ""
	if s.root != nil {
		root = s.root.Base()
	}
	return catalogHealthKey{root: root, id: id}
}

func beginCatalogCheck(key catalogHealthKey, full bool) *catalogCheck {
	catalogHealth.Lock()
	defer catalogHealth.Unlock()
	st := catalogHealth.states[key]
	if st == nil {
		st = &catalogHealthState{}
		catalogHealth.states[key] = st
	}
	catalogHealth.seq++
	check := &catalogCheck{key: key, state: st, seq: catalogHealth.seq, revision: st.revision, full: full}
	if st.unavailable || len(st.checks) > 0 {
		check.full = true
	}
	if st.checks == nil {
		st.checks = map[*catalogCheck]struct{}{}
	}
	st.checks[check] = struct{}{}
	return check
}

func finishCatalogCheck(check *catalogCheck, err error, canceled bool) {
	catalogHealth.Lock()
	defer catalogHealth.Unlock()
	st := check.state
	delete(st.checks, check)
	if !canceled && catalogHealth.states[check.key] == st && st.revision == check.revision && check.seq >= st.lastResultSeq {
		st.unavailable = err != nil
		st.lastResultSeq = check.seq
	}
	if catalogHealth.states[check.key] == st && !st.unavailable && len(st.checks) == 0 {
		delete(catalogHealth.states, check.key)
	}
}

func markCatalogHealthy(key catalogHealthKey) {
	catalogHealth.Lock()
	defer catalogHealth.Unlock()
	catalogHealth.seq++
	st := catalogHealth.states[key]
	if st == nil {
		st = &catalogHealthState{}
		catalogHealth.states[key] = st
	}
	st.revision++
	st.lastResultSeq = catalogHealth.seq
	st.unavailable = false
	if len(st.checks) == 0 {
		delete(catalogHealth.states, key)
	}
}

func markCatalogUnavailable(key catalogHealthKey) {
	catalogHealth.Lock()
	defer catalogHealth.Unlock()
	catalogHealth.seq++
	st := catalogHealth.states[key]
	if st == nil {
		st = &catalogHealthState{}
		catalogHealth.states[key] = st
	}
	st.revision++
	st.lastResultSeq = catalogHealth.seq
	st.unavailable = true
}

func forgetCatalogAsset(key catalogHealthKey) {
	catalogHealth.Lock()
	defer catalogHealth.Unlock()
	catalogHealth.seq++
	if st := catalogHealth.states[key]; st != nil {
		st.revision++
		delete(catalogHealth.states, key)
	}
}

func (s *AssetService) markCatalogHealthy(id uint) {
	markCatalogHealthy(s.healthKey(id))
}

func (s *AssetService) markCatalogUnavailable(id uint) {
	markCatalogUnavailable(s.healthKey(id))
}

func (s *AssetService) forgetCatalogAsset(id uint) {
	forgetCatalogAsset(s.healthKey(id))
}

func (s *AssetService) unavailableCatalogAssets(assetID uint) []uint {
	key := s.healthKey(0)
	catalogHealth.Lock()
	defer catalogHealth.Unlock()
	var ids []uint
	for k, st := range catalogHealth.states {
		if k.root == key.root && st.unavailable && (assetID == 0 || k.id == assetID) {
			ids = append(ids, k.id)
		}
	}
	return ids
}

// checkCatalogFile 在锁外校验文件。显式写入或删除会推进修订号，使旧检查不能覆盖新状态。
// 冷启动通常只检查元数据；发现过异常或已有并发校验时必须比对摘要才能宣告恢复。
func (s *AssetService) checkCatalogFile(ctx context.Context, a *model.Asset, full bool) (os.FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	check := beginCatalogCheck(s.healthKey(a.ID), full)
	info, err := s.inspectCatalogFile(ctx, a, check.full)
	if ctx.Err() != nil {
		finishCatalogCheck(check, nil, true)
		return nil, ctx.Err()
	}
	finishCatalogCheck(check, err, false)
	return info, err
}

func (s *AssetService) inspectCatalogFile(ctx context.Context, a *model.Asset, full bool) (os.FileInfo, error) {
	if s.root == nil || !filepath.IsLocal(a.RelPath) {
		return nil, ErrCatalogAssetUnavailable
	}
	root, err := os.OpenRoot(s.root.Base())
	if err != nil {
		return nil, ErrCatalogAssetUnavailable
	}
	defer root.Close()
	info, err := root.Lstat(a.RelPath)
	if err != nil || !info.Mode().IsRegular() {
		return nil, ErrCatalogAssetUnavailable
	}
	if full {
		return info, verifyCatalogFile(ctx, root, a, info)
	}
	if info.Size() != a.Size {
		return nil, ErrChecksumMismatch
	}
	return info, nil
}

// verifyCatalogFile 只复用已验证的普通文件。前后核对文件身份，防止校验期间路径被替换。
func verifyCatalogFile(ctx context.Context, root *os.Root, a *model.Asset, before os.FileInfo) error {
	if !before.Mode().IsRegular() {
		return ErrCatalogAssetUnavailable
	}
	if before.Size() != a.Size {
		return ErrChecksumMismatch
	}
	file, err := root.Open(a.RelPath)
	if err != nil {
		return ErrCatalogAssetUnavailable
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(before, opened) {
		return ErrCatalogAssetUnavailable
	}
	hash := sha256.New()
	written, err := io.Copy(hash, file)
	if err != nil {
		return ErrCatalogAssetUnavailable
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	after, err := root.Lstat(a.RelPath)
	if err != nil || !os.SameFile(opened, after) || after.Size() != opened.Size() || !after.ModTime().Equal(opened.ModTime()) {
		return ErrCatalogAssetUnavailable
	}
	if written != a.Size || hex.EncodeToString(hash.Sum(nil)) != a.SHA256 {
		return ErrChecksumMismatch
	}
	return nil
}
