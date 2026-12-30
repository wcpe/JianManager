package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/daemon"
)

func TestLegacyStatusExplicitDirectoryDoesNotProbeCurrentDeployment(t *testing.T) {
	f := installRepairFixture(t)
	t.Chdir(f.root)
	t.Setenv("JIANMANAGER_DATA_DIR", "")
	old := t.TempDir()
	read, cmd := readSCMRegistration, lifecycleCommand
	t.Cleanup(func() { readSCMRegistration, lifecycleCommand = read, cmd })
	reads := 0
	readSCMRegistration = func(string) (scmRegistration, error) { reads++; return scmRegistration{}, ErrServiceTargetUnknown }
	lifecycleCommand = func(context.Context, string, ...string) ([]byte, error) { reads++; return nil, errors.New("unknown") }
	st, _, err := serverStatusFromArgs([]string{"--data-dir", old}, nil)
	require.NoError(t, err)
	require.Zero(t, reads, "明确指定旧目录时不能向另一套登记服务查询")
	require.Len(t, st.Services, 2)
	for _, s := range st.Services {
		require.Equal(t, "unknown", s.Source)
		require.False(t, s.Running)
		require.Empty(t, s.Unit)
	}
}

func TestEmergencyWrongDeploymentRejectedBeforeConnecting(t *testing.T) {
	root, _ := opsTestManifest(t, "lobby")
	dir := filepath.Join(root, "workers", "lobby", "data", "var", "servers")
	require.NoError(t, os.MkdirAll(dir, 0700))
	id := fmt.Sprintf("wrong-root-%d", os.Getpid())
	listener, err := daemon.Listen(daemon.SocketAddr(dir, id))
	require.NoError(t, err)
	defer listener.Close()
	writePID(t, dir, id, os.Getpid())
	accepted := make(chan struct{})
	go func() {
		conn, e := listener.Accept()
		if e == nil {
			close(accepted)
			_ = conn.Close()
		}
	}()
	require.ErrorContains(t, runStop([]string{id, "--dir", root, "--worker=lobby"}), "不属于 Worker")
	select {
	case <-accepted:
		t.Fatal("归属不符却已连接，现有控制连接会被挤掉")
	case <-time.After(120 * time.Millisecond):
	}
}

func TestLegacyStatusScopesServiceByWorkerDataRoot(t *testing.T) {
	f := installRepairFixture(t)
	_, err := InstallFromSource(InstallRequest{Source: f.source, Destination: f.root, Mode: InstallWorker, WorkerName: "arena"})
	require.NoError(t, err)
	m, err := loadJmctlManifest(f.root)
	require.NoError(t, err)
	plans := map[string]ServiceRegistrationPlan{}
	for _, c := range m.Components {
		if c.Role == "jmctl" {
			continue
		}
		plan, e := managedRegistrationPlan(f.root, c)
		require.NoError(t, e)
		plans[c.ServiceName] = plan
	}
	oldRead, oldCheck, oldCmd := readSCMRegistration, checkServicePaths, lifecycleCommand
	t.Cleanup(func() { readSCMRegistration, checkServicePaths, lifecycleCommand = oldRead, oldCheck, oldCmd })
	checkServicePaths = func(plan ServiceRegistrationPlan) error { require.Equal(t, f.root, plan.InstallRoot); return nil }
	var checked []string
	readSCMRegistration = func(name string) (scmRegistration, error) {
		plan := plans[name]
		checked = append(checked, plan.NodeName)
		return scmRegistration{ImagePath: plan.scmImagePath(), Environment: plan.Environment}, nil
	}
	lifecycleCommand = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		require.Equal(t, "queryex", args[0])
		if plans[args[1]].NodeName == "lobby" {
			return []byte("STATE : 1 STOPPED"), nil
		}
		return []byte("STATE : 4 RUNNING\r\nPID : 246\r\n"), nil
	}
	status := detectServicesForRoot(f.data)
	require.Equal(t, []string{"lobby"}, checked)
	require.False(t, status[1].Running)
	require.Zero(t, status[1].PID)
	status = detectServicesForRoot(f.root)
	require.True(t, status[1].Running)
	require.Equal(t, 246, status[1].PID)
}
