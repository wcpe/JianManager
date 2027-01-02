package process

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	containertypes "github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/stretchr/testify/require"
)

// 只给停机预检提供只读的回环 Engine 接口。旧代启动仍使用内存中的 attach 和 Wait。
func fakePreflightDocker(t *testing.T, serve func(http.ResponseWriter, *http.Request)) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_ping" {
			w.Header().Set("API-Version", "1.47")
			return
		}
		if r.Method != http.MethodGet {
			t.Errorf("预检不得修改容器: %s", r.Method)
			http.Error(w, "unexpected", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		serve(w, r)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("DOCKER_HOST", "tcp://"+srv.Listener.Addr().String())
	t.Setenv("DOCKER_TLS_VERIFY", "")
	t.Setenv("DOCKER_CERT_PATH", "")
	t.Setenv("DOCKER_API_VERSION", "1.47")
}

func TestDockerPreflightAfterWorkerCrash(t *testing.T) {
	root := t.TempDir()
	// 引擎未能返回清单。哪怕没有实例快照，已提交给引擎的启动也必须可追溯。
	fakePreflightDocker(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	})
	fake := newFakeDockerClient()
	d := newDockerStrategyWithFake(NewManager(root), CommandSpec{UUID: "server-a", Image: "example"}, fake)
	require.NoError(t, d.Start(t.Context()))
	t.Cleanup(func() {
		_ = d.Close()
		fake.signalExit(0)
		d.wg.Wait()
		require.True(t, d.mgr.waitInstanceIndexIdle(3*time.Second))
	})
	// 模拟 Worker 异常退出，attach 已断开，容器和引擎都独立于旧 Worker。
	require.NoError(t, d.Close())
	owner, err := d.mgr.dockerOwner()
	require.NoError(t, err)
	require.Equal(t, owner, fake.createConfig.Labels[containerWorkerLabelKey])
	require.FileExists(t, filepath.Join(root, dockerRunName(d.containerID)))
	for range 2 {
		e := NewManager(root).SnapshotStop(t.Context())
		require.False(t, EvaluateStopPreflight(e).Allowed, "旧代容器未核实，不能判为空载")
	}
}

func TestDockerPreflightRequiresCurrentHandleForRunningContainer(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root)
	owner, err := m.dockerOwner()
	require.NoError(t, err)
	fake := &managedTestDocker{fakeDockerClient: newFakeDockerClient(), restart: containertypes.RestartPolicyDisabled}
	d := newDockerStrategy(m, CommandSpec{UUID: "docker-a", Image: "example"})
	d.cli = fake
	var changed atomic.Bool
	fakePreflightDocker(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/info") {
			_ = json.NewEncoder(w).Encode(map[string]string{"ID": "test-engine"})
			return
		}
		c := containertypes.Summary{
			ID: "fakecontainerid0001", Names: []string{"/jianmanager-docker-a"}, State: "running",
			Labels: map[string]string{containerManagedLabelKey: containerManagedLabelValue, containerInstanceLabelKey: "docker-a", containerWorkerLabelKey: owner},
		}
		if changed.Load() {
			c.State = "exited"
		}
		_ = json.NewEncoder(w).Encode([]containertypes.Summary{c})
	})
	require.NoError(t, d.Start(t.Context()))
	t.Cleanup(func() {
		_ = d.Close()
		fake.signalExit(0)
		d.wg.Wait()
	})
	m.instances["docker-a"] = &Instance{UUID: "docker-a", State: StateRunning, processType: ProcessTypeDocker, strategy: d}
	result := EvaluateStopPreflight(m.SnapshotStop(t.Context()))
	require.True(t, result.Allowed)
	require.True(t, result.RequiresConfirmation)
	changed.Store(true)
	require.False(t, EvaluateStopPreflight(m.SnapshotStop(t.Context())).Allowed)
	changed.Store(false)
	require.NoError(t, d.Close())
	require.False(t, EvaluateStopPreflight(NewManager(root).SnapshotStop(t.Context())).Allowed)
	require.ErrorContains(t, VerifyOfflineDocker(t.Context(), root), "Docker")
	require.NoError(t, VerifyOfflineDocker(t.Context(), t.TempDir()))
}

