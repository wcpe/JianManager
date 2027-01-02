package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/wcpe/JianManager/internal/platform/mcbotartifact"
	"github.com/wcpe/JianManager/proto/workerpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var (
	ErrMcbotImportDisabled = errors.New("控制面未启用机器人制品导入")
	ErrMcbotArtifact       = errors.New("请确认预置的机器人制品、版本和 SHA-256")
	ErrMcbotUnapproved     = errors.New("节点未批准该制品，请联系节点管理员确认摘要")
)

// SetMcbotImportDir 仅从控制面启动配置装配。MCP 调用方不能指定文件路径。
func (s *NodeService) SetMcbotImportDir(dir string) { s.mcbotImportDir = dir }
func (s *NodeService) McbotImportEnabled() bool {
	return filepath.IsAbs(s.mcbotImportDir) && filepath.Dir(filepath.Clean(s.mcbotImportDir)) != filepath.Clean(s.mcbotImportDir)
}

type McbotInstallReceipt struct {
	CurrentVersion  string `json:"currentVersion"`
	InstalledSHA256 string `json:"installedSha256"`
	BytesWritten    int64  `json:"bytesWritten"`
	Changed         bool   `json:"changed"`
}

func (s *NodeService) ImportMcbot(ctx context.Context, id uint, version, digest string) (*McbotInstallReceipt, error) {
	if !s.McbotImportEnabled() {
		return nil, ErrMcbotImportDisabled
	}
	if !mcbotartifact.ValidIdentity(version, digest) {
		return nil, ErrMcbotArtifact
	}
	node, err := s.GetByID(id)
	if err != nil {
		return nil, err
	}
	if s.pool == nil {
		return nil, ErrMcbotUnavailable
	}
	client, ok := s.pool.Get(node.UUID)
	if !ok || client.Worker == nil {
		return nil, ErrMcbotUnavailable
	}
	release, err := s.botReservations.beginRuntimeUpdate(id)
	if err != nil {
		return nil, err
	}
	defer release()
	busy, err := s.mcbotBusy(ctx, id)
	if err != nil {
		return nil, err
	}
	if busy {
		return nil, ErrMcbotBusy
	}
	f, size, err := openMcbotArtifact(s.mcbotImportDir, digest)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rpc, cancel := context.WithTimeout(ctx, 150*time.Second)
	defer cancel()
	header := &workerpb.McbotArtifact{Version: version, Sha256: digest, Size: size}
	return sendMcbotArtifact(rpc, client.Worker, header, f)
}

// 文件名固定为小写摘要加 .bin。先校验普通文件，再从同一描述符发送，节点独立复核。
func openMcbotArtifact(dir, digest string) (*os.File, int64, error) {
	if !mcbotDigest.MatchString(digest) {
		return nil, 0, ErrMcbotArtifact
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, 0, ErrMcbotArtifact
	}
	defer root.Close()
	name := digest + ".bin"
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > mcbotartifact.MaxBytes {
		return nil, 0, ErrMcbotArtifact
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, 0, ErrMcbotArtifact
	}
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) || opened.Size() != st.Size() {
		f.Close()
		return nil, 0, ErrMcbotArtifact
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, st.Size()+1))
	if err != nil || n != st.Size() || hex.EncodeToString(h.Sum(nil)) != digest {
		f.Close()
		return nil, 0, ErrMcbotArtifact
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		return nil, 0, ErrMcbotArtifact
	}
	return f, n, nil
}

func sendMcbotArtifact(ctx context.Context, client workerpb.WorkerServiceClient, h *workerpb.McbotArtifact, src io.Reader) (*McbotInstallReceipt, error) {
	stream, err := client.InstallMcbot(ctx)
	if err != nil {
		return nil, importError(err)
	}
	err = stream.Send(&workerpb.InstallMcbotRequest{Payload: &workerpb.InstallMcbotRequest_Artifact{Artifact: h}})
	for left := h.Size; left > 0 && err == nil; {
		chunk := make([]byte, min(left, mcbotartifact.ChunkBytes))
		if _, e := io.ReadFull(src, chunk); e != nil {
			return nil, ErrMcbotArtifact
		}
		err = stream.Send(&workerpb.InstallMcbotRequest{Payload: &workerpb.InstallMcbotRequest_Data{Data: chunk}})
		left -= int64(len(chunk))
	}
	// 服务端可能在首帧拒绝策略或忙碌请求，读取最终状态。
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, importError(err)
	}
	resp, err := stream.CloseAndRecv()
	if err != nil {
		return nil, importError(err)
	}
	installed := resp.GetInstalled()
	if installed == nil || installed.Version != h.Version || installed.Size != h.Size || installed.Sha256 != h.Sha256 {
		return nil, ErrMcbotConfirmation
	}
	return &McbotInstallReceipt{CurrentVersion: installed.Version, InstalledSHA256: installed.Sha256, BytesWritten: installed.Size, Changed: resp.Changed}, nil
}

func importError(err error) error {
	switch status.Code(err) {
	case codes.Unimplemented:
		return ErrMcbotUnsupported
	case codes.PermissionDenied:
		return ErrMcbotUnapproved
	case codes.FailedPrecondition:
		return ErrMcbotBusy
	case codes.InvalidArgument:
		return ErrMcbotArtifact
	case codes.Aborted:
		return errors.New("引擎切换未完成，请核对节点状态与回滚结果")
	default:
		return ErrMcbotUnavailable
	}
}
