package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gnet "github.com/shirou/gopsutil/v4/net"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/localipc"
)

func TestOverviewSelector(t *testing.T) {
	o, err := parseOverviewOptions("", []string{"--dir", "root", "--deployment=dep", "--worker", "lobby", "--name=lobby", "--disk", "--json"}, true)
	require.NoError(t, err)
	require.Equal(t, "worker", o.role)
	require.Equal(t, "root", o.root)
	require.Equal(t, "dep", o.deployment)
	require.True(t, o.json && o.disk && o.doctor)
	for _, args := range [][]string{{"--name="}, {"--dir", "--json"}, {"--name=a", "--worker=b"}, {"--dir=a", "--data-dir=b"}, {"--name=../b"}, {"unexpected"}} {
		_, err := parseOverviewOptions("", args, false)
		require.ErrorIs(t, err, errUsage)
	}
	_, err = parseOverviewOptions("control-plane", []string{"--worker=lobby"}, false)
	require.ErrorIs(t, err, errUsage)
}

func overviewTestTarget(t *testing.T, role string) componentTarget {
	t.Helper()
	root := t.TempDir()
	c := jmctlManifestComponent{
		Role: role, Managed: true, ServiceName: "jianmanager-test-" + role, ProgramPath: "bin/" + role,
		ConfigPath: "config/" + role + ".yml", DataPath: "custom-data", Version: "v1.2.3",
	}
	if role == "worker" {
		c.NodeName = "lobby"
	}
	m := &jmctlManifest{SchemaVersion: 1, DeploymentID: "dep-1", InstallRoot: root, Components: []jmctlManifestComponent{c}}
	target := componentTarget{Root: root, Role: role, Worker: c.NodeName, Manifest: m, Component: c}
	for _, path := range []string{filepath.Join(root, c.ProgramPath), componentConfigPath(target), componentLogPath(target)} {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
		require.NoError(t, os.WriteFile(path, []byte("secret: test-secret-overview\nws: {port: 9102}\n"), 0600))
	}
	require.NoError(t, writeJmctlManifest(root, m))
	return target
}

func overviewTestProbe(t *testing.T, target componentTarget, status overviewStatus) overviewProbe {
	t.Helper()
	return overviewProbe{
		registration: func(_ context.Context, root string, c jmctlManifestComponent) (registrationState, error) {
			require.Equal(t, target.Root, root)
			require.Equal(t, target.Component, c)
			return registrationState{AutoStart: true}, nil
		},
		service: func(_ context.Context, unit serviceTarget) (serviceStatus, error) {
			require.Equal(t, serviceTarget{Name: target.Role, Unit: target.Component.ServiceName, Managed: true}, unit)
			return serviceStatus{Source: "scm", Running: true, PID: 75}, nil
		},
		ipc: func(_ context.Context, got componentTarget, pid int, generation uint64, action string, payload, out any) (uint64, error) {
			require.Equal(t, target, got)
			require.Equal(t, 75, pid)
			require.Zero(t, generation)
			require.Equal(t, "status", action)
			require.Nil(t, payload)
			*out.(*overviewStatus) = status
			return 99, nil
		},
	}
}

func TestOverviewControlPlaneSetup(t *testing.T) {
	target := overviewTestTarget(t, "control-plane")
	ready, uninitialized, initialized := true, true, false
	for _, setup := range []*bool{nil, &uninitialized, &initialized} {
		status := overviewStatus{Role: target.Role, Version: "1.2.3", Ready: &ready, SetupRequired: setup}
		c := overviewTestProbe(t, target, status).inspect(target, false)
		require.Equal(t, setup, c.SetupRequired)
		require.Equal(t, "running", c.ServiceState)
		require.True(t, *c.Running && *c.AutoStart && *c.Ready)
		require.Equal(t, uint64(99), c.Generation)
		require.Nil(t, c.DiskUsageMB)
		if setup == nil || *setup {
			require.NotEmpty(t, c.Issues)
		} else {
			require.Empty(t, c.Issues)
		}
	}
}

