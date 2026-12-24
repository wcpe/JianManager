package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"sync"

	"github.com/wcpe/JianManager/internal/controlplane/blobstore"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// 同一内容从去重查询到物理落位、删除清理、迁移切换互斥；按摘要分片，不持有数据库锁做网络读写。
var catalogBlobLocks [256]sync.Mutex

func lockCatalogBlob(digest string) func() {
	var b [1]byte
	if len(digest) >= 2 {
		_, _ = hex.Decode(b[:], []byte(digest[:2]))
	}
	mu := &catalogBlobLocks[b[0]]
	mu.Lock()
	return mu.Unlock
}

func (s *AssetService) catalogStore(a *model.Asset) (blobstore.Store, error) {
	if a.Size <= 0 || a.RelPath == "" || !model.IsCatalogAssetType(a.Type) {
		return nil, ErrCatalogAssetUnavailable
	}
	if a.StorageBackend == model.AssetBackendLocal && a.StorageState == model.AssetStorageHot {
		return blobstore.NewLocal(s.root)
	}
	if a.StorageBackend == model.AssetBackendS3 && a.StorageState == model.AssetStorageExternal && a.StorageChannelID > 0 && s.storageChannels != nil {
		store, err := s.storageChannels.StoreForAsset(a)
		if err == nil && store.Kind() == blobstore.KindS3 {
			return store, nil
		}
	}
	return nil, ErrCatalogAssetUnavailable
}

// copyCheckedBlob 将摘要和长度绑定到同一次读流；调用方在本函数成功前不得发布写入结果。
func copyCheckedBlob(ctx context.Context, store blobstore.Store, a *model.Asset, dst io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r, err := store.Open(ctx, a.RelPath)
	if err != nil {
		return err
	}
	defer r.Close()
	if file, ok := r.(*os.File); ok {
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			return ErrCatalogAssetUnavailable
		}
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(h, dst), io.LimitReader(r, a.Size+1))
	if err != nil {
		return err
	}
	if n != a.Size || hex.EncodeToString(h.Sum(nil)) != a.SHA256 {
		return ErrChecksumMismatch
	}
	return ctx.Err()
}

func (s *AssetService) readCatalogBlob(ctx context.Context, a *model.Asset, dst io.Writer) error {
	store, err := s.catalogStore(a)
	if err == nil {
		err = copyCheckedBlob(ctx, store, a, dst)
	}
	if err == nil {
		s.unavailable.Delete(a.ID)
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, ErrCatalogNodeUnsupported) || errors.Is(err, ErrCatalogDistribution) {
		return err
	}
	s.unavailable.Store(a.ID, struct{}{})
	if errors.Is(err, ErrChecksumMismatch) {
		return ErrChecksumMismatch
	}
	return ErrCatalogAssetUnavailable
}

// materializeCatalogBlob 允许复用上次中断留下的正确目标。非缺失错误一律停止，不能用覆盖掩盖损坏。
func materializeCatalogBlob(ctx context.Context, store blobstore.Store, a *model.Asset, path string) error {
	err := copyCheckedBlob(ctx, store, a, io.Discard)
	if !errors.Is(err, blobstore.ErrBlobNotFound) {
		return err
	}
	if err := blobstore.CreateFile(ctx, store, a.RelPath, path, a.Size); err != nil {
		return err
	}
	return copyCheckedBlob(ctx, store, a, io.Discard)
}

func (s *AssetService) ensureCatalogBlob(a *model.Asset, tmpPath string) error {
	store, err := s.catalogStore(a)
	if err == nil {
		err = materializeCatalogBlob(context.Background(), store, a, tmpPath)
	}
	if err != nil {
		if a.ID != 0 {
			s.unavailable.Store(a.ID, struct{}{})
		}
		if errors.Is(err, ErrChecksumMismatch) {
			return ErrChecksumMismatch
		}
		return ErrCatalogAssetUnavailable
	}
	s.unavailable.Delete(a.ID)
	return nil
}
