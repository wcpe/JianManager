package grpc

import (
	"context"
	"errors"
	"io"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/wcpe/JianManager/internal/worker/artifactcache"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// ArtifactCacheReceiver 只写节点缓存，不接收文件路径，不修改运行实例。
type ArtifactCacheReceiver struct {
	workerpb.UnimplementedArtifactCacheServiceServer
	cache *artifactcache.Cache
}

// NewArtifactCacheReceiver 使用与核心下载、节点缓存管理相同的缓存根与容量限制。
func NewArtifactCacheReceiver(cache *artifactcache.Cache) *ArtifactCacheReceiver {
	return &ArtifactCacheReceiver{cache: cache}
}

// Store 先接收不可变元数据，再逐块写入临时文件；截断、乱序或校验失败不发布。
func (s *ArtifactCacheReceiver) Store(stream workerpb.ArtifactCacheService_StoreServer) error {
	if s.cache == nil {
		return status.Error(codes.FailedPrecondition, "节点制品缓存未启用")
	}
	first, err := stream.Recv()
	if err == io.EOF {
		return status.Error(codes.InvalidArgument, "缺少版本头")
	}
	if err != nil {
		return err
	}
	h := first.GetHeader()
	if h == nil || (h.Type != "core" && h.Type != "plugin") || h.PackageKey == "" || len(h.PackageKey) > 64 || h.Version == "" || len(h.Version) > 128 || h.Size <= 0 {
		return status.Error(codes.InvalidArgument, "版本头无效")
	}
	meta := artifactcache.Meta{Name: h.PackageKey, Version: h.Version, Type: h.Type, Size: h.Size}
	err = s.cache.Receive(stream.Context(), h.Sha256, meta, func(out io.Writer) error {
		var received int64
		for {
			chunk, err := stream.Recv()
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return err
			}
			b := chunk.GetData()
			if len(b) == 0 || len(b) > 256<<10 || int64(len(b)) > h.Size-received {
				return artifactcache.ErrIntegrity
			}
			if _, err := out.Write(b); err != nil {
				return err
			}
			received += int64(len(b))
		}
	})
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return status.FromContextError(err).Err()
	}
	if errors.Is(err, artifactcache.ErrIntegrity) {
		return status.Error(codes.DataLoss, "制品校验失败")
	}
	if err != nil {
		if ctxErr := stream.Context().Err(); ctxErr != nil {
			return status.FromContextError(ctxErr).Err()
		}
		return status.Error(codes.Internal, "节点制品缓存写入失败")
	}
	return stream.SendAndClose(&workerpb.ArtifactCacheReceipt{Sha256: h.Sha256, Size: h.Size})
}
