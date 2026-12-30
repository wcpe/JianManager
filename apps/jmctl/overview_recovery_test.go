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

func TestOverviewFlagsLostDaemonWithoutLockingPanel(t *testing.T) {
	root := t.TempDir()
	m := &jmctlManifest{LastOperation: &jmctlManifestOperation{
		Kind: "upgrade", ID: "op-a", Phase: "partial", AffectedWorker: "lobby",
		DaemonGaps: []daemonTakeoverGap{{Expected: daemonIdentity{InstanceUUID: "game-a", WrapperPID: 17, JavaPID: 18, Generation: "old-generation"}}},
	}}
	require.False(t, m.hasPendingOperation())
	found := jmctlDiscoveryResult{Candidates: []jmctlDeploymentCandidate{{Root: root, Manifest: m}}}
	for _, doctor := range []bool{false, true} {
		report := collectOverview(overviewOptions{doctor: doctor}, found)
		if doctor {
			require.False(t, *report.Passed)
		}
		warnings := strings.Join(report.Warnings, " ")
		for _, value := range []string{"部分完成", "lobby", "game-a", "old-generation", "op-a"} {
			require.Contains(t, warnings, value)
		}
		require.NotContains(t, warnings, "请用相同参数")
	}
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