func TestDockerPreflightLegacyContainer(t *testing.T) {
	for _, sameRoot := range []bool{true, false} {
		t.Run(map[bool]string{true: "本节点", false: "其他节点"}[sameRoot], func(t *testing.T) {
			root := t.TempDir()
			work := filepath.Join(root, "lobby")
			require.NoError(t, os.Mkdir(work, 0700))
			if !sameRoot {
				work = t.TempDir()
			}
			c := containertypes.Summary{
				ID: "legacy-a", Names: []string{"/jianmanager-server-a"}, State: "running",
				Labels: map[string]string{containerManagedLabelKey: containerManagedLabelValue, containerInstanceLabelKey: "server-a"},
				Mounts: []containertypes.MountPoint{{Type: mount.TypeBind, Source: work, Destination: containerWorkDir}},
			}
			fakePreflightDocker(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/containers/json") {
					_ = json.NewEncoder(w).Encode([]containertypes.Summary{c})
					return
				}
				http.Error(w, "unexpected", http.StatusBadRequest)
			})
			e := NewManager(root).SnapshotStop(t.Context())
			require.Equal(t, !sameRoot, EvaluateStopPreflight(e).Allowed)
		})
	}
}

func TestDockerPreflightRechecksOriginalID(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root)
	owner, err := m.dockerOwner()
	require.NoError(t, err)
	const id = "first-container"
	var phase atomic.Int32
	fakePreflightDocker(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/info"):
			_, _ = w.Write([]byte(`{"ID":"test-engine"}`))
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			// 改名后不在名称过滤结果里，仍须按完整 ID 查证。
			query := r.URL.Query()
			if query.Get("all") != "1" || query.Get("limit") == "" || query.Get("filters") != "" {
				t.Errorf("容器清单缺少上限或忽略了改名与挂载: %s", r.URL)
			}
			_, _ = w.Write([]byte("[]"))
		case strings.HasSuffix(r.URL.Path, "/containers/"+id+"/json"):
			labels := map[string]string{containerManagedLabelKey: containerManagedLabelValue, containerInstanceLabelKey: "server-a", containerWorkerLabelKey: owner}
			state := &containertypes.State{Status: "exited"}
			policy := containertypes.RestartPolicyDisabled
			switch phase.Load() {
			case 0:
				state.Status, state.Running, state.Pid = "running", true, 54
			case 1:
				labels[containerWorkerLabelKey] = "other-worker"
			case 2:
				policy = containertypes.RestartPolicyAlways
			case 3:
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			case 4:
				http.Error(w, "missing", http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(containertypes.InspectResponse{
				ID: id, Name: "/" + containerNamePrefix + "server-a", State: state,
				HostConfig: &containertypes.HostConfig{RestartPolicy: containertypes.RestartPolicy{Name: policy}},
				Config:     &containertypes.Config{Labels: labels},
			})
		default:
			t.Errorf("预检未按原 ID 查询: %s", r.URL.Path)
			http.Error(w, "unexpected", http.StatusBadRequest)
		}
	})
	seedDockerBinding(t, m, newFakeDockerClient())
	require.NoError(t, m.saveDockerRun("server-a", id, ""))
	for i := range 6 {
		phase.Store(int32(i))
		e := NewManager(root).SnapshotStop(t.Context())
		require.Equal(t, i >= 4, EvaluateStopPreflight(e).Allowed, "阶段 %d", i)
		require.FileExists(t, filepath.Join(root, dockerRunName(id)), "预检必须只读")
	}
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:0")
	require.False(t, NewManager(root).SnapshotStop(t.Context()).LoadKnown)
}

