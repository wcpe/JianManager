package grpc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/internal/worker/ws"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestProxyProbeIdentity(t *testing.T) {
	for _, platform := range []string{"velocity", "bungeecord"} {
		t.Run(platform, func(t *testing.T) {
			root := t.TempDir()
			ctx := context.Background()
			srv := NewServer(process.NewManager(root), "node", nil, nil, nil)
			const uuid = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
			dir := filepath.Join(root, "proxy")
			requireCreatedProbeInstance(t, srv, ctx, uuid, dir)
			folder, desc, main := "ServerProbe", "bungee.yml", "top.wcpe.mc.plugin.serverprobe.taboolib.platform.BungeePlugin"
			if platform == "velocity" {
				folder, desc, main = "serverprobe", "velocity-plugin.json", "top.wcpe.mc.plugin.serverprobe.taboolib.platform.VelocityPlugin"
			}
			sub := filepath.Join(dir, "plugins", folder)
			require.NoError(t, os.MkdirAll(sub, 0o700))
			if platform == "velocity" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "velocity.toml"), []byte("config-version = 1"), 0o600))
			}
			require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yml"), []byte("listeners:\n  - host: test\nservers:\n  lobby: {}\n"), 0o600))
			config := filepath.Join(sub, "config.yml")
			require.NoError(t, os.WriteFile(config, []byte("debug: false"), 0o600))
			req := &workerpb.ManageProxyProbeRequest{InstanceUuid: uuid, Platform: platform, Operation: "inspect", BridgePort: 19010}
			invoke := func(want codes.Code) *workerpb.ManageProxyProbeResponse {
				res, err := srv.ManageProxyProbe(ctx, req)
				require.Equal(t, want, status.Code(err), "%v", err)
				if res != nil {
					require.NotContains(t, res.String(), "credential")
				}
				return res
			}
			invoke(codes.FailedPrecondition)
			srv.bridge = ws.NewPluginBridgeServer(t.Name())
			invoke(codes.FailedPrecondition)
			manifest := fmt.Sprintf(`{"id":"serverprobe","name":"ServerProbe","main":%q}`, main)
			jar := makeProbeLibrariesZip(t, map[string]string{desc: manifest, strings.ReplaceAll(main, ".", "/") + ".class": "fixture", "top/wcpe/mc/plugin/serverprobe/core/control/ControlPlaneModeService.class": "fixture"})
			path := filepath.Join(dir, "plugins", serverProbeJarName)
			require.NoError(t, os.WriteFile(path, jar, 0o600))
			snap := invoke(codes.OK)
			require.Equal(t, "missing", snap.IdentityState)
			name := filepath.Join(sub, proxyIdentityFile)
			_, err := os.Stat(name)
			require.ErrorIs(t, err, os.ErrNotExist)
			identity := func(subject, nonce string) string {
				token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"instanceId": subject, "scope": ws.PluginBridgeScope, "exp": time.Now().Unix() + 60, "jti": nonce}).SignedString([]byte(t.Name()))
				require.NoError(t, err)
				body, err := json.Marshal(map[string]any{"schemaVersion": 1, "provider": "jianmanager", "instanceId": uuid, "endpoint": "ws://127.0.0.1:19010/ws/plugin-bridge", "credential": token})
				require.NoError(t, err)
				return string(body)
			}
			req.Operation = "attach"
			req.ExpectedRevision = snap.Revision
			req.IdentityJson = identity("other", "1")
			invoke(codes.FailedPrecondition)
			req.IdentityJson = identity(uuid, "1")
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			_, err = srv.ManageProxyProbe(canceled, req)
			require.Equal(t, codes.Canceled, status.Code(err))
			applied := invoke(codes.OK)
			require.True(t, applied.Changed)
			require.False(t, applied.Connected)
			invoke(codes.Aborted)
			req.ExpectedRevision = applied.Revision
			require.False(t, invoke(codes.OK).Changed)
			require.NoError(t, os.WriteFile(name, []byte("broken"), 0o600))
			invoke(codes.Aborted)
			req.Operation = "inspect"
			req.IdentityJson = ""
			invalid := invoke(codes.OK)
			require.Equal(t, "invalid", invalid.IdentityState)
			req.ExpectedRevision = invalid.Revision
			req.Operation = "attach"
			req.IdentityJson = identity(uuid, "2")
			invoke(codes.FailedPrecondition)
			req.Operation = "reissue"
			newState := invoke(codes.OK)
			require.Equal(t, "present", newState.IdentityState)
			require.NotEqual(t, applied.Revision, newState.Revision)
			require.True(t, newState.Changed)
			body, err := os.ReadFile(config)
			require.NoError(t, err)
			require.Equal(t, "debug: false", string(body))
			body, err = os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, jar, body)
			if runtime.GOOS != "windows" {
				st, err := os.Stat(name)
				require.NoError(t, err)
				require.Equal(t, os.FileMode(0o600), st.Mode().Perm())
				require.NoError(t, os.Remove(name))
				require.NoError(t, os.Symlink(config, name))
				invoke(codes.FailedPrecondition)
				require.NoError(t, os.Remove(name))
				require.NoError(t, os.RemoveAll(sub))
				require.NoError(t, os.Symlink(t.TempDir(), sub))
				invoke(codes.FailedPrecondition)
			}
		})
	}
}
