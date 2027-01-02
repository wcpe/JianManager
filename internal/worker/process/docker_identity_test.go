package process

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	ct "github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"
)

type replacedEngineClient struct {
	*fakeDockerClient
	changed atomic.Bool
}

func (c *replacedEngineClient) DockerDaemon(ctx context.Context) (string, error) {
	if c.changed.Load() {
		return "other", nil
	}
	return c.fakeDockerClient.DockerDaemon(ctx)
}
func (c *replacedEngineClient) ContainerKill(context.Context, string, string) error {
	return errdefs.ErrNotFound
}
func (c *replacedEngineClient) ContainerRemove(context.Context, string, client.ContainerRemoveOptions) error {
	return errdefs.ErrNotFound
}
func TestDockerIdentityRejectsReplacedEngineOnKill(t *testing.T) {
	m, d, f := prepareReceiptDocker(t)
	c := &replacedEngineClient{fakeDockerClient: f.fakeDockerClient}
	d.newClient = func() (dockerAPI, error) { return c, nil }
	require.NoError(t, m.StartContext(t.Context(), d.spec.UUID))
	file := filepath.Join(m.pidDir, dockerRunName(d.containerID))
	require.FileExists(t, file)
	c.changed.Store(true)
	_, before := m.dockerStartProof(t.Context(), c)
	result := m.Kill(d.spec.UUID)
	require.ErrorIs(t, before, errDockerBinding)
	require.Error(t, result)
	require.Equal(t, StateRunning, m.instances[d.spec.UUID].State)
	require.Same(t, d, m.instances[d.spec.UUID].strategy)
	require.FileExists(t, file)
}
func TestDockerIdentityBackupAndRemoval(t *testing.T) {
	for _, mode := range []string{"same", "replaced", "renamed"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			m := NewManager(dir)
			owner, err := m.dockerOwner()
			require.NoError(t, err)
			id := "demo"
			m.instances[id] = &Instance{UUID: id, State: StateStopped, WorkDir: t.TempDir(), processType: ProcessTypeDocker}
			labels := map[string]string{containerManagedLabelKey: containerManagedLabelValue, containerInstanceLabelKey: id, containerWorkerLabelKey: owner}
			name := "/jianmanager-demo"
			if mode == "renamed" {
				name = "/retained-demo"
			}
			fakePreflightDocker(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/version"):
					w.Write([]byte(`{"ApiVersion":"1.47"}`))
				case strings.HasSuffix(r.URL.Path, "/info"):
					daemon := "test-engine"
					if mode == "replaced" {
						daemon = "other"
					}
					json.NewEncoder(w).Encode(map[string]string{"ID": daemon})
				case strings.HasSuffix(r.URL.Path, "/containers/json"):
					if mode == "replaced" {
						w.Write([]byte("[]"))
						return
					}
					json.NewEncoder(w).Encode([]ct.Summary{{ID: "running-id", Names: []string{name}, State: "running", Labels: labels}})
				case strings.HasSuffix(r.URL.Path, "/containers/jianmanager-demo/json") || strings.HasSuffix(r.URL.Path, "/containers/running-id/json"):
					if mode == "replaced" || (mode == "renamed" && strings.Contains(r.URL.Path, "jianmanager-demo")) {
						http.Error(w, "missing", 404)
						return
					}
					w.Write([]byte(`{"Id":"running-id","State":{"Running":true,"Status":"running","Pid":88},"HostConfig":{"RestartPolicy":{"Name":"no"}}}`))
				default:
					t.Errorf("unexpected %v", r.URL)
				}
			})
			cli := newFakeDockerClient()
			seedDockerBinding(t, m, cli)
			proof, err := m.dockerBinding(t.Context(), cli, "")
			require.NoError(t, err)
			require.NoError(t, m.saveDockerRun(id, "running-id", proof))
			evidence := m.ProbeInstanceEvidence([]string{id})
			if mode == "replaced" {
				require.Empty(t, evidence, "更换引擎不能确认实例已经停止")
			} else {
				require.Len(t, evidence, 1)
				require.True(t, evidence[0].ContainerRunning)
			}
			offline := VerifyOfflineDocker(t.Context(), dir)
			_, release, backup := m.BeginWorldBackup(t.Context(), id)
			if release != nil {
				release()
			}
			remove := m.Remove(id)
			require.Error(t, offline)
			require.ErrorIs(t, backup, ErrWorldBackupNotStopped)
			require.Error(t, remove)
			require.NotNil(t, m.instances[id])
		})
	}
}
func TestDockerIdentityRenamedBeforeStart(t *testing.T) {
	for _, renamed := range []bool{false, true} {
		m, d, f := prepareReceiptDocker(t)
		dir := t.TempDir()
		d.spec.WorkDir = dir
		m.instances[d.spec.UUID].WorkDir = dir
		saved, err := m.dockerBinding(t.Context(), f, "")
		require.NoError(t, err)
		require.NoError(t, m.persistDockerBinding(saved))
		owner, err := m.dockerOwner()
		require.NoError(t, err)
		require.NoError(t, m.saveDockerRun(d.spec.UUID, "old-live", saved))
		name := "/" + containerNamePrefix + d.spec.UUID
		if renamed {
			name = "/renamed"
		}
		f.items = []ct.Summary{{ID: "old-live", State: "running", Names: []string{name}, Mounts: []ct.MountPoint{{Source: dir, Destination: containerWorkDir, Type: "bind"}}, Labels: map[string]string{containerManagedLabelKey: containerManagedLabelValue, containerInstanceLabelKey: d.spec.UUID, containerWorkerLabelKey: owner}}}
		start := m.StartContext(t.Context(), d.spec.UUID)
		require.Error(t, start)
		require.Zero(t, f.created)
		require.FileExists(t, filepath.Join(m.pidDir, dockerRunName("old-live")))
		require.NoFileExists(t, filepath.Join(m.pidDir, dockerRunName("fakecontainerid0001")))
	}
}
func TestDockerIdentityFirstFailureAcrossRestart(t *testing.T) {
	m, d, _ := prepareReceiptDocker(t)
	cli := &initialEngine{newFakeDockerClient(), "initial", "list"}
	d.newClient = func() (dockerAPI, error) { return cli, nil }
	err := m.StartContext(t.Context(), d.spec.UUID)
	require.ErrorContains(t, err, "list failed")
	m.instances["other"] = &Instance{UUID: "other", State: StateRunning, processType: ProcessTypeDirect}
	m.markStrategyState("other", StateStopped)
	require.True(t, m.waitInstanceIndexIdle(4*time.Second))
	require.FileExists(t, filepath.Join(m.pidDir, InstanceIndexFilename))
	require.NoFileExists(t, filepath.Join(m.pidDir, DockerBindingFile))
	fresh := NewManager(m.pidDir)
	freshD := newDockerStrategy(fresh, d.spec)
	freshD.cli = &initialEngine{newFakeDockerClient(), "correct", "list"}
	require.ErrorContains(t, freshD.Start(t.Context()), "list failed")
	require.NoError(t, VerifyOfflineDocker(t.Context(), m.pidDir))
	require.NoError(t, CheckDockerUpgrade(t.Context(), m.pidDir))
	require.NoError(t, fresh.WriteInstanceIndex(fresh.pidDir))
	require.NoError(t, freshD.Close())
}

