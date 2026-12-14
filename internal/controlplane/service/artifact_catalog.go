package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/database"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

var (
	// ErrInvalidCatalogRequest 表示登记或筛选字段不符合目录约定。
	ErrInvalidCatalogRequest = errors.New("无效的制品版本参数")
	// ErrCatalogAssetType 表示资产的实际类型与登记类型不符。
	ErrCatalogAssetType = errors.New("资产类型不匹配")
	// ErrCatalogAssetUnavailable 表示存储后端、状态或本地内容不可用。
	ErrCatalogAssetUnavailable = errors.New("资产缺失、存储状态异常或不支持该存储后端")
	// ErrCatalogVersionConflict 表示该版本已经绑定了其他内容。
	ErrCatalogVersionConflict = errors.New("版本已登记为不同内容")

	catalogKey     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	catalogVersion = regexp.MustCompile(`^[!-~]([ -~]{0,126}[!-~])?$`)
)

// CatalogRegister 只接受现有资产及其预期摘要，不允许从请求指定位置取文件。
type CatalogRegister struct {
	AssetID    uint            `json:"assetId"`
	Type       model.AssetType `json:"type"`
	PackageKey string          `json:"packageKey"`
	SourceKey  string          `json:"sourceKey"`
	Version    string          `json:"version"`
	SHA256     string          `json:"sha256"`
}

// CatalogEntry 只公开目录所需元数据，未登记项的版本主键为空。
type CatalogEntry struct {
	CatalogRegister
	ID             *uint     `json:"id"`
	AssetName      string    `json:"assetName"`
	Filename       string    `json:"filename"`
	Size           int64     `json:"size"`
	State          string    `json:"state"`
	ReferenceCount int64     `json:"referenceCount"`
	CreatedAt      time.Time `json:"createdAt"`
}

// CatalogFilter 指定服务端目录的分页与筛选条件。
type CatalogFilter = database.CatalogFilter

// CatalogPage 返回经过状态过滤的条目及总数。
type CatalogPage struct {
	Items    []CatalogEntry `json:"items"`
	Total    int64          `json:"total"`
	Page     int            `json:"page"`
	PageSize int            `json:"pageSize"`
}

// CatalogReferences 各计数描述不同的关系，不能相加推算实例台数。
type CatalogReferences struct {
	LegacyRefCount   int   `json:"legacyRefCount"`
	CurrentBindings  int64 `json:"currentBindings"`
	RollbackBindings int64 `json:"rollbackBindings"`
	CatalogVersions  int   `json:"catalogVersions"`
}

// CatalogDetail 展示该资产的全部正式登记及已知引用。
type CatalogDetail struct {
	AssetID    uint              `json:"assetId"`
	Versions   []CatalogEntry    `json:"versions"`
	References CatalogReferences `json:"references"`
}

// ArtifactCatalogService 把服务端版本绑定到既有本地资产，不改变物理存储或探针选版。
type ArtifactCatalogService struct {
	assets *AssetService
	// 只缓存启动检查和实际校验发现的异常，避免列表逐行访问磁盘或改写原资产状态。
	unavailable sync.Map
}

// NewArtifactCatalogService 共享既有资产服务的数据根与数据库连接。
func NewArtifactCatalogService(assets *AssetService) *ArtifactCatalogService {
	return &ArtifactCatalogService{assets: assets}
}

// CheckLocalAssets 启动时按主键分批核对本地文件是否存在，重启后重新建立可用性视图。
// 每批查询返回后才访问文件系统，大文件的摘要只在正式登记时计算。
func (s *ArtifactCatalogService) CheckLocalAssets(ctx context.Context) error {
	var assets []model.Asset
	return s.assets.db.WithContext(ctx).Select("id", "rel_path", "size").
		Where("type IN ? AND storage_backend = ? AND storage_state = ?", []model.AssetType{model.AssetTypeCore, model.AssetTypePlugin}, model.AssetBackendLocal, model.AssetStorageHot).
		FindInBatches(&assets, 256, func(_ *gorm.DB, _ int) error {
			for i := range assets {
				if err := ctx.Err(); err != nil {
					return err
				}
				a := &assets[i]
				info, err := os.Stat(s.assets.AbsPath(a))
				if err != nil || !info.Mode().IsRegular() || info.Size() != a.Size {
					s.unavailable.Store(a.ID, struct{}{})
				}
			}
			return nil
		}).Error
}