func TestDockerPreflightRenamedLegacyContainer(t *testing.T) {
	root := t.TempDir()
	raw, err := json.Marshal(InstanceIndex{Instances: []InstanceEntry{{UUID: "one", ProcessType: string(ProcessTypeDocker), State: string(StateRunning)}}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, InstanceIndexFilename), raw, 0600))
	fakePreflightDocker(t, func(w http.ResponseWriter, r *http.Request) {
		list := []containertypes.Summary{}
		if r.URL.Query().Get("filters") == "" {
			list = append(list, containertypes.Summary{
				ID: "renamed", Names: []string{"/renamed"}, State: "running",
				Labels: map[string]string{containerManagedLabelKey: containerManagedLabelValue, containerInstanceLabelKey: "one"},
			})
		}
		_ = json.NewEncoder(w).Encode(list)
	})
	require.False(t, EvaluateStopPreflight(NewManager(root).SnapshotStop(t.Context())).Allowed)
	require.ErrorContains(t, VerifyOfflineDocker(t.Context(), root), "Docker")
}

func TestVerifyOfflineDockerOnlyQueriesLocalEngineWithEvidence(t *testing.T) {
	root := t.TempDir()
	var calls atomic.Int32
	fakePreflightDocker(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if strings.HasSuffix(r.URL.Path, "/version") {
			_, _ = w.Write([]byte(`{"ApiVersion":"1.47"}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/info") {
			_, _ = w.Write([]byte(`{"ID":"test-engine"}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/containers/old/json") {
			http.Error(w, "missing", http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte("[]"))
	})
	require.NoError(t, VerifyOfflineDocker(t.Context(), filepath.Join(root, "missing")))
	require.NoError(t, VerifyOfflineDocker(t.Context(), root))
	require.Zero(t, calls.Load())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, VerifyOfflineDocker(ctx, root), context.Canceled)
	for _, bad := range []string{"{", `{"instances":[{"processType":"docker"}]}`} {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, InstanceIndexFilename), []byte(bad), 0600))
		require.ErrorContains(t, VerifyOfflineDocker(t.Context(), dir), "Docker")
	}
	require.Zero(t, calls.Load())
	require.True(t, localDockerEndpoint(""))
	m := NewManager(root)
	require.NoError(t, m.saveDockerRun("server-a", "old", ""))
	require.ErrorIs(t, VerifyOfflineDocker(t.Context(), root), errDockerUnbound)
	seedDockerBinding(t, m, newFakeDockerClient())
	require.NoError(t, VerifyOfflineDocker(t.Context(), root))
	require.EqualValues(t, 5, calls.Load())
	// 在非本机端点的记录上直接拒绝，不发网络请求。
	m.forgetDockerRun("old")
	for _, host := range []string{"tcp://example.invalid:2375", "tcp://192.0.2.1:2376", "npipe:////remote/pipe/docker_engine", "unix://relative"} {
		require.False(t, localDockerEndpoint(host))
	}
	t.Setenv("DOCKER_HOST", "tcp://example.invalid:2375")
	require.ErrorContains(t, VerifyOfflineDocker(t.Context(), root), "Docker")
	require.NoError(t, VerifyOfflineDocker(t.Context(), t.TempDir()))
	require.NoError(t, m.saveDockerRun("server-a", "foreign", ""))
	require.ErrorContains(t, VerifyOfflineDocker(t.Context(), root), "Docker")
}

func TestDockerDetachedRejectsOtherWorker(t *testing.T) {
	fakePreflightDocker(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/info") {
			_, _ = w.Write([]byte(`{"ID":"test-engine"}`))
			return
		}
		list := []containertypes.Summary{{
			ID: "other", Names: []string{"/jianmanager-server-a"}, State: "exited",
			Labels: map[string]string{containerManagedLabelKey: containerManagedLabelValue, containerInstanceLabelKey: "server-a", containerWorkerLabelKey: "other"},
		}}
		_ = json.NewEncoder(w).Encode(list)
	})
	require.ErrorContains(t, verifyDetachedDocker(NewManager(t.TempDir()), "server-a"), "不属于当前节点")
}

