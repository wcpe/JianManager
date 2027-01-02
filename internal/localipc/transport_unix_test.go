//go:build linux

package localipc

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestUnixTransportRoundTripAndPermissions(t *testing.T) {
	runDir := t.TempDir()
	address := Endpoint(runDir, "demo", RoleWorker, "node-a")
	listener, err := Listen(address)
	require.NoError(t, err)
	defer listener.Close()
	info, err := os.Stat(address)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	identity := Identity{DeploymentID: "demo", Role: RoleWorker, NodeID: "node-a", Generation: 1}
	server, err := NewServer(listener, identity, func(_ context.Context, req Request) (any, error) {
		return map[string]string{"action": req.Action}, nil
	})
	require.NoError(t, err)
	serveDone := make(chan error, 1)
	go func() { serveDone <- server.Serve(context.Background()) }()

	conn, err := Dial(context.Background(), address)
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, EncodeFrame(conn, Request{Handshake: identity.Handshake("request-1", PermissionRead), Action: "status"}))
	var response Response
	require.NoError(t, DecodeFrame(conn, &response))
	require.True(t, response.OK)
	require.Equal(t, "request-1", response.RequestID)

	require.NoError(t, server.Close())
	select {
	case err := <-serveDone:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("本机管理服务未在关闭后退出")
	}
}

func TestUnixTransportRejectsActiveEndpoint(t *testing.T) {
	address := filepath.Join(t.TempDir(), "ipc", "active.sock")
	listener, err := Listen(address)
	require.NoError(t, err)
	defer listener.Close()
	_, err = Listen(address)
	require.Error(t, err)
}

func TestDialUnavailableUsesTypedError(t *testing.T) {
	_, err := Dial(context.Background(), filepath.Join(t.TempDir(), "ipc", "missing.sock"))
	require.Error(t, err)
	require.True(t, IsCode(err, ErrorUnavailable))
}

func TestUnixListenerKeepsExistingFilesAndSymlinks(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ipc")
	require.NoError(t, os.Mkdir(dir, 0o700))
	regular := filepath.Join(dir, "existing.sock")
	link := filepath.Join(dir, "link.sock")
	require.NoError(t, os.WriteFile(regular, []byte("keep"), 0o600))
	require.NoError(t, os.Symlink(regular, link))
	for _, path := range []string{regular, link} {
		_, err := Listen(path)
		require.Error(t, err)
		content, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, "keep", string(content))
	}
	target, err := os.Readlink(link)
	require.NoError(t, err)
	require.Equal(t, regular, target)
	alias := filepath.Join(filepath.Dir(dir), "alias")
	require.NoError(t, os.Symlink(dir, alias))
	_, err = Listen(filepath.Join(alias, "new.sock"))
	require.Error(t, err)
	require.NoFileExists(t, filepath.Join(dir, "new.sock"))
}

func TestUnixListenerRejectsUnsafeDirectoryAndSocket(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ipc")
	address := filepath.Join(dir, "endpoint.sock")
	require.NoError(t, os.Mkdir(dir, 0o700))
	require.NoError(t, os.Chmod(dir, 0o770))
	_, err := Listen(address)
	require.True(t, IsCode(err, ErrorPermissionDenied))
	require.NoError(t, os.Chmod(dir, 0o750))
	listener, err := Listen(address)
	require.NoError(t, err)
	defer listener.Close()
	info, err := os.Stat(address)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o660), info.Mode().Perm())
	require.NoError(t, os.Chmod(address, 0o666))
	_, err = Dial(t.Context(), address)
	require.True(t, IsCode(err, ErrorPermissionDenied))
}

func TestUnixListenerRecoversOnlyStaleSocketAndKeepsReplacement(t *testing.T) {
	// t.TempDir includes the full test name, which can exceed sockaddr_un.
	root, err := os.MkdirTemp("", "jm-ipc-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(root)) })
	dir := filepath.Join(root, "ipc")
	address := filepath.Join(dir, "test.sock")
	require.NoError(t, os.Mkdir(dir, 0o700))
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: address, Net: "unix"})
	require.NoError(t, err)
	stale.SetUnlinkOnClose(false)
	require.NoError(t, os.Chmod(address, 0o600))
	require.NoError(t, stale.Close())
	listener, err := Listen(address)
	require.NoError(t, err)
	defer listener.Close()
	require.NoError(t, os.Remove(address))
	require.NoError(t, os.WriteFile(address, []byte("keep"), 0o600))
	require.NoError(t, listener.Close())
	content, err := os.ReadFile(address)
	require.NoError(t, err)
	require.Equal(t, "keep", string(content))
}
