package grpc

import (
	"context"
	"fmt"
	"strings"

	"github.com/wcpe/JianManager/internal/worker/jdk"
	"github.com/wcpe/JianManager/internal/worker/runtimescan"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func (s *Server) SetRuntimeScanner(sc *runtimescan.Scanner) {
	s.runtimeScanner = sc
}

func (s *Server) ScanRuntimes(ctx context.Context, req *workerpb.ScanRuntimesRequest) (*workerpb.ScanRuntimesResponse, error) {
	if s.runtimeScanner == nil {
		return &workerpb.ScanRuntimesResponse{}, nil
	}
	candidates := s.runtimeScanner.Scan(req.GetTypes())
	out := make([]*workerpb.RuntimeCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		out = append(out, &workerpb.RuntimeCandidate{
			Type:              candidate.Type,
			Vendor:            candidate.Vendor,
			Version:           candidate.Version,
			MajorVersion:      int32(candidate.Major),
			Arch:              candidate.Arch,
			Path:              candidate.Path,
			AlreadyRegistered: candidate.AlreadyRegistered,
		})
	}
	return &workerpb.ScanRuntimesResponse{Candidates: out}, nil
}

func (s *Server) ProbeRuntime(ctx context.Context, req *workerpb.ProbeRuntimeRequest) (*workerpb.ProbeRuntimeResponse, error) {
	typ := strings.ToLower(strings.TrimSpace(req.GetType()))
	path := strings.TrimSpace(req.GetPath())
	if typ == "" || path == "" {
		return &workerpb.ProbeRuntimeResponse{Valid: false, Error: "缺少 type 或 path"}, nil
	}
	if typ != runtimescan.TypeJDK {
		return &workerpb.ProbeRuntimeResponse{Valid: false, Error: fmt.Sprintf("不支持探测的运行时类型：%s", typ)}, nil
	}
	info, err := (&jdk.Manager{}).ProbeContext(ctx, path)
	if err != nil {
		return &workerpb.ProbeRuntimeResponse{Valid: false, Error: err.Error()}, nil
	}
	return &workerpb.ProbeRuntimeResponse{
		Valid: true,
		Candidate: &workerpb.RuntimeCandidate{
			Type:         runtimescan.TypeJDK,
			Vendor:       info.Vendor,
			Version:      info.Version,
			MajorVersion: int32(info.MajorVersion),
			Arch:         info.Arch,
			Path:         info.Path,
		},
	}, nil
}