func (s *ArtifactCatalogService) verify(ctx context.Context, a *model.Asset) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if a.StorageBackend != model.AssetBackendLocal || a.StorageState != model.AssetStorageHot || a.Size <= 0 || a.RelPath == "" {
		return ErrCatalogAssetUnavailable
	}
	f, err := os.Open(s.assets.AbsPath(a))
	if err != nil {
		return ErrCatalogAssetUnavailable
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() {
		return ErrCatalogAssetUnavailable
	}
	h := sha256.New()
	written, err := io.Copy(h, f)
	if err != nil {
		return ErrCatalogAssetUnavailable
	}
	if written != a.Size || hex.EncodeToString(h.Sum(nil)) != a.SHA256 {
		return ErrChecksumMismatch
	}
	return ctx.Err()
}

// Register 先校验本地字节，再复核资产身份并写入不可变版本。第二个返回值表示本次是否新增。
func (s *ArtifactCatalogService) Register(ctx context.Context, req CatalogRegister, userID uint) (*CatalogEntry, bool, error) {
	if req.AssetID == 0 || !model.IsCatalogAssetType(req.Type) || !catalogKey.MatchString(req.PackageKey) || !catalogKey.MatchString(req.SourceKey) || !catalogVersion.MatchString(req.Version) || len(req.SHA256) != 64 {
		return nil, false, ErrInvalidCatalogRequest
	}
	if _, err := hex.DecodeString(req.SHA256); err != nil {
		return nil, false, ErrInvalidCatalogRequest
	}
	req.SHA256 = strings.ToLower(req.SHA256)
	db := s.assets.db.WithContext(ctx)
	var a model.Asset
	if err := db.First(&a, req.AssetID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			err = ErrAssetNotFound
		}
		return nil, false, err
	}
	if a.Type != req.Type {
		return nil, false, ErrCatalogAssetType
	}
	if a.SHA256 != req.SHA256 {
		return nil, false, ErrChecksumMismatch
	}
	if err := s.verify(ctx, &a); err != nil {
		if a.StorageBackend == model.AssetBackendLocal && a.StorageState == model.AssetStorageHot && a.Size > 0 && a.RelPath != "" && ctx.Err() == nil {
			s.unavailable.Store(a.ID, struct{}{})
		}
		return nil, false, err
	}
	versionDigest := model.IdentityDigest(req.Version)
	version := model.ArtifactCatalogVersion{Type: req.Type, PackageKey: req.PackageKey, SourceKey: req.SourceKey, Version: model.CatalogVersionText(req.Version), VersionDigest: versionDigest, AssetID: a.ID, SHA256: req.SHA256, Registration: "manual", CreatedBy: userID}
	err := database.WithLockedAsset(db, a.ID, func(tx *gorm.DB, current *model.Asset) error {
		if current.Type != a.Type || current.SHA256 != a.SHA256 || current.Size != a.Size || current.StorageState != a.StorageState || current.StorageBackend != a.StorageBackend || current.RelPath != a.RelPath || current.StorageChannelID != a.StorageChannelID {
			return ErrCatalogAssetUnavailable
		}
		return tx.Create(&version).Error
	})
	fresh := err == nil
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, ErrAssetNotFound
	}
	if isUniqueViolation(err) {
		// 冲突事务已释放，重新读取胜出的记录，避免复用旧快照或误更新登记人。
		// 按摘要精确匹配与唯一键同口径：版本原文逐字节身份由应用层摘要保证，不依赖列排序规则。
		var winner model.ArtifactCatalogVersion
		err = db.Where("type = ? AND package_key = ? AND source_key = ? AND version_digest = ?", req.Type, req.PackageKey, req.SourceKey, versionDigest).Take(&winner).Error
		if err == nil && winner.SHA256 != req.SHA256 {
			return nil, false, ErrCatalogVersionConflict
		}
		version = winner
	}
	if err != nil {
		return nil, false, err
	}
	s.unavailable.Delete(a.ID)
	entries, _, _, err := s.entries(ctx, CatalogFilter{}, version.AssetID, version.ID)
	if err != nil {
		return nil, false, err
	}
	return &entries[0], fresh, nil
}

