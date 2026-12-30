package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/platform/managedsvc"
)

func TestOverviewReportsInterruptedRestore(t *testing.T) {
	root := t.TempDir()
	journal := managedsvc.RestorePath(root)
	require.NoError(t, os.MkdirAll(filepath.Dir(journal), 0700))
	require.NoError(t, os.WriteFile(journal, []byte("{}"), 0600))
	found := jmctlDiscoveryResult{Candidates: []jmctlDeploymentCandidate{{Root: root, Manifest: &jmctlManifest{}}}}
	report := collectOverview(overviewOptions{doctor: true}, found)
	require.False(t, *report.Passed)
	require.Contains(t, strings.Join(report.Warnings, " "), "restore --from")
}

func TestOverviewReportsManagedWorkerRecovery(t *testing.T) {
	target := overviewTestTarget(t, "worker")
	var s overviewStatus
	require.NoError(t, json.Unmarshal([]byte(`{
		"role":"worker","version":"1.2.3","ready":false,"identitySaved":true,
		"nodeUuid":"uuid-1","tunnelOnline":false,"reconnecting":true,
		"takeover":{"pending":["pending"],"failed":["lost"],"recovered":["ok"]},
		"bot":{"state":"ready","shards":2,"readyShards":2}
	}`), &s))
	c := overviewTestProbe(t, target, s).inspect(target, false)
	require.False(t, *c.Ready)
	require.True(t, *c.Reconnecting)
	require.Equal(t, s.Takeover, c.Takeover)
	require.Equal(t, s.Bot, c.Bot)
	issues := strings.Join(c.Issues, " ")
	require.Contains(t, issues, "重连面板")
	require.Contains(t, issues, "接管中")
	require.Contains(t, issues, "未接管")
}
