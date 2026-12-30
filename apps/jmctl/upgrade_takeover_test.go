package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUpgradeKeepsDaemonIdentityAcrossInterruption(t *testing.T) {
	f := newManagedUpgradeFixture(t)
	f.opts.role, f.opts.worker = "worker", "lobby"
	expected := []daemonIdentity{{InstanceUUID: "game-a", WrapperPID: 41, JavaPID: 42, Generation: "original"}}
	orig := f.lifecycle
	f.lifecycle = func(ctx context.Context, c componentTarget, act serviceAction, o controlFlags) (any, error) {
		value, e := orig(ctx, c, act, o)
		if act == serviceStop && o.preview {
			p := value.(impactPreview)
			p.Daemons = expected
			return p, e
		}
		if act == serviceStop {
			panic("停机后中断")
		}
		return value, e
	}
	require.PanicsWithValue(t, "停机后中断", func() { _, _ = f.run() })
	m, e := loadJmctlManifest(f.opts.root)
	require.NoError(t, e)
	require.NotNil(t, m.PendingUpgrade)
	raw, e := json.Marshal(m.PendingUpgrade)
	require.NoError(t, e)
	var p struct{ Daemons []daemonIdentity }
	require.NoError(t, json.Unmarshal(raw, &p))
	require.Equal(t, expected, p.Daemons)
	f.lifecycle = orig
	f.healthy = func(_ context.Context, c componentTarget, node string) (string, error) {
		return upgradeTestTakeover(c, node, []daemonIdentity{})
	}
	_, e = f.run()
	require.ErrorIs(t, e, errPartial)
	require.ErrorContains(t, e, "game-a")
	m, e = loadJmctlManifest(f.opts.root)
	require.NoError(t, e)
	require.Nil(t, m.PendingUpgrade)
	require.False(t, m.hasPendingOperation())
	require.Equal(t, "partial", m.LastOperation.Phase)
	require.Equal(t, "lobby", m.LastOperation.AffectedWorker)
	require.Equal(t, []daemonTakeoverGap{{Expected: expected[0]}}, m.LastOperation.DaemonGaps)
	c, ok := findManifestServiceComponent(m, "worker", "lobby")
	require.True(t, ok)
	require.Equal(t, "v2", c.Version)
	require.Equal(t, "v1", c.PreviousVersion.Version)
	for _, preview := range []bool{true, false} {
		f.opts.dryRun = preview
		result, e := f.run()
		require.NoError(t, e)
		require.Contains(t, result.Warning, m.LastOperation.ID)
		require.Contains(t, result.Warning, "game-a")
	}
}

func upgradeTestTakeover(c componentTarget, node string, actual []daemonIdentity) (string, error) {
	ready := true
	report := &overviewTakeover{Daemons: actual}
	for _, d := range actual {
		report.Recovered = append(report.Recovered, d.InstanceUUID)
	}
	return checkUpgradeHealth(c, node, overviewStatus{Role: c.Role, Version: c.Component.Version, Ready: &ready, IdentitySaved: &ready, TunnelOnline: &ready, NodeUUID: c.Worker, Takeover: report}, 33)
}

func TestUpgradeCompensationReportsChangedDaemon(t *testing.T) {
	f := newManagedUpgradeFixture(t)
	f.opts.role, f.opts.worker = "worker", "lobby"
	previous := daemonIdentity{InstanceUUID: "game-b", WrapperPID: 110, JavaPID: 111, Generation: "first"}
	now := previous
	now.Generation = "second"
	orig := f.lifecycle
	f.lifecycle = func(ctx context.Context, c componentTarget, act serviceAction, o controlFlags) (any, error) {
		value, err := orig(ctx, c, act, o)
		if act == serviceStop && o.preview {
			impact := value.(impactPreview)
			impact.Daemons = []daemonIdentity{previous}
			return impact, err
		}
		return value, err
	}
	f.failHealth = true
	healthy := f.healthy
	f.healthy = func(ctx context.Context, c componentTarget, node string) (string, error) {
		if node != "" && c.Component.Version == "v1" {
			return upgradeTestTakeover(c, node, []daemonIdentity{now})
		}
		return healthy(ctx, c, node)
	}
	_, err := f.run()
	require.ErrorIs(t, err, errPartial)
	m, err := loadJmctlManifest(f.opts.root)
	require.NoError(t, err)
	require.False(t, m.hasPendingOperation())
	require.Equal(t, "partial", m.LastOperation.Phase)
	require.Equal(t, "v1", m.LastOperation.Version)
	require.Equal(t, []daemonTakeoverGap{{Expected: previous, Actual: &now}}, m.LastOperation.DaemonGaps)
}

func TestUpgradeTakeoverEvidenceUnknownPreservesPending(t *testing.T) {
	f := newManagedUpgradeFixture(t)
	f.opts.role, f.opts.worker = "worker", "lobby"
	orig := f.healthy
	f.healthy = func(ctx context.Context, c componentTarget, node string) (string, error) {
		if node != "" {
			return upgradeTestTakeover(c, node, nil)
		}
		return orig(ctx, c, node)
	}
	_, err := f.run()
	require.ErrorIs(t, err, errPartial)
	m, err := loadJmctlManifest(f.opts.root)
	require.NoError(t, err)
	require.NotNil(t, m.PendingUpgrade)
	require.NotNil(t, m.PendingUpgrade.Daemons)
	require.Equal(t, "verifying", m.PendingUpgrade.Phase)
	f.events = nil
	f.healthy = func(_ context.Context, c componentTarget, node string) (string, error) {
		return upgradeTestTakeover(c, node, []daemonIdentity{})
	}
	_, err = f.run()
	require.NoError(t, err)
	require.Empty(t, f.events)
}

func TestUpgradeRetryKeepsOriginalAndNewDaemonEvidence(t *testing.T) {
	first := daemonIdentity{InstanceUUID: "game-old", WrapperPID: 1, JavaPID: 2, Generation: "before"}
	added := daemonIdentity{InstanceUUID: "game-new", WrapperPID: 3, JavaPID: 4, Generation: "after"}
	p := upgradePending{Daemons: []daemonIdentity{first}}
	require.NoError(t, p.mergeDaemons([]daemonIdentity{added}))
	require.Equal(t, []daemonIdentity{first, added}, p.Daemons)
	require.NoError(t, p.checkTakeover(&overviewTakeover{Daemons: []daemonIdentity{added, first}, Recovered: []string{"game-old", "game-new"}}))
	require.ErrorIs(t, p.checkTakeover(&overviewTakeover{Daemons: []daemonIdentity{first}, Recovered: []string{"game-old"}}), errPartial)
	first.Generation = "injected\nvalue"
	msg := upgradeGapNotice("id\n", "node\n", []daemonTakeoverGap{{Expected: first}})
	require.NotContains(t, msg, "\n")
	require.Contains(t, msg, `injected\nvalue`)
}
