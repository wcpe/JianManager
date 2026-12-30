package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUpgradeRecoveryBindsRunningPanelGeneration(t *testing.T) {
	f := newManagedUpgradeFixture(t)
	f.opts.role = "control-plane"
	f.stopped[""] = true
	orig := f.switchService
	f.switchService = func(ctx context.Context, root string, b, a jmctlManifestComponent, reg bool) error {
		require.NoError(t, orig(ctx, root, b, a, reg))
		f.stopped[""] = false
		panic("切换后主机自启")
	}
	require.PanicsWithValue(t, "切换后主机自启", func() { _, _ = f.run() })
	f.switchService = orig
	f.events = nil
	f.opts.dryRun = true
	preview, err := f.run()
	require.NoError(t, err)
	observed := fleetObservation{Running: true, PID: 11, Generation: 23}
	f.opts.dryRun, f.opts.expected = false, preview.Fingerprint
	f.running = func(context.Context, componentTarget) (fleetObservation, error) { return observed, nil }
	_, err = f.run()
	require.ErrorIs(t, err, errRefused)
	require.Empty(t, f.events)

	f.opts.expected = ""
	calls := 0
	f.running = func(context.Context, componentTarget) (fleetObservation, error) {
		calls++
		if calls == 2 {
			observed.Generation++
		}
		return observed, nil
	}
	_, err = f.run()
	require.ErrorIs(t, err, errRefused)
	require.Empty(t, f.events)

	run := f.lifecycle
	f.lifecycle = func(ctx context.Context, c componentTarget, act serviceAction, o controlFlags) (any, error) {
		require.Equal(t, &observed, o.expected)
		return run(ctx, c, act, o)
	}
	_, err = f.run()
	require.NoError(t, err)
	require.Equal(t, []string{"stop control-plane/ v2"}, f.events)
}

func TestUpgradeCheckpointOmitsUnavailableDaemonList(t *testing.T) {
	for _, role := range []string{"control-plane", "jmctl", "worker"} {
		raw, err := json.Marshal(upgradePending{Role: role})
		require.NoError(t, err)
		require.NotContains(t, string(raw), `"daemons"`)
	}
	raw, err := json.Marshal(upgradePending{Role: "worker", Daemons: []daemonIdentity{}})
	require.NoError(t, err)
	require.Contains(t, string(raw), `"daemons":[]`)
}