func TestDockerIdentityRejectsInvalidFreshMarker(t *testing.T) {
	for _, data := range []string{
		`{"instances":[{"uuid":"a","processType":"docker","state":"RUNNING","dockerNeverStarted":true}]}`,
		`{"instances":[{"uuid":"a","processType":"docker","state":"STOPPED","pid":5,"dockerNeverStarted":true}]}`,
		`{"instances":[{"uuid":"a","processType":"direct","state":"STOPPED","dockerNeverStarted":true}]}`,
	} {
		_, err := DecodeInstanceIndex([]byte(data), false)
		require.Error(t, err)
	}
}

func TestDockerIdentityDetectsMountWithoutLabels(t *testing.T) {
	m, d, f := prepareReceiptDocker(t)
	parent := t.TempDir()
	dir := filepath.Join(parent, "world")
	other := filepath.Join(parent, "world-old")
	for _, path := range []string{parent, dir, filepath.Join(dir, "region"), other} {
		c := ct.Summary{ID: "foreign", State: "running", Names: []string{"/other"}, Mounts: []ct.MountPoint{{Type: mount.TypeBind, Source: path, Destination: "/files"}}}
		f.items = []ct.Summary{c}
		err := m.checkDockerTarget(t.Context(), f, d.spec.UUID, dir, "", true)
		if path == other {
			require.NoError(t, err)
		} else {
			require.Error(t, err)
		}
		require.False(t, f.removed)
	}
}

