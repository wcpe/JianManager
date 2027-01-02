package grpc

import (
	"context"
	"errors"
	"io"

	"github.com/wcpe/JianManager/internal/platform/mcbotartifact"
	"github.com/wcpe/JianManager/internal/worker/bot"
	"github.com/wcpe/JianManager/proto/workerpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type approvedRuntimeInstaller interface {
	InstallApprovedRuntime(context.Context, string, string, int64, io.Reader) (bool, error)
}

// InstallMcbot 的专用流不接收文件路径，不复用实例文件写入入口。
func (s *Server) InstallMcbot(stream workerpb.WorkerService_InstallMcbotServer) error {
	mgr, ok := s.botMgr.(approvedRuntimeInstaller)
	if !ok {
		return status.Error(codes.Unimplemented, "节点不支持机器人制品导入")
	}
	first, err := stream.Recv()
	header := first.GetArtifact()
	if err != nil || header == nil || !mcbotartifact.Valid(header.Version, header.Sha256, header.Size) {
		return status.Error(codes.InvalidArgument, "机器人制品声明无效")
	}
	reader := &artifactReader{recv: stream.Recv}
	changed, err := mgr.InstallApprovedRuntime(stream.Context(), header.Version, header.Sha256, header.Size, reader)
	switch {
	case errors.Is(err, bot.ErrRuntimeUnapproved):
		return status.Error(codes.PermissionDenied, bot.ErrRuntimeUnapproved.Error())
	case errors.Is(err, bot.ErrRuntimeBusy):
		return status.Error(codes.FailedPrecondition, bot.ErrRuntimeBusy.Error())
	case errors.Is(err, bot.ErrRuntimeInvalid):
		return status.Error(codes.InvalidArgument, bot.ErrRuntimeInvalid.Error())
	case err != nil:
		return status.Error(codes.Aborted, "节点未完成引擎切换，请检查节点状态及回滚结果")
	}
	return stream.SendAndClose(&workerpb.InstallMcbotResponse{Installed: header, Changed: changed})
}

type artifactReader struct {
	pending []byte
	recv    func() (*workerpb.InstallMcbotRequest, error)
}

func (r *artifactReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if len(r.pending) == 0 {
		f, e := r.recv()
		if e != nil {
			return 0, e
		}
		data := f.GetData()
		if len(data) == 0 || len(data) > mcbotartifact.ChunkBytes {
			return 0, bot.ErrRuntimeInvalid
		}
		r.pending = data
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}