func TestDockerPreflightRejectsUnusableRunRecord(t *testing.T) {
	root := t.TempDir()
	fakePreflightDocker(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("[]"))
	})
	m := NewManager(root)
	// 旧回执不得移除同一实例后来创建的容器记录。
	require.NoError(t, m.saveDockerRun("server-a", "old", ""))
	require.NoError(t, m.saveDockerRun("server-a", "new", ""))
	m.forgetDockerRun("old")
	require.NoFileExists(t, filepath.Join(root, dockerRunName("old")))
	path := filepath.Join(root, dockerRunName("new"))
	require.FileExists(t, path)
	require.NoError(t, os.WriteFile(path, []byte("{"), 0600))
	require.False(t, m.SnapshotStop(t.Context()).LoadKnown)
}

func TestDockerPreflightUnavailableWithoutDocker(t *testing.T) {
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:0")
	t.Setenv("DOCKER_TLS_VERIFY", "")
	t.Setenv("DOCKER_CERT_PATH", "")
	root := t.TempDir()
	index := filepath.Join(root, InstanceIndexFilename)
	for _, kind := range []ProcessType{ProcessTypeDaemon, ProcessTypeDirect, ProcessTypeDocker} {
		raw, err := json.Marshal(InstanceIndex{Instances: []InstanceEntry{{UUID: "one", ProcessType: string(kind), State: string(StateRunning)}}})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(index, raw, 0600))
		e := NewManager(root).SnapshotStop(t.Context())
		require.Equal(t, kind != ProcessTypeDocker, EvaluateStopPreflight(e).Allowed, "类型 %s", kind)
	}
}

func TestDockerRunWriteFailurePreventsLaunch(t *testing.T) {
	root := t.TempDir()
	require.Error(t, NewManager("").saveDockerRun("server-a", "id", ""))
	require.Error(t, NewManager(root).saveDockerRun("", "", ""))
	// 先完成身份登记，单独模拟容器创建后的记录落盘失败。
	seedDockerBinding(t, NewManager(root), newFakeDockerClient())
	// 预检通过后再以同名目录模拟落盘被拒，避免只测到历史记录检查。
	fake := newFakeDockerClient()
	fake.onCreate = func() { require.NoError(t, os.Mkdir(filepath.Join(root, dockerRunName("fakecontainerid0001")), 0700)) }
	d := newDockerStrategyWithFake(NewManager(root), CommandSpec{UUID: "server-a", Image: "example"}, fake)
	require.ErrorContains(t, d.Start(t.Context()), "记录容器启动信息失败")
	require.False(t, fake.started)
	require.NoError(t, d.Close())
	require.NoError(t, fake.attachConn.Close())
}

func TestOldEngineStopPreflight(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		known, ok  bool
	}{
		{"empty", "[]", false, true},
		{"unrelated", "[{\"Id\":\"abc\",\"Names\":[\"/other\"],\"Labels\":{},\"Mounts\":[]}]", false, true},
		{"legacy name", "[{\"Id\":\"abc\",\"Names\":[\"/" + containerNamePrefix + "old\"],\"Labels\":{},\"Mounts\":[]}]", false, false},
		{"managed label", "[{\"Id\":\"abc\",\"Names\":[\"/unknown\"],\"Labels\":{\"" + containerManagedLabelKey + "\":\"" + containerManagedLabelValue + "\"},\"Mounts\":[]}]", false, false},
		{"unreadable", "[{", false, false},
		{"incomplete", "[{}]", false, false},
		{"unknown", "null", false, false},
		{"registered", "[]", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "direct.log"), []byte("test"), 0600))
			manager := NewManager(dir)
			engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet && r.Method != http.MethodHead {
					t.Error("预检不能写容器")
				}
				if r.URL.Path == "/_ping" {
					w.Header().Set("API-Version", "1.39")
					return
				}
				if strings.HasSuffix(r.URL.Path, "/version") {
					_, _ = w.Write([]byte("{\"ApiVersion\":\"1.39\"}"))
					return
				}
				if r.URL.Path != "/v1.39/containers/json" {
					http.Error(w, "client too new", 400)
					return
				}
				if r.URL.Query().Get("all") != "1" {
					t.Error("必须包含已停止容器")
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer engine.Close()
			t.Setenv("DOCKER_HOST", "tcp://"+engine.Listener.Addr().String())
			for _, k := range []string{"DOCKER_CERT_PATH", "DOCKER_TLS_VERIFY", "DOCKER_API_VERSION"} {
				t.Setenv(k, "")
			}
			if tc.known {
				require.NoError(t, manager.saveDockerRun("server-a", "prior", ""))
			}
			if tc.known {
				require.ErrorContains(t, CheckDockerUpgrade(t.Context(), dir), "1.40")
			} else {
				require.NoError(t, CheckDockerUpgrade(t.Context(), dir))
			}
			e := manager.SnapshotStop(t.Context())
			require.Equal(t, tc.ok, e.LoadKnown)
			if tc.ok {
				require.Empty(t, EvaluateStopPreflight(e).Blockers)
			}
		})
	}
}

