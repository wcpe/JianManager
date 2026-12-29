package grpc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestVelocityProbeManagedInstallation(t *testing.T) {
	root := t.TempDir()
	srv := NewServer(process.NewManager(root), "node", nil, nil, nil)
	ctx := context.Background()
	const uuid = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	work := filepath.Join(root, "proxy")
	requireCreatedProbeInstance(t, srv, ctx, uuid, work)
	require.NoError(t, os.MkdirAll(work, 0o700))
	const descriptor = `{"id":"serverprobe"}`
	data := makeProbeLibrariesZip(t, map[string]string{"velocity-plugin.json": descriptor, "top/wcpe/mc/plugin/serverprobe/core/control/ControlPlaneModeService.class": "fixture"})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(data) }))
	defer server.Close()
	sum := sha256.Sum256(data)
	in := &workerpb.DeployServerProbeRequest{InstanceUuid: uuid, Version: "1.0", Sha256: hex.EncodeToString(sum[:]), DownloadUrl: server.URL + "/probe-artifacts/7/download?token=" + t.Name()}
	deploy := func(ok bool) {
		t.Helper()
		out, err := srv.DeployVelocityProbe(ctx, in)
		require.NoError(t, err)
		require.Equal(t, ok, out.Success, out.Error)
	}
	identity := func(id string) string {
		value, err := json.Marshal(map[string]any{"schemaVersion": 1, "instanceId": id, "provider": "jianmanager",
			"endpoint": "ws://127.0.0.1:18765/ws/plugin-bridge", "credential": t.Name()})
		require.NoError(t, err)
		return string(value)
	}
	in.IdentityJson = identity(uuid)
	deploy(false)
	require.NoError(t, os.WriteFile(filepath.Join(work, "velocity.toml"), []byte("config-version = 1"), 0o600))
	in.IdentityJson = identity("another")
	deploy(false)
	in.IdentityJson = identity(uuid)
	in.ConfigYaml = "unexpected"
	deploy(false)
	in.ConfigYaml = ""
	jar := filepath.Join(work, "plugins", serverProbeJarName)
	target := filepath.Join(work, "plugins", "serverprobe", "agent-identity.json")
	require.NoFileExists(t, jar)
	require.NoFileExists(t, target)
	deploy(true)
	got, err := os.ReadFile(jar)
	require.NoError(t, err)
	require.Equal(t, data, got)
	body, err := os.ReadFile(target)
	require.NoError(t, err)
	require.JSONEq(t, in.IdentityJson, string(body))
	require.NoFileExists(t, filepath.Join(work, "plugins", "ServerProbe", "config.yml"))
	prior := append([]byte(nil), data...)
	data = makeProbeLibrariesZip(t, map[string]string{"velocity-plugin.json": descriptor})
	sum = sha256.Sum256(data)
	in.Sha256 = hex.EncodeToString(sum[:])
	deploy(false)
	got, err = os.ReadFile(jar)
	require.NoError(t, err)
	require.Equal(t, prior, got)
}

func TestVelocityProbeFailedReplaceRetainsIdentity(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, serverProbeJarName), 0o700))
	candidate := filepath.Join(root, "staged.jar")
	require.NoError(t, os.WriteFile(candidate, makeProbeLibrariesZip(t, map[string]string{"velocity-plugin.json": `{"id":"serverprobe"}`, "top/wcpe/mc/plugin/serverprobe/core/control/ControlPlaneModeService.class": "fixture"}), 0o600))
	require.Error(t, installVelocityProbe(root, candidate, "new"))
	target := filepath.Join(root, "serverprobe", "agent-identity.json")
	require.NoFileExists(t, target)
	require.NoError(t, os.WriteFile(target, []byte("prior"), 0o600))
	require.Error(t, installVelocityProbe(root, candidate, "new"))
	got, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "prior", string(got))
}
