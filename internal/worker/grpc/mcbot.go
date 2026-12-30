package grpc

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/wcpe/JianManager/internal/worker/bot"
	"github.com/wcpe/JianManager/proto/workerpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type runtimeManager interface {
	ManageRuntime(context.Context, *http.Client, bot.RuntimeRequest) (bot.RuntimeInfo, error)
}

// ManageMcbot 仅从节点已配置的程序和出站制品策略派生操作目标。
func (s *Server) ManageMcbot(ctx context.Context, req *workerpb.ManageMcbotRequest) (*workerpb.ManageMcbotResponse, error) {
	mgr, ok := s.botMgr.(runtimeManager)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "当前节点不支持管理 mcbot")
	}
	if req == nil || (req.Update && (req.Version == "" || len(req.Sha256) != 64)) || (!req.Update && (req.Version != "" || req.Sha256 != "")) {
		return nil, status.Error(codes.InvalidArgument, "请先检查版本并确认对应的 SHA-256")
	}
	timeout, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	client := s.artifactClient("mcbot")
	defer client.CloseIdleConnections()
	info, err := mgr.ManageRuntime(timeout, client, bot.RuntimeRequest{Update: req.Update, Version: req.Version, SHA256: req.Sha256})
	if err != nil {
		if errors.Is(err, bot.ErrRuntimeBusy) || errors.Is(err, bot.ErrReleaseChanged) {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, status.FromContextError(err).Err()
		}
		return nil, status.Error(codes.Aborted, err.Error())
	}
	return &workerpb.ManageMcbotResponse{
		CurrentVersion: info.CurrentVersion, LatestVersion: info.LatestVersion, Sha256: info.SHA256, Platform: info.Platform,
		UpdateAvailable: info.UpdateAvailable, Busy: info.Busy, Updated: info.Updated,
	}, nil
}
