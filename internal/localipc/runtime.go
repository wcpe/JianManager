package localipc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"path/filepath"
	"runtime"
	"strings"
)

// DeploymentIDForRoot derives a stable local deployment identifier without exposing a machine path.
func DeploymentIDForRoot(root string) string {
	root = filepath.Clean(root)
	if runtime.GOOS == "windows" {
		root = strings.ToLower(root)
	}
	sum := sha256.Sum256([]byte(root))
	return hex.EncodeToString(sum[:8])
}

// Start creates and serves a protected native local management endpoint.
func Start(ctx context.Context, runDir, root string, role Role, nodeID string, generation uint64, handler Handler) (*Server, string, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	if handler == nil {
		return nil, "", fmt.Errorf("本机管理服务缺少 handler")
	}
	identity := Identity{DeploymentID: DeploymentIDForRoot(root), Role: role, NodeID: nodeID, Generation: generation, ProtocolVersion: ProtocolVersion}
	address := Endpoint(runDir, identity.DeploymentID, role, nodeID)
	listener, err := Listen(address)
	if err != nil {
		return nil, address, err
	}
	server, err := NewServer(listener, identity, handler)
	if err != nil {
		_ = listener.Close()
		return nil, address, err
	}
	go func() {
		if err := server.Serve(ctx); err != nil && !errors.Is(err, net.ErrClosed) {
			slog.Error("本机管理通道已退出", "role", role, "error", err)
		}
	}()
	return server, address, nil
}