func TestDockerIdentityMissingFromListRechecksStoredID(t *testing.T) {
	m, d, f := prepareReceiptDocker(t)
	proof, err := m.dockerBinding(t.Context(), f, "")
	require.NoError(t, err)
	require.NoError(t, m.persistDockerBinding(proof))
	require.NoError(t, m.saveDockerRun(d.spec.UUID, "fakecontainerid0001", proof))
	require.Error(t, m.checkDockerTarget(t.Context(), f, d.spec.UUID, "", proof, true))
	require.FileExists(t, filepath.Join(m.pidDir, dockerRunName("fakecontainerid0001")))
	require.False(t, f.removed)
}

func TestDockerIdentityOrphanReplacedAfterScan(t *testing.T) {
	m := NewManager(t.TempDir())
	owner, err := m.dockerOwner()
	require.NoError(t, err)
	var replaced atomic.Bool
	fakePreflightDocker(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/info") {
			_, _ = w.Write([]byte(`{"ID":"test-engine"}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/containers/json") {
			id := "original"
			if replaced.Load() {
				id = "next"
			}
			_ = json.NewEncoder(w).Encode([]ct.Summary{{ID: id, Names: []string{"/jianmanager-demo"}, State: "exited",
				Labels: map[string]string{containerWorkerLabelKey: owner, containerInstanceLabelKey: "demo", containerManagedLabelKey: containerManagedLabelValue}}})
			return
		}
		http.Error(w, "missing", 404)
	})
	seedDockerBinding(t, m, newFakeDockerClient())
	scanner := NewOrphanScanner(m, time.Minute, OrphanPolicyAuto)
	list := scanner.listContainers
	scanner.listContainers = func(ctx context.Context) ([]ManagedContainer, error) {
		items, err := list(ctx)
		replaced.Store(true)
		return items, err
	}
	found := scanner.scanDockerLeftovers(t.Context())
	require.Len(t, found, 1)
	require.False(t, found[0].Disposed)
}

// 退出回执会在 Stop 返回前或返回后异步到达。清理运行记录不能使并行身份复核误判引擎已切换。
func TestDockerIdentityConcurrentExitReceipt(t *testing.T) {
	m := NewManager(t.TempDir())
	cli := newFakeDockerClient()
	proof, err := m.dockerBinding(t.Context(), cli, "")
	require.NoError(t, err)
	require.NoError(t, m.persistDockerBinding(proof))
	for i := range 8 {
		require.NoError(t, m.saveDockerRun("other", fmt.Sprintf("active-%d", i), proof))
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		for ctx.Err() == nil {
			got, err := m.dockerStartProof(ctx, cli)
			if err != nil && ctx.Err() == nil {
				done <- err
				return
			}
			if err == nil && got != proof {
				done <- errDockerBinding
				return
			}
		}
		done <- nil
	}()
	for i := range 64 {
		id := fmt.Sprintf("exiting-%d", i)
		require.NoError(t, m.saveDockerRun("stopping", id, proof))
		m.forgetExitedDockerRun(id, proof)
	}
	cancel()
	require.NoError(t, <-done)
}