func TestUpgradeUsesRecordedEngine(t *testing.T) {
	dir := t.TempDir()
	other := t.TempDir()
	client := NewManager(dir)
	calls := atomic.Int32{}
	fakePreflightDocker(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if strings.HasSuffix(r.URL.Path, "/info") {
			_ = json.NewEncoder(w).Encode(map[string]string{"ID": "test-engine"})
			return
		}
		_, _ = w.Write([]byte("{\"ApiVersion\":\"1.47\",\"Version\":\"test\"}"))
	})
	original := os.Getenv("DOCKER_HOST")
	seedDockerBinding(t, client, newFakeDockerClient())
	require.NoError(t, client.saveDockerRun("mine", "prior", ""))
	endpoint, err := VerifyUpgradeEngine(t.Context(), dir, "")
	require.NoError(t, err)
	require.NotEmpty(t, endpoint)
	count := calls.Load()
	require.Positive(t, count)
	fakePreflightDocker(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte("{\"ApiVersion\":\"1.47\",\"Version\":\"other\"}"))
	})
	require.Error(t, CheckDockerUpgrade(t.Context(), dir))
	require.Equal(t, count, calls.Load(), "不能改用交互终端指向的另一台引擎")
	_, err = VerifyUpgradeEngine(t.Context(), other, endpoint)
	require.ErrorContains(t, err, "端点")
	t.Setenv("DOCKER_HOST", original)
	file := dockerRunName("prior")
	raw, err := os.ReadFile(filepath.Join(dir, file))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(other, file), raw, 0600))
	require.Error(t, CheckDockerUpgrade(t.Context(), other))
	require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte("{}"), 0600))
	require.Error(t, CheckDockerUpgrade(t.Context(), dir))
	require.Equal(t, count, calls.Load())
}

