package service

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

var (
	// ErrCatalogNodeUnsupported 表示在线节点尚未实现服务端缓存协议。
	ErrCatalogNodeUnsupported = errors.New("节点尚不支持制品版本分发，请升级节点")
	// ErrCatalogDistribution 表示节点缓存写入或隧道传输失败。
	ErrCatalogDistribution = errors.New("制品分发失败")
)

// CatalogReceipt 仅在节点确认完成内容校验与缓存落位后返回。
type CatalogReceipt struct {
	VersionID uint   `json:"versionId"`
	NodeID    uint   `json:"nodeId"`
	SHA256    string `json:"sha256"`
	Size      int64  `json:"size"`
}

func distributionError(err error) error {
	if strings.Contains(strings.ToLower(err.Error()), "unimplemented") || strings.Contains(strings.ToLower(err.Error()), "method not found") {
		return ErrCatalogNodeUnsupported
	}
	switch status.Code(err) {
	case codes.Unimplemented:
		return ErrCatalogNodeUnsupported
	case codes.DataLoss:
		return ErrChecksumMismatch
	default:
		return ErrCatalogDistribution
	}
}

type catalogSender struct {
	stream workerpb.ArtifactCacheService_StoreClient
	err    error
}

func (w *catalogSender) send(chunk *workerpb.ArtifactCacheChunk) error {
	err := w.stream.Send(chunk)
	if err == io.EOF {
		// 旧节点会提前关流，必须取得实际状态才可区分不支持和传输中断。
		_, err = w.stream.CloseAndRecv()
		if err == nil {
			err = ErrCatalogDistribution
		}
	}
	if err != nil {
		w.err = distributionError(err)
	}
	return w.err
}

func (w *catalogSender) Write(data []byte) (int, error) {
	if err := w.send(&workerpb.ArtifactCacheChunk{Part: &workerpb.ArtifactCacheChunk_Data{Data: data}}); err != nil {
		return 0, err
	}
	return len(data), nil
}

// Distribute 在既有反向隧道上传输版本绑定的实际字节，不下发凭据，也不以文件名或客户端提供的摘要选版。
func (s *ArtifactCatalogService) Distribute(ctx context.Context, nodes *NodeRuntimeService, versionID, nodeID uint) (*CatalogReceipt, error) {
	if versionID == 0 || nodeID == 0 {
		return nil, ErrInvalidCatalogRequest
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	var v model.ArtifactCatalogVersion
	if err := s.assets.db.WithContext(ctx).First(&v, versionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAssetNotFound
		}
		return nil, err
	}
	a, err := s.assets.GetByID(v.AssetID)
	if err != nil {
		return nil, err
	}
	if !model.IsCatalogAssetType(v.Type) || v.Type != a.Type || v.SHA256 != a.SHA256 {
		return nil, ErrChecksumMismatch
	}
	if nodes == nil {
		return nil, ErrNodeOffline
	}
	client, err := nodes.nodeClient(nodeID)
	if err != nil {
		return nil, err
	}
	if client.ArtifactCache == nil {
		return nil, ErrCatalogNodeUnsupported
	}
	stream, err := client.ArtifactCache.Store(ctx)
	if err != nil {
		// 服务描述未注册时 grpctunnel 可能把未知服务映射为 transport 错误，统一明确提示升级节点。
		return nil, ErrCatalogNodeUnsupported
	}
	out := &catalogSender{stream: stream}
	header := &workerpb.ArtifactCacheHeader{Type: string(v.Type), PackageKey: v.PackageKey, Version: string(v.Version), Sha256: v.SHA256, Size: a.Size}
	if err := out.send(&workerpb.ArtifactCacheChunk{Part: &workerpb.ArtifactCacheChunk_Header{Header: header}}); err != nil {
		if errors.Is(err, ErrCatalogDistribution) {
			return nil, ErrCatalogNodeUnsupported
		}
		return nil, err
	}
	if err := s.assets.readCatalogBlob(ctx, a, out); err != nil {
		if errors.Is(err, ErrCatalogDistribution) {
			return nil, ErrCatalogNodeUnsupported
		}
		return nil, err
	}
	ack, err := stream.CloseAndRecv()
	if err != nil {
		return nil, distributionError(err)
	}
	if ack.GetSha256() != v.SHA256 || ack.GetSize() != a.Size {
		return nil, ErrCatalogDistribution
	}
	return &CatalogReceipt{VersionID: versionID, NodeID: nodeID, SHA256: v.SHA256, Size: a.Size}, nil
}