// List 返回稳定排序的目录页。显式页码上限防止偏移计算溢出。
func (s *ArtifactCatalogService) List(ctx context.Context, f CatalogFilter) (*CatalogPage, error) {
	if f.Type != "" && !model.IsCatalogAssetType(f.Type) || f.Page < 0 || f.PageSize < 0 {
		return nil, ErrInvalidCatalogRequest
	}
	switch f.State {
	case "", "pending", "registered", "unavailable":
	default:
		return nil, ErrInvalidCatalogRequest
	}
	if f.Page == 0 {
		f.Page = 1
	}
	if f.PageSize == 0 {
		f.PageSize = 20
	}
	f.PageSize = min(f.PageSize, 100)
	if f.Page-1 > math.MaxInt/f.PageSize {
		return nil, ErrInvalidCatalogRequest
	}
	items, total, _, err := s.entries(ctx, f, 0, 0)
	if err != nil {
		return nil, err
	}
	return &CatalogPage{Items: items, Total: total, Page: f.Page, PageSize: f.PageSize}, nil
}

// Detail 通过资产 ID 查询，待整理项只返回引用，版本数组为空。
func (s *ArtifactCatalogService) Detail(ctx context.Context, assetID uint) (*CatalogDetail, error) {
	if assetID == 0 {
		return nil, ErrInvalidCatalogRequest
	}
	entries, _, refs, err := s.entries(ctx, CatalogFilter{}, assetID, 0)
	if err != nil {
		return nil, err
	}
	if entries[0].ID == nil {
		entries = entries[:0]
	}
	refs.CatalogVersions = len(entries)
	return &CatalogDetail{AssetID: assetID, Versions: entries, References: refs}, nil
}

func (s *ArtifactCatalogService) entries(ctx context.Context, filter CatalogFilter, assetID, versionID uint) ([]CatalogEntry, int64, CatalogReferences, error) {
	var refs CatalogReferences
	var missing []uint
	s.unavailable.Range(func(key, _ any) bool {
		if id := key.(uint); assetID == 0 || id == assetID {
			missing = append(missing, id)
		}
		return true
	})
	db := s.assets.db.WithContext(ctx)
	rows, total, err := database.CatalogRows(db, filter, assetID, versionID, missing)
	if err != nil {
		return nil, 0, refs, err
	}
	if assetID != 0 && len(rows) == 0 {
		return nil, 0, refs, ErrAssetNotFound
	}
	ids := make([]uint, 0, len(rows))
	for _, row := range rows {
		if len(ids) == 0 || ids[len(ids)-1] != row.AssetID {
			ids = append(ids, row.AssetID)
		}
	}
	current, rollback, err := database.CatalogBindingCounts(db, ids)
	if err != nil {
		return nil, 0, refs, err
	}
	if assetID != 0 {
		refs = CatalogReferences{LegacyRefCount: rows[0].RefCount, CurrentBindings: current[assetID], RollbackBindings: rollback[assetID]}
	}
	items := make([]CatalogEntry, 0, len(rows))
	for _, row := range rows {
		createdAt := row.AssetCreatedAt
		if row.ID != nil {
			createdAt = row.VersionCreatedAt
		}
		// 旧计数可能包含二进制绑定，列表只给出可证实的下界，详情按原始来源分列。
		count := max(int64(row.RefCount), current[row.AssetID]+rollback[row.AssetID])
		items = append(items, CatalogEntry{CatalogRegister: CatalogRegister{AssetID: row.AssetID, Type: row.Type, PackageKey: row.PackageKey, SourceKey: row.SourceKey, Version: row.Version, SHA256: row.SHA256}, ID: row.ID, AssetName: row.AssetName, Filename: row.Filename, Size: row.Size, State: row.State, ReferenceCount: count, CreatedAt: createdAt})
	}
	return items, total, refs, nil
}