func TestOverviewWorkerRuntimeAndDisk(t *testing.T) {
	target := overviewTestTarget(t, "worker")
	state := true
	status := overviewStatus{Role: "worker", Ready: &state, IdentitySaved: &state, TunnelOnline: &state, Version: "1.2.3", NodeUUID: "uuid-1"}
	online := overviewTestProbe(t, target, status).inspect(target, true)
	require.Empty(t, online.Issues)
	require.Equal(t, "uuid-1", online.NodeUUID)
	require.Equal(t, "lobby", online.NodeName)
	require.Equal(t, componentLogPath(target), online.LogPath)
	require.NotNil(t, online.DiskUsageMB)
	require.True(t, *online.TunnelOnline)
	offline := false
	status.TunnelOnline = &offline
	c := overviewTestProbe(t, target, status).inspect(target, false)
	require.False(t, *c.TunnelOnline)
	require.NotEmpty(t, c.Issues)
	status.TunnelOnline = nil
	status.IdentitySaved = nil
	status.Version = "1.2.4"
	c = overviewTestProbe(t, target, status).inspect(target, false)
	require.Nil(t, c.TunnelOnline)
	require.Len(t, c.Issues, 3)
}

func TestOverviewStopsBeforeIPCForUnverifiedTargets(t *testing.T) {
	target := overviewTestTarget(t, "worker")
	target.Component.Running = true
	for _, tc := range []struct {
		err  error
		want string
	}{
		{ErrServiceNotManaged, "conflict"}, {ErrServiceTargetUnknown, "unregistered"}, {ErrServicePermission, "unknown"}, {context.DeadlineExceeded, "unknown"},
	} {
		probe := overviewProbe{registration: func(context.Context, string, jmctlManifestComponent) (registrationState, error) {
			return registrationState{}, tc.err
		}}
		c := probe.inspect(target, false)
		require.Equal(t, tc.want, c.ServiceState)
		require.Nil(t, c.Running)
		require.Nil(t, c.TunnelOnline)
		require.NotEmpty(t, c.Issues)
	}
	probe := overviewTestProbe(t, target, overviewStatus{})
	probe.ipc = nil
	probe.service = func(context.Context, serviceTarget) (serviceStatus, error) {
		return serviceStatus{Source: "systemd", Running: false}, nil
	}
	c := probe.inspect(target, false)
	require.Equal(t, "stopped", c.ServiceState)
	require.False(t, *c.Running)
	probe.service = func(context.Context, serviceTarget) (serviceStatus, error) {
		return serviceStatus{Source: "scm", Running: true}, nil
	}
	c = probe.inspect(target, false)
	require.True(t, *c.Running)
	require.Nil(t, c.Ready)
	require.NotEmpty(t, c.Issues)
	target.Component.InstallPhase = "detached"
	c = overviewProbe{}.inspect(target, false)
	require.False(t, c.Managed)
	require.Equal(t, "detached", c.ServiceState)
}

func TestOverviewIPCFailurePreservesServiceOnly(t *testing.T) {
	target := overviewTestTarget(t, "control-plane")
	probe := overviewTestProbe(t, target, overviewStatus{})
	probe.ipc = func(context.Context, componentTarget, int, uint64, string, any, any) (uint64, error) {
		return 0, &localipc.ProtocolError{Code: localipc.ErrorPermissionDenied, Message: "test-secret-overview"}
	}
	c := probe.inspect(target, false)
	require.Equal(t, "running", c.ServiceState)
	require.Nil(t, c.Ready)
	require.Nil(t, c.SetupRequired)
	require.Zero(t, c.Generation)
	require.Contains(t, c.Issues[0], "权限")
	raw, err := json.Marshal(c)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "test-secret-overview")
}

