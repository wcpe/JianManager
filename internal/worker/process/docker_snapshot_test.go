package process

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDockerFirstFailureSnapshotTiming(t *testing.T) {
	for _, when := range []string{"before", "during", "after", "cancel"} {
		t.Run(when, func(t *testing.T) {
			m, d, _ := prepareReceiptDocker(t)
			m.instances["other"] = &Instance{UUID: "other", State: StateRunning, processType: ProcessTypeDirect}
			snapshot := func() {
				m.markStrategyState("other", StateStopped)
				require.True(t, m.waitInstanceIndexIdle(4*time.Second))
			}
			cli := &initialEngine{newFakeDockerClient(), "first", "list"}
			d.newClient = func() (dockerAPI, error) { return cli, nil }
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			m.SetStateChangeHandler(func(id string, old, next InstanceState) {
				if id == d.spec.UUID && next == StateStarting && (when == "during" || when == "cancel") {
					snapshot()
					if when == "cancel" {
						cancel()
					}
				}
			})
			if when == "before" {
				snapshot()
			}
			e := m.StartContext(ctx, d.spec.UUID)
			if when == "cancel" {
				require.ErrorIs(t, e, context.Canceled)
			} else {
				require.ErrorContains(t, e, "list failed")
			}
			if when == "after" {
				snapshot()
			}
			// 操作返回后随时可能重启 Worker，不能靠测试先等后台写盘才能得到终态。
			m.indexMu.Lock()
			pending := m.indexDone != nil
			m.indexMu.Unlock()
			require.False(t, pending)
			raw, err := os.ReadFile(filepath.Join(m.pidDir, InstanceIndexFilename))
			require.NoError(t, err)
			idx, err := DecodeInstanceIndex(raw, false)
			require.NoError(t, err)
			var rec InstanceEntry
			for _, r := range idx.Instances {
				if r.UUID == d.spec.UUID {
					rec = r
				}
			}
			next := NewManager(m.pidDir)
			attempt := newDockerStrategy(next, d.spec)
			attempt.cli = &initialEngine{newFakeDockerClient(), "second", "list"}
			again := attempt.Start(t.Context())
			require.True(t, rec.DockerNeverStarted)
			require.ErrorContains(t, again, "list failed")
			require.NoError(t, VerifyOfflineDocker(t.Context(), m.pidDir))
			require.NoError(t, attempt.Close())
		})
	}
}
