package grpc

import (
	"log/slog"

	"context"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	cpembed "github.com/wcpe/JianManager/internal/controlplane/embed"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// FetchBotWorkerArchive Worker 自愈拉取 CP 内嵌 bot-worker dist。
//
// 走 Worker 既有的 CP gRPC 连接（注册/心跳同通道，NAT 节点天然可达），凭 node_uuid+node_secret
// 鉴权（与重注册同源校验）；known_sha256 与内嵌指纹一致时回空归档省流。归档 ~几百 KB，
// 远低于 64MiB 单消息上限，单 unary 足够、不需流式。
func (h *ControlPlaneHandler) FetchBotWorkerArchive(ctx context.Context, req *workerpb.FetchBotWorkerArchiveRequest) (*workerpb.FetchBotWorkerArchiveResponse, error) {
	// 节点身份由 UnaryNodeAuthInterceptor 统一校验并写入上下文（本 RPC 不在豁免表内）。
	ident, ok := NodeIdentityFromContext(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "缺少节点身份（node_uuid/node_secret）")
	}

	m, ok := cpembed.EmbeddedBotWorkerManifest()
	if !ok {
		return &workerpb.FetchBotWorkerArchiveResponse{
			Success: false,
			Error:   "CP 未内嵌 bot-worker 归档（构建时未跑 make embed-botworker），Worker 将沿用本地已有 dist",
		}, nil
	}
	resp := &workerpb.FetchBotWorkerArchiveResponse{Success: true, Sha256: m.SHA256, Version: m.Version}
	if req.KnownSha256 == m.SHA256 {
		return resp, nil // 指纹一致：不回字节，Worker 沿用本地
	}
	archive, ok := cpembed.EmbeddedBotWorkerArchive()
	if !ok {
		return &workerpb.FetchBotWorkerArchiveResponse{Success: false, Error: "内嵌 bot-worker 归档缺失（manifest 存在但归档不可读）"}, nil
	}
	resp.Archive = archive
	slog.Info("下发 bot-worker 归档", "node", ident.Name, "version", m.Version, "size", len(archive))
	return resp, nil
}