func TestOverviewDistinguishesIPCFailures(t *testing.T) {
	for _, tc := range []struct {
		err     error
		message string
	}{
		{context.DeadlineExceeded, "超时"},
		{&localipc.ProtocolError{Code: localipc.ErrorUnsupportedVersion}, "版本不兼容"},
		{&localipc.ProtocolError{Code: localipc.ErrorTargetMismatch}, "身份不符"},
		{&localipc.ProtocolError{Code: localipc.ErrorGenerationMismatch}, "重新查询"},
		{errors.New("test-secret-overview"), "业务状态未知"},
	} {
		require.Contains(t, overviewIPCError(tc.err), tc.message)
		require.NotContains(t, overviewIPCError(tc.err), "test-secret-overview")
	}
}

func TestOverviewRejectsMismatchedOrIncompleteIPC(t *testing.T) {
	target := overviewTestTarget(t, "worker")
	other := overviewTestProbe(t, target, overviewStatus{Role: "control-plane"}).inspect(target, false)
	require.NotEmpty(t, other.Issues)
	require.Equal(t, "running", other.ServiceState)
	require.Zero(t, other.Generation)
	require.Nil(t, other.Ready)
	empty := overviewTestProbe(t, target, overviewStatus{Role: "worker"}).inspect(target, false)
	require.Nil(t, empty.Ready)
	require.Nil(t, empty.TunnelOnline)
	require.NotEmpty(t, empty.Issues)
	require.Equal(t, "未知", overviewBool(empty.Ready, "是", "否"))
	yes, no := true, false
	require.Equal(t, "是", overviewBool(&yes, "是", "否"))
	require.Equal(t, "否", overviewBool(&no, "是", "否"))
}

func TestOverviewUsesNativeIPCForSelectedWorker(t *testing.T) {
	target := overviewTestTarget(t, "worker")
	dir := componentDataRoot(target)
	server, _, err := localipc.Start(t.Context(), dir, dir, localipc.RoleWorker, target.Worker, 42, func(_ context.Context, req localipc.Request) (any, error) {
		if req.Action != "status" || req.NodeID != target.Worker || req.Permission != localipc.PermissionRead {
			return nil, errors.New("unexpected request")
		}
		return map[string]any{"role": "worker", "ready": true, "version": "1.2.3", "identitySaved": true, "nodeUuid": "uuid-1", "tunnelOnline": true, "private": "test-secret-overview"}, nil
	})
	require.NoError(t, err)
	defer server.Close()
	probe := overviewTestProbe(t, target, overviewStatus{})
	probe.service = func(context.Context, serviceTarget) (serviceStatus, error) {
		return serviceStatus{Source: "fixture", Running: true, PID: os.Getpid()}, nil
	}
	probe.ipc = callComponentIPC
	c := probe.inspect(target, false)
	require.Empty(t, c.Issues)
	require.Equal(t, uint64(42), c.Generation)
	require.Equal(t, "uuid-1", c.NodeUUID)
	require.True(t, *c.Ready && *c.IdentitySaved && *c.TunnelOnline)
	data, err := json.Marshal(c)
	require.NoError(t, err)
	require.NotContains(t, string(data), "test-secret-overview")
}

func TestOverviewUnreadablePathsAndInvalidPortConfig(t *testing.T) {
	target := overviewTestTarget(t, "worker")
	c := overviewComponent{ConfigPath: componentConfigPath(target), DataPath: filepath.Join(target.Root, "missing"), LogPath: filepath.Join(target.Root, "missing", "worker.log")}
	c.checkPaths(true)
	require.Nil(t, c.DiskUsageMB)
	require.Len(t, c.Issues, 3)
	require.NoError(t, os.WriteFile(c.ConfigPath, []byte("ws: {port: test-secret-overview}"), 0600))
	c.checkListeningPorts()
	require.Len(t, c.Issues, 4)
	require.NotContains(t, strings.Join(c.Issues, ","), "test-secret-overview")
}

