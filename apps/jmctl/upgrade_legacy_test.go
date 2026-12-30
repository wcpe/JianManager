package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUpgradeLegacyDaemonEvidenceIsPartial(t *testing.T) {
	for _, legacyInput := range []bool{false, true} {
		t.Run(map[bool]string{false: "rollback-to-legacy", true: "legacy-checkpoint"}[legacyInput], func(t *testing.T) {
			f := newManagedUpgradeFixture(t)
			f.opts.role, f.opts.worker = "worker", "lobby"
			original := f.healthy
			wantVersion := "v2"
			if legacyInput {
				f.uncertainStop = true
				_, err := f.run()
				require.ErrorIs(t, err, errPartial)
				m, err := loadJmctlManifest(f.opts.root)
				require.NoError(t, err)
				m.PendingUpgrade.Daemons = nil
				require.NotEmpty(t, m.PendingUpgrade.NodeUUID)
				require.NoError(t, writeJmctlManifest(f.opts.root, m))
				f.uncertainStop = false
			} else {
				_, err := f.run()
				require.NoError(t, err)
				f.opts.action, f.opts.source = "rollback", ""
				wantVersion = "v1"
			}
			f.healthy = func(ctx context.Context, c componentTarget, node string) (string, error) {
				if node == "" {
					return original(ctx, c, node)
				}
				if legacyInput {
					return upgradeTestTakeover(c, node, []daemonIdentity{})
				}
				return upgradeTestTakeover(c, node, nil)
			}
			_, err := f.run()
			require.ErrorIs(t, err, errPartial)
			require.ErrorContains(t, err, "无法验证")
			m, err := loadJmctlManifest(f.opts.root)
			require.NoError(t, err)
			require.False(t, m.hasPendingOperation())
			require.Nil(t, m.PendingUpgrade)
			require.Equal(t, "partial", m.LastOperation.Phase)
			require.Equal(t, wantVersion, m.LastOperation.Version)
			require.Contains(t, upgradeGapNotice(m.LastOperation.ID, m.LastOperation.AffectedWorker, m.LastOperation.DaemonGaps), "无法验证")
		})
	}
}

func TestUpgradeLegacyPreviewAndPIDReuse(t *testing.T) {
	old := daemonIdentity{InstanceUUID: "before", WrapperPID: 10, JavaPID: 11, Generation: "old"}
	added := daemonIdentity{InstanceUUID: "after", WrapperPID: 10, JavaPID: 21, Generation: "new"}
	p := upgradePending{Action: "rollback", NodeUUID: "lobby", Daemons: []daemonIdentity{old}}
	require.NoError(t, p.mergeDaemons([]daemonIdentity{added}))
	require.Error(t, p.mergeDaemons([]daemonIdentity{old, added}))
	require.NoError(t, p.mergeDaemons(nil))
	err := p.checkTakeover(&overviewTakeover{Recovered: []string{"after"}, Daemons: []daemonIdentity{added}})
	var loss *upgradeTakeoverLoss
	require.ErrorAs(t, err, &loss)
	require.Equal(t, []daemonTakeoverGap{{Expected: old}}, loss.gaps)
	require.ErrorIs(t, p.checkTakeover(&overviewTakeover{Pending: []string{"before"}}), errTakeoverUnknown)
	require.ErrorIs(t, p.checkTakeover(&overviewTakeover{Daemons: []daemonIdentity{old, added}}), errTakeoverUnknown)
}
