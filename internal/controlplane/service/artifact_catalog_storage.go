package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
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

// catalogRepairStore 仅供 lost 目录资产的同摘要补传使用。普通读路径仍拒绝 lost，
// 防止带着失效状态的资产被登记或分发；恢复流程成功后才把状态复位 external。
func (s *AssetService) catalogRepairStore(a *model.Asset) (blobstore.Store, error) {
	if a.StorageBackend != model.AssetBackendS3 || a.StorageState != model.AssetStorageLost || a.StorageChannelID == 0 || s.storageChannels == nil {
		return nil, ErrCatalogAssetUnavailable
	}
	store, err := s.storageChannels.StoreForAsset(a)
	if err != nil || store.Kind() != blobstore.KindS3 {
		return nil, ErrCatalogAssetUnavailable
	}
	return store, nil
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
	// 读取与登记、删除、迁移共用摘要锁。Windows 不允许删除仍被打开的文件，
	// 若读取在锁外进行，删除可能先删掉数据库记录，再因文件句柄占用而留下孤儿文件。
	if a != nil && model.IsCatalogAssetType(a.Type) {
		defer lockCatalogBlob(a.SHA256)()
	}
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

// materializeCatalogBlobTracked 允许复用上次中断留下的正确目标，并返回本次是否尝试创建了目标。
// 非缺失错误一律停止，不能用覆盖掩盖损坏；调用方可据此只清理自己新上传的对象。
func materializeCatalogBlobTracked(ctx context.Context, store blobstore.Store, a *model.Asset, path string) (bool, error) {
	err := copyCheckedBlob(ctx, store, a, io.Discard)
	if !errors.Is(err, blobstore.ErrBlobNotFound) {
		return false, err
	}
	if err := blobstore.CreateFile(ctx, store, a.RelPath, path, a.Size); err != nil {
		return false, err
	}
	return true, copyCheckedBlob(ctx, store, a, io.Discard)
}

// materializeCatalogBlob 保留迁移服务的错误型调用约定。
func materializeCatalogBlob(ctx context.Context, store blobstore.Store, a *model.Asset, path string) error {
	_, err := materializeCatalogBlobTracked(ctx, store, a, path)
	return err
}

func (s *AssetService) ensureCatalogBlobTracked(a *model.Asset, tmpPath string) (blobstore.Store, bool, error) {
	store, err := s.catalogStore(a)
	created := false
	if err == nil {
		created, err = materializeCatalogBlobTracked(context.Background(), store, a, tmpPath)
	}
	if err != nil {
		if a.ID != 0 {
			s.unavailable.Store(a.ID, struct{}{})
		}
		if errors.Is(err, ErrChecksumMismatch) {
			return store, created, ErrChecksumMismatch
		}
		return store, created, ErrCatalogAssetUnavailable
	}
	s.unavailable.Delete(a.ID)
	return store, created, nil
}

func (s *AssetService) ensureCatalogBlob(a *model.Asset, tmpPath string) error {
	_, _, err := s.ensureCatalogBlobTracked(a, tmpPath)
	return err
}

// repairLostCatalogBlob 用同内容临时文件补回 lost 资产记录自述的 S3 渠道。
// 只有物理补传成功且数据库状态复位成功，目录才重新可用；状态写失败时尽力删除本次新对象。
func (s *AssetService) repairLostCatalogBlob(a *model.Asset, tmpPath string) error {
	store, err := s.catalogRepairStore(a)
	if err != nil {
		return err
	}
	created, err := materializeCatalogBlobTracked(context.Background(), store, a, tmpPath)
	if err != nil {
		if created {
			_ = store.Delete(context.Background(), a.RelPath)
		}
		if errors.Is(err, ErrChecksumMismatch) {
			return ErrChecksumMismatch
		}
		return ErrCatalogAssetUnavailable
	}
	result := s.db.Model(&model.Asset{}).
		Where("id = ? AND storage_backend = ? AND storage_channel_id = ? AND storage_state = ? AND sha256 = ?", a.ID, model.AssetBackendS3, a.StorageChannelID, model.AssetStorageLost, a.SHA256).
		Update("storage_state", model.AssetStorageExternal)
	if result.Error != nil || result.RowsAffected != 1 {
		if created {
			if derr := store.Delete(context.Background(), a.RelPath); derr != nil {
				slog.Warn("回滚 lost 制品补传失败", "asset", a.ID, "path", a.RelPath, "error", derr)
			}
		}
		if result.Error != nil {
			return fmt.Errorf("复位制品失效状态失败: %w", result.Error)
		}
		return ErrCatalogAssetUnavailable
	}
	a.StorageState = model.AssetStorageExternal
	s.unavailable.Delete(a.ID)
	return nil
}