func TestOverviewPortOwnership(t *testing.T) {
	ports, err := overviewConfiguredPorts(strings.NewReader("server: {port: 8080}\ngrpc: {port: 9100}\n"), "control-plane")
	require.NoError(t, err)
	c := overviewComponent{PID: 10}
	c.checkPortOwners(ports, []gnet.ConnectionStat{
		{Pid: 10, Status: "LISTEN", Laddr: gnet.Addr{Port: 8080}},
		{Pid: 10, Status: "ESTABLISHED", Laddr: gnet.Addr{Port: 9100}},
		{Pid: 11, Status: "LISTEN", Laddr: gnet.Addr{Port: 9100}},
	})
	require.Len(t, c.Issues, 1)
	require.Contains(t, c.Issues[0], "9100")
	_, err = overviewConfiguredPorts(strings.NewReader("ws: {port: 65536}"), "worker")
	require.Error(t, err)
	ports, err = overviewConfiguredPorts(strings.NewReader("ws: {port: 9102}"), "worker")
	require.NoError(t, err)
	require.Equal(t, []uint32{9102}, ports)
}

func captureOverview(t *testing.T, role string, args []string, doctor bool) (string, error) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "output")
	require.NoError(t, err)
	defer f.Close()
	old := os.Stdout
	os.Stdout = f
	defer func() { os.Stdout = old }()
	commandErr := runOverview(role, args, doctor)
	_, err = f.Seek(0, 0)
	require.NoError(t, err)
	data, err := io.ReadAll(f)
	require.NoError(t, err)
	return string(data), commandErr
}

func TestOverviewLegacyDoctorJSONAndReadOnly(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "worker.yml"), []byte("secret: test-secret-overview"), 0600))
	output, err := captureOverview(t, "", []string{"--dir", root, "--json"}, true)
	require.ErrorIs(t, err, errReported)
	require.NotContains(t, output, "test-secret-overview")
	var report overviewResult
	require.NoError(t, json.Unmarshal([]byte(output), &report))
	require.False(t, *report.Passed)
	require.Len(t, report.Candidates, 1)
	require.Equal(t, "legacy", report.Candidates[0].Kind)
	require.Len(t, report.Components, 1)
	require.Nil(t, report.Components[0].Running)
	output, err = captureOverview(t, "worker", []string{"--dir", root}, false)
	require.NoError(t, err)
	require.Contains(t, output, "未受管 · 只读")
	_, err = os.Stat(filepath.Join(root, jmctlManifestFile))
	require.True(t, errors.Is(err, os.ErrNotExist))
}

func TestOverviewFilteredDetachedAndConflictingDeployments(t *testing.T) {
	target := overviewTestTarget(t, "worker")
	m := target.Manifest
	m.Components[0].Managed = false
	m.Components[0].InstallPhase = "detached"
	m.Components = append(m.Components, jmctlManifestComponent{Role: "control-plane", Managed: true, ProgramPath: "cp/control-plane"})
	require.NoError(t, writeJmctlManifest(target.Root, m))
	output, err := captureOverview(t, "", []string{"--json", "--dir", target.Root, "--name=lobby", "--deployment=dep-1"}, false)
	require.NoError(t, err)
	var report overviewResult
	require.NoError(t, json.Unmarshal([]byte(output), &report))
	require.Len(t, report.Components, 1)
	require.Len(t, report.Candidates[0].Components, 1)
	require.Equal(t, "detached", report.Components[0].ServiceState)
	_, err = captureOverview(t, "", []string{"--dir", target.Root, "--deployment=other"}, false)
	require.ErrorIs(t, err, errUsage)
	require.NoError(t, os.WriteFile(jmctlManifestPath(target.Root), []byte(`{"test-secret-overview":1}`), 0600))
	output, err = captureOverview(t, "", []string{"--json", "--dir", target.Root}, true)
	require.ErrorIs(t, err, errReported)
	require.Contains(t, output, "conflict")
	require.NotContains(t, output, "test-secret-overview")
}
