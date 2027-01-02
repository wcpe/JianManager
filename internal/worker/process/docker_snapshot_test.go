package process

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	ct "github.com/moby/moby/api/types/container"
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

type cancelBeforeStartClient struct {
	*fakeDockerClient
	record string
	cancel context.CancelFunc
}

func (c *cancelBeforeStartClient) DockerDaemon(ctx context.Context) (string, error) {
	if _, err := os.Stat(c.record); err == nil {
		c.cancel()
	}
	return c.fakeDockerClient.DockerDaemon(ctx)
}

func TestDockerCancelAfterRecordingBeforeStart(t *testing.T) {
	m, d, _ := prepareReceiptDocker(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cli := &cancelBeforeStartClient{newFakeDockerClient(), filepath.Join(m.pidDir, dockerRunName("fakecontainerid0001")), cancel}
	d.newClient = func() (dockerAPI, error) { return cli, nil }
	err := m.StartContext(ctx, d.spec.UUID)
	require.ErrorIs(t, err, context.Canceled)
	require.NoFileExists(t, cli.record)
	require.Equal(t, StateStopped, m.instances[d.spec.UUID].State)
}

type snapshotInspectClient struct {
	*fakeDockerClient
	calls int
}

func (c *snapshotInspectClient) ContainerInspect(ctx context.Context, id string) (ct.InspectResponse, error) {
	c.calls++
	return c.fakeDockerClient.ContainerInspect(ctx, id)
}

func TestDockerSnapshotPID(t *testing.T) {
	m, d, _ := prepareReceiptDocker(t)
	cli := &snapshotInspectClient{fakeDockerClient: newFakeDockerClient()}
	d.cli = cli
	d.containerID = "sample"
	d.state = StateRunning
	m.instances[d.spec.UUID].State = StateRunning
	states := m.GetAllInstanceStates()
	require.Equal(t, 4242, states[0].PID)
	before := cli.calls
	dir := t.TempDir()
	require.NoError(t, m.WriteInstanceIndex(dir))
	require.Equal(t, before, cli.calls, "写清单不得在管理器读锁内访问引擎")
	raw, err := os.ReadFile(filepath.Join(dir, InstanceIndexFilename))
	require.NoError(t, err)
	index, err := DecodeInstanceIndex(raw, false)
	require.NoError(t, err)
	require.Equal(t, 4242, index.Instances[0].PID)
}