func TestDockerHintsRequireCompleteIndex(t *testing.T) {
	dir := t.TempDir()
	index := filepath.Join(dir, InstanceIndexFilename)
	fakePreflightDocker(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("[]"))
	})
	for _, body := range []string{
		"{\"instances\":[{\"uuid\":\"x\"}]}", "{\"instances\":[{\"uuid\":\"x\",\"state\":\"STOPPED\"},{\"uuid\":\"x\",\"state\":\"RUNNING\"}]}",
		"{\"instances\":[{\"uuid\":\"x\",\"state\":\"unrecognized\"}]}",
		"{\"instances\":[{\"uuid\":\"x\",\"state\":\"RUNNING\",\"processType\":\"docker\"}],\"instances\":[]}",
		"{\"instances\":[],\"Instances\":[]}",
		"{\"instances\":[{\"uuid\":\"x\",\"state\":\"RUNNING\",\"processType\":\"docker\",\"process\\u0054ype\":\"direct\"}]}",
		"{\"instances\":[{\"uuid\":\"x\",\"state\":\"RUNNING\",\"STATE\":\"STOPPED\"}]}",
		"{\"instances\":[{\"uuid\":\"x\",\"state\":\"RUNNING\",\"processType\":null}]}",
		"null", "{}", "{\"instances\":null}", "{\"instances\":[null]}",
		"{\"instances\":[{}]}", "{\"instances\":[{\"uuid\":\"x\",\"processType\":\"unknown\"}]}",
		"{\"instances\":[]} {\"instances\":[{\"uuid\":\"x\",\"processType\":\"docker\"}]}",
		"{\"instances\":[]}" + strings.Repeat(" ", 8<<20),
	} {
		require.NoError(t, os.WriteFile(index, []byte(body), 0600))
		require.Error(t, CheckDockerUpgrade(t.Context(), dir))
		require.Error(t, VerifyOfflineDocker(t.Context(), dir))
		require.False(t, NewManager(dir).SnapshotStop(t.Context()).LoadKnown)
	}
	for _, body := range []string{"{\"instances\":[]}", "{\"instances\":[{\"uuid\":\"old\",\"state\":\"STOPPED\"}]}"} {
		require.NoError(t, os.WriteFile(index, []byte(body), 0600))
		require.NoError(t, CheckDockerUpgrade(t.Context(), dir))
		require.True(t, NewManager(dir).SnapshotStop(t.Context()).LoadKnown)
	}
}

func TestStoppedDockerRejectsDifferentEngine(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	makeEngine := func(id string) {
		fakePreflightDocker(t, func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/version") {
				_, _ = w.Write([]byte("{\"ApiVersion\":\"1.47\",\"Version\":\"example\"}"))
				return
			}
			if strings.HasSuffix(r.URL.Path, "/info") {
				_ = json.NewEncoder(w).Encode(map[string]string{"ID": id})
				return
			}
			http.Error(w, "unexpected", 400)
		})
	}
	makeEngine("engine-a")
	require.NoError(t, m.saveDockerRun("stopped", "old", ""))
	require.NoError(t, os.WriteFile(filepath.Join(dir, InstanceIndexFilename), []byte("{\"instances\":[{\"uuid\":\"stopped\",\"state\":\"STOPPED\",\"processType\":\"docker\"}]}"), 0600))
	m.forgetDockerRun("old")
	makeEngine("engine-b")
	require.ErrorContains(t, CheckDockerUpgrade(t.Context(), dir), "--docker-engine-id")
	_, err := CheckUpgradeBinding(t.Context(), dir, UpgradeEngineCheck{LegacyID: "engine-a"})
	require.Error(t, err, "只剩清单的旧节点不能默认信任当前终端连接")
	proof, err := CheckUpgradeBinding(t.Context(), dir, UpgradeEngineCheck{LegacyID: "engine-b"})
	require.NoError(t, err)
	require.NoFileExists(t, filepath.Join(dir, DockerBindingFile))
	_, err = CheckUpgradeBinding(t.Context(), dir, UpgradeEngineCheck{Expected: proof, Commit: true})
	require.NoError(t, err)
	require.NoError(t, CheckDockerUpgrade(t.Context(), dir))
	require.NoError(t, m.saveDockerRun("stopped", "new", ""))
	m.forgetDockerRun("new")
	require.FileExists(t, filepath.Join(dir, DockerBindingFile))
	makeEngine("engine-b")
	require.Error(t, CheckDockerUpgrade(t.Context(), dir))
	_, err = CheckUpgradeBinding(t.Context(), dir, UpgradeEngineCheck{LegacyID: "engine-b"})
	require.Error(t, err, "显式参数也不能替换已有节点绑定")
}

