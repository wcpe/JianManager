package grpc

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestImportPlatformClassification(t *testing.T) {
	for _, tc := range []struct {
		name, body, jar, want string
		ambiguous             bool
	}{
		{"velocity.toml", "bind='127.0.0.1:25577'", "server.jar", "velocity", false},
		{"config.yml", "listeners:\n  - host: '127.0.0.1:25577'", "waterfall.jar", "waterfall", false},
		{"config.yml", "listeners:\n  - host: '127.0.0.1:25577'", "BungeeCord.jar", "bungeecord", false},
		{"velocity.toml", "bind='bad'", "server.jar", "", true},
		{"config.yml", "listeners: [{host: a}, {host: b}]", "server.jar", "", true},
	} {
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, tc.name), []byte(tc.body), 0600))
		r := &workerpb.InspectServerDirResponse{Jars: []*workerpb.ImportJarCandidate{{Path: tc.jar}}}
		detectImportPlatform(root, r)
		require.Equal(t, tc.want, r.ProxyKind)
		require.Equal(t, tc.ambiguous, r.Ambiguous)
		if !tc.ambiguous {
			require.EqualValues(t, 25577, r.ServerPort)
		}
	}
}

func TestLoaderSelectionAndDigest(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "libraries", "net.minecraftforge", "forge", "1.20.1-47.3.0")
	require.NoError(t, os.MkdirAll(base, 0700))
	args := []byte("-p libraries/jars\n--launchTarget forgeserver")
	for _, file := range []string{"unix_args.txt", "win_args.txt"} {
		require.NoError(t, os.WriteFile(filepath.Join(base, file), args, 0600))
	}
	candidate := loaderCandidate(dir, "forge")
	require.NotNil(t, candidate)
	require.Len(t, candidate.LauncherDigest, 64)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "libraries", "net.minecraftforge", "forge", "2.0"), 0700))
	for _, file := range []string{"unix_args.txt", "win_args.txt"} {
		require.NoError(t, os.WriteFile(filepath.Join(base, file), append(args, []byte("\n@other")...), 0600))
	}
	require.Nil(t, loaderCandidate(dir, "forge"))
}
