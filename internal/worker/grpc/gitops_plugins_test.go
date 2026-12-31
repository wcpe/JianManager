package grpc

import (
	"context"
	"github.com/stretchr/testify/require"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wcpe/JianManager/internal/platform/pluginconfig"
	"github.com/wcpe/JianManager/proto/workerpb"
)

const pluginTestPath = "plugins/Example/config.yml"

func exampleInput(t *testing.T, path string) *workerpb.PluginConfigInput {
	t.Helper()
	d, err := pluginconfig.Parse(path, `apiVersion: jianmanager.io/v1alpha1
kind: PluginConfig
mode: fields
targets: [alpha/demo]
fields: [/delay]
global:
  values: {delay: 12}
`)
	require.NoError(t, err)
	r, err := d.Render("alpha/demo", "lobby")
	require.NoError(t, err)
	return &workerpb.PluginConfigInput{Path: path, Plan: r.Body}
}
func TestWorkerPluginPreflightAndApply(t *testing.T) {
	srv, root, id := newPermTestServer(t)
	c := lifecycleRPCClient(t, srv)
	ctx := context.Background()
	raw := "delay: 1\nlocal: 'node only'\n"
	sampleTestFile(t, root, pluginTestPath, raw)
	path := filepath.Join(root, pluginTestPath)
	read := func() string { b, err := os.ReadFile(path); require.NoError(t, err); return string(b) }
	req := &workerpb.PluginConfigRequest{InstanceUuid: id, Revision: 1, Files: []*workerpb.PluginConfigInput{exampleInput(t, pluginTestPath)}}
	run := func() *workerpb.PluginConfigResponse {
		resp, err := c.ProcessGitOpsPlugins(ctx, req)
		require.NoError(t, err)
		require.NotContains(t, resp.String(), "node only")
		return resp
	}
	out := run()
	require.Empty(t, out.ErrorCode)
	require.Len(t, out.Files, 1)
	require.Empty(t, out.BackupId)
	require.Equal(t, []string{"/delay"}, out.Files[0].ChangedFields)
	require.Equal(t, raw, read())
	generation, err := c.SampleGitOpsConfig(ctx, &workerpb.SampleGitOpsConfigRequest{InstanceUuid: id, AllowlistRevision: 1, GenerationOnly: true})
	require.NoError(t, err)
	require.Equal(t, generation.Generation, out.Generation)
	req.Apply = true
	require.NotEmpty(t, run().ErrorCode)
	req.ExpectedGeneration = out.Generation
	req.Files[0].ExpectedSnapshot = out.Files[0].Snapshot
	require.NoError(t, os.WriteFile(path, []byte(raw+"another: true\n"), 0600))
	require.Equal(t, "SOURCE_CHANGED", run().ErrorCode)
	require.Equal(t, raw+"another: true\n", read())
	req.Apply = false
	req.ExpectedGeneration = ""
	req.Files[0].ExpectedSnapshot = ""
	out = run()
	require.Empty(t, out.ErrorCode)
	req.Apply = true
	req.ExpectedGeneration = out.Generation
	req.Files[0].ExpectedSnapshot = out.Files[0].Snapshot
	done := run()
	require.Empty(t, done.ErrorCode)
	require.NotEmpty(t, done.BackupId)
	require.Empty(t, done.Files[0].ChangedFields)
	require.Equal(t, pluginconfig.Digest(req.Files[0].Plan), done.Files[0].Sha256)
	require.Equal(t, "delay: 12\nlocal: 'node only'\nanother: true\n", read())
	files, err := filepath.Glob(filepath.Join(srv.root.Base(), "var", "plugin-config-backups", "*", done.BackupId, "*.bak"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	original, err := os.ReadFile(files[0])
	require.NoError(t, err)
	require.Equal(t, raw+"another: true\n", string(original))
	req.Files[0].ExpectedSnapshot = done.Files[0].Snapshot
	repeat := run()
	require.Empty(t, repeat.ErrorCode)
	require.Empty(t, repeat.BackupId)
}
func TestWorkerPluginBounds(t *testing.T) {
	srv, root, id := newPermTestServer(t)
	raw := "delay: 1\n"
	sampleTestFile(t, root, pluginTestPath, raw)
	bad := exampleInput(t, pluginTestPath)
	bad.Plan = []byte(strings.ReplaceAll(string(bad.Plan), "/delay", "/zone-id"))
	ok := exampleInput(t, pluginTestPath)
	for _, items := range [][]*workerpb.PluginConfigInput{{bad}, {ok, ok}, {{Path: "plugins/Example/missing.yml", Plan: ok.Plan}}, {{Path: "../config.yml", Plan: ok.Plan}}, {ok, exampleInput(t, "plugins/Example/other.yml")}} {
		out, err := srv.ProcessGitOpsPlugins(context.Background(), &workerpb.PluginConfigRequest{InstanceUuid: id, Revision: 1, Files: items})
		require.NoError(t, err)
		require.NotEmpty(t, out.ErrorCode)
		require.Empty(t, out.Files)
	}
	if err := os.Symlink(filepath.Join(root, "plugins/Example"), filepath.Join(root, "plugins/alias")); err == nil {
		out, err := srv.ProcessGitOpsPlugins(context.Background(), &workerpb.PluginConfigRequest{InstanceUuid: id, Revision: 1, Files: []*workerpb.PluginConfigInput{exampleInput(t, "plugins/alias/config.yml")}})
		require.NoError(t, err)
		require.NotEmpty(t, out.ErrorCode)
	}
	data, err := os.ReadFile(filepath.Join(root, pluginTestPath))
	require.NoError(t, err)
	require.Equal(t, raw, string(data))
}