func TestDaemonReplacementOnSameSocket(t *testing.T) {
	var changed atomic.Bool
	fakePreflightDocker(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/version") {
			_, _ = w.Write([]byte("{\"ApiVersion\":\"1.47\",\"Version\":\"example\"}"))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/info") {
			id := "engine-a"
			if changed.Load() {
				id = "engine-b"
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"ID": id})
			return
		}
		http.Error(w, "unexpected", 400)
	})
	dir := t.TempDir()
	m := NewManager(dir)
	require.NoError(t, m.saveDockerRun("mine", "old", ""))
	cli, err := dockerClientFromEnv()
	require.NoError(t, err)
	defer cli.Close()
	seedDockerBinding(t, m, cli)
	proof, err := VerifyUpgradeEngine(t.Context(), dir, "")
	require.NoError(t, err)
	changed.Store(true)
	_, err = VerifyUpgradeEngine(t.Context(), dir, proof)
	require.Error(t, err, "同一地址后端引擎已变化")
}
func TestDecodeInstanceIndexLegacyStates(t *testing.T) {
	raw := []byte("{\"instances\":[{\"state\":\"STOPPED\"}]}")
	_, err := DecodeInstanceIndex(raw, true)
	require.NoError(t, err)
	_, err = DecodeInstanceIndex(raw, false)
	require.Error(t, err)
	for _, state := range []InstanceState{StateStarting, StateStopped, StateRunning, StateStopping, StateCrashed} {
		data, err := json.Marshal(InstanceIndex{Instances: []InstanceEntry{{UUID: "one", State: string(state), ProcessType: "daemon"}}})
		require.NoError(t, err)
		_, err = DecodeInstanceIndex(data, false)
		require.NoError(t, err)
	}
}

func TestDockerFirstBindingRejectsInvalidPriorRecord(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, dockerRunName("unfinished")), 0700))
	client := newFakeDockerClient()
	d := newDockerStrategyWithFake(NewManager(dir), CommandSpec{UUID: "server-a", Image: "example"}, client)
	require.ErrorIs(t, d.Start(t.Context()), errDockerBinding)
	require.False(t, client.started)
	require.NoFileExists(t, filepath.Join(dir, DockerBindingFile))
	require.NoError(t, d.Close())
}

func TestDockerOfflineAndUpgradeRequireOriginalEngine(t *testing.T) {
	dir := t.TempDir()
	index := filepath.Join(dir, InstanceIndexFilename)
	var replaced atomic.Bool
	fakePreflightDocker(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/info"):
			id := "original"
			if replaced.Load() {
				id = "replacement"
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"ID": id})
		case strings.HasSuffix(r.URL.Path, "/version"):
			_ = json.NewEncoder(w).Encode(map[string]string{"ApiVersion": "1.47"})
		default:
			_, _ = w.Write([]byte("[]"))
		}
	})
	check := func(allowed bool) {
		t.Helper()
		require.Equal(t, allowed, VerifyOfflineDocker(t.Context(), dir) == nil)
		require.Equal(t, allowed, CheckDockerUpgrade(t.Context(), dir) == nil)
	}
	check(true)
	require.NoError(t, os.WriteFile(index, []byte(`{"instances":[{"uuid":"old","state":"RUNNING","processType":"docker"}]}`), 0600))
	check(false)
	proof, err := CheckUpgradeBinding(t.Context(), dir, UpgradeEngineCheck{LegacyID: "original"})
	require.NoError(t, err)
	_, err = CheckUpgradeBinding(t.Context(), dir, UpgradeEngineCheck{Expected: proof, Commit: true})
	require.NoError(t, err)
	for i := range 3 {
		if i == 1 {
			require.NoError(t, os.WriteFile(index, []byte(`{"instances":[]}`), 0600))
		}
		if i == 2 {
			require.NoError(t, os.Remove(index))
		}
		replaced.Store(true)
		check(false)
		replaced.Store(false)
		check(true)
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, DockerBindingFile), []byte("broken"), 0600))
	check(false)
}

func seedDockerBinding(t *testing.T, m *Manager, cli dockerAPI) {
	t.Helper()
	proof, err := m.dockerBinding(t.Context(), cli, "")
	require.NoError(t, err)
	require.NoError(t, m.persistDockerBinding(proof))
}
