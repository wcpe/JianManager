package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/localipc"
)

func TestRestartRefusesMissingDaemonEvidenceBeforeStop(t *testing.T) {
	var calls []string
	rpc := func(_ context.Context, _ componentTarget, _ int, _ uint64, action string, _, out any) (uint64, error) {
		calls = append(calls, action)
		switch action {
		case "status":
			return 5, json.Unmarshal([]byte(`{"nodeUuid":"a","ready":true}`), out)
		case "preview_stop":
			return 5, json.Unmarshal([]byte(`{"fingerprint":"abc","blocked":[]}`), out)
		default:
			return 0, errRefused
		}
	}
	_, err := submitWorkerStop(t.Context(), componentTarget{Role: "worker"}, 123, serviceRestart, controlFlags{json: true}, rpc)
	require.ErrorIs(t, err, errRefused)
	require.Equal(t, []string{"status", "preview_stop"}, calls, "旧端点没有返回应保活实例清单时禁止提交重启")
}

func TestRestartRequiresOriginalDaemonIdentities(t *testing.T) {
	first := daemonIdentity{InstanceUUID: "one", WrapperPID: 101, JavaPID: 102, Generation: "first"}
	second := daemonIdentity{InstanceUUID: "two", WrapperPID: 103, JavaPID: 104, Generation: "second"}
	preview := impactPreview{nodeUUID: "node", generation: 4, Daemons: []daemonIdentity{first, second}}
	for _, tc := range []struct {
		name   string
		mutate func(*liveComponent)
	}{
		{"empty", func(s *liveComponent) { s.Takeover = &overviewTakeover{Daemons: []daemonIdentity{}} }},
		{"missing", func(s *liveComponent) { s.Takeover = nil }},
		{"pending", func(s *liveComponent) { s.Takeover.Pending = []string{"other"} }},
		{"unverified", func(s *liveComponent) { s.Takeover.Unknown = true }},
		{"worker identity", func(s *liveComponent) { s.NodeUUID = "other" }},
		{"same worker", func(s *liveComponent) { s.generation = preview.generation }},
		{"new generation", func(s *liveComponent) { s.Takeover.Daemons[0].Generation = "replaced" }},
		{"recycled wrapper", func(s *liveComponent) { s.Takeover.Daemons[0].WrapperPID = 201 }},
		{"new business process", func(s *liveComponent) { s.Takeover.Daemons[0].JavaPID++ }},
		{"duplicate", func(s *liveComponent) { s.Takeover.Daemons[0] = first }},
		{"duplicate receipt", func(s *liveComponent) { s.Takeover.Recovered[0] = "two" }},
		{"replacement", func(s *liveComponent) {
			s.Takeover.Daemons[0].InstanceUUID = "different"
			s.Takeover.Recovered[1] = "different"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := liveComponent{Ready: true, IdentitySaved: true, NodeUUID: "node", generation: 5, TunnelOnline: true,
				Takeover: &overviewTakeover{Daemons: []daemonIdentity{second, first}, Recovered: []string{"one", "two"}}}
			require.NoError(t, preview.verifyRestart(s), "清单顺序不影响核验")
			tc.mutate(&s)
			require.ErrorIs(t, preview.verifyRestart(s), errPartial)
		})
	}
	require.NoError(t, validateDaemonTakeover([]daemonIdentity{}, &overviewTakeover{Daemons: []daemonIdentity{}}))
	require.ErrorIs(t, validateDaemonTakeover(nil, &overviewTakeover{Daemons: []daemonIdentity{}}), errPartial)
	require.NoError(t, validateDaemonTakeover([]daemonIdentity{first}, &overviewTakeover{
		Daemons: []daemonIdentity{first, second}, Recovered: []string{"one", "two"},
	}))
}

func TestRestartWorkerRejectsLostDaemonOverIPC(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("模拟 SCM 结合本机命名管道")
	}
	req := installTestRequest(t)
	_, err := InstallFromSource(req)
	require.NoError(t, err)
	m, err := loadJmctlManifest(req.Destination)
	require.NoError(t, err)
	target, err := selectManifestComponent(req.Destination, m, "worker", "lobby")
	require.NoError(t, err)
	target.Component.InstallPhase = "enrolled"
	plan, err := managedRegistrationPlan(target.Root, target.Component)
	require.NoError(t, err)
	old, orig, paths := lifecycleCommand, readSCMRegistration, checkServicePaths
	t.Cleanup(func() { lifecycleCommand, readSCMRegistration, checkServicePaths = old, orig, paths })
	checkServicePaths = func(ServiceRegistrationPlan) error { return nil }
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	dir := componentDataRoot(target)
	var running atomic.Bool
	daemon := daemonIdentity{InstanceUUID: "one", WrapperPID: 10, JavaPID: 11, Generation: "generation-one"}
	start := func(gen uint64) *localipc.Server {
		server, _, err := localipc.Start(ctx, dir, dir, localipc.RoleWorker, target.Worker, gen,
			func(_ context.Context, r localipc.Request) (any, error) {
				switch r.Action {
				case "status":
					view := overviewTakeover{Daemons: []daemonIdentity{}}
					if gen == 1 {
						view.Recovered, view.Daemons = []string{"one"}, []daemonIdentity{daemon}
					}
					return liveComponent{Ready: true, IdentitySaved: true, NodeUUID: "node", TunnelOnline: true, Takeover: &view}, nil
				case "preview_stop":
					return impactPreview{Fingerprint: "test", Daemons: []daemonIdentity{daemon}}, nil
				case "prepare_stop":
					return map[string]any{"prepared": true, "ticket": "test-ticket"}, nil
				case "commit_stop":
					running.Store(false)
					return map[string]bool{"submitted": true}, nil
				default:
					return nil, fmt.Errorf("未知动作 %s", r.Action)
				}
			})
		require.NoError(t, err)
		running.Store(true)
		return server
	}
	server := start(1)
	defer func() { _ = server.Close() }()
	readSCMRegistration = func(string) (scmRegistration, error) {
		return scmRegistration{registrationState: registrationState{Stopped: !running.Load()}, ImagePath: plan.scmImagePath(), Environment: plan.Environment}, nil
	}
	started := false
	lifecycleCommand = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		switch args[0] {
		case "queryex":
			if !running.Load() {
				return []byte("STATE : 1 STOPPED\r\nPID : 0\r\n"), nil
			}
			return fmt.Appendf(nil, "STATE : 4 RUNNING\r\nPID : %d\r\n", os.Getpid()), nil
		case "start":
			require.False(t, started)
			require.NoError(t, server.Close())
			server = start(2)
			started = true
			return nil, nil
		default:
			return nil, fmt.Errorf("不允许的原生动作 %s", args[0])
		}
	}
	_, err = executeLifecycle(ctx, target, serviceRestart, controlFlags{json: true})
	require.True(t, started)
	require.ErrorIs(t, err, errPartial)
	require.ErrorContains(t, err, "one")
}
