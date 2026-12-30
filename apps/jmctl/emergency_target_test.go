package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/worker/daemon"
)

func opsTestManifest(t *testing.T, workers ...string) (string, *jmctlManifest) {
	t.Helper()
	root := t.TempDir()
	m := &jmctlManifest{SchemaVersion: 1, DeploymentID: "dep-test", Components: []jmctlManifestComponent{
		{Role: "control-plane", Managed: true, ProgramPath: "cp/versions/v1/control-plane", Version: "v1", SHA256: testJmctlSHA([]byte("cp"))},
	}}
	for _, name := range workers {
		m.Components = append(m.Components, jmctlManifestComponent{
			Role: "worker", NodeName: name, Managed: true, ProgramPath: "workers/" + name + "/versions/v1/worker",
			Version: "v1", SHA256: testJmctlSHA([]byte("worker")), DataPath: "workers/" + name + "/data",
		})
	}
	require.NoError(t, writeJmctlManifest(root, m))
	return root, m
}

func TestOpsSelectTarget(t *testing.T) {
	root, m := opsTestManifest(t, "lobby")
	cp, err := parseComponentTargetArgs("logs", "cp", []string{"--dir", root})
	require.NoError(t, err)
	require.Equal(t, "control-plane", cp.Role)
	worker, err := parseComponentTargetArgs("logs", "worker", []string{"--dir=" + root, "--deployment=dep-test"})
	require.NoError(t, err)
	require.Equal(t, "lobby", worker.Worker)
	for _, args := range [][]string{
		{"--dir", root, "--deployment=other"},
		{"--dir", root, "--worker=other", "--name=lobby"},
		{"--dir", root, "--name="},
	} {
		_, err = parseComponentTargetArgs("logs", "worker", args)
		require.Error(t, err)
	}
	_, err = parseComponentTargetArgs("logs", "cp", []string{"--dir", root, "--worker=lobby"})
	require.Error(t, err)
	m.Components[1].InstallPhase = "detached"
	require.NoError(t, writeJmctlManifest(root, m))
	_, err = parseComponentTargetArgs("logs", "worker", []string{"--dir", root, "--worker=lobby"})
	require.Error(t, err)
}

func TestEmergencySelectsSingleWorkerOnly(t *testing.T) {
	root, _ := opsTestManifest(t, "lobby", "arena")
	chdir(t, root)
	t.Setenv("JIANMANAGER_INSTALL_ROOT", "")
	legacy := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(legacy, "var", "servers"), 0755))
	t.Setenv("JIANMANAGER_DATA_DIR", legacy)
	for _, name := range []string{"lobby", "arena"} {
		dir := filepath.Join(root, "workers", name, "data", "var", "servers")
		require.NoError(t, os.MkdirAll(dir, 0755))
		writePID(t, dir, name+"-uuid", 99999999)
	}
	require.ErrorContains(t, runList(nil), "--worker")
	require.NoError(t, runList([]string{"--worker", "lobby"}))
	require.NoError(t, runList([]string{"--data-dir", legacy}))
	require.Error(t, runList([]string{"--data-dir", legacy, "--worker", "lobby"}))
	require.Error(t, runList([]string{"--name=lobby", "--worker=arena"}))
	require.ErrorContains(t, runEmergency([]string{"--dir", root, "--name", "arena", "--instance", "lobby"}), "没有实例")
	require.ErrorContains(t, runStop([]string{"lobby", "--dir", root, "--worker=lobby"}), "已不存活")
	require.ErrorContains(t, runKill([]string{"--dir=" + root, "lobby", "--name", "arena"}), "没有实例")
	require.ErrorContains(t, runKill([]string{"arena"}), "--worker")
}

func TestEmergencyBrokenManifestDoesNotFallBack(t *testing.T) {
	root, _ := opsTestManifest(t, "one")
	chdir(t, root)
	t.Setenv("JIANMANAGER_INSTALL_ROOT", "")
	t.Setenv("JIANMANAGER_DATA_DIR", "")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "data", "var", "servers"), 0755))
	require.NoError(t, os.WriteFile(jmctlManifestPath(root), []byte("{"), 0600))
	require.Error(t, runList(nil))
	require.NoError(t, runList([]string{"--pid-dir", filepath.Join(root, "data")}))
}

func TestEmergencyConflictingTargetRejected(t *testing.T) {
	root, m := opsTestManifest(t, "lobby", "arena")
	args := []string{"--dir", root, "--worker=lobby"}
	m.Components[1].DataPath = m.Components[2].DataPath
	require.NoError(t, writeJmctlManifest(root, m))
	require.ErrorIs(t, runList(args), ErrServiceNotManaged)
	m.Components[1].DataPath = "workers/lobby/data"
	m.Components[1].ServiceName = "test-service"
	m.Components[2].ServiceName = "test-service"
	require.NoError(t, writeJmctlManifest(root, m))
	_, err := parseComponentTargetArgs("logs", "worker", args)
	require.ErrorIs(t, err, ErrServiceNotManaged)
}

func TestEmergencyRootFromNestedEntry(t *testing.T) {
	root, _ := opsTestManifest(t, "lobby")
	for _, exe := range []string{filepath.Join(root, "jmctl"), filepath.Join(root, "workers", "lobby", "versions", "v1", "bin", "jmctl")} {
		found, err := manifestRootFromEntry(exe)
		require.NoError(t, err)
		require.Equal(t, root, found)
	}
}

func TestDialTarget(t *testing.T) {
	dir := t.TempDir()
	uuid := fmt.Sprintf("jmctl-%d", os.Getpid())
	addr := daemon.SocketAddr(dir, uuid)
	listener, err := daemon.Listen(addr)
	require.NoError(t, err)
	defer listener.Close()
	writePID(t, dir, uuid, os.Getpid())
	commands := make(chan string, 2)
	go func() {
		for i := 0; i < 2; i++ {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			fr, err := daemon.Decode(conn)
			_ = conn.Close()
			if err == nil {
				commands <- string(fr.Payload)
			} else {
				commands <- ""
			}
		}
	}()
	for _, cmd := range []string{daemon.ControlStop, daemon.ControlKill} {
		args := []string{"jmctl-", "--pid-dir", dir}
		if cmd == daemon.ControlStop {
			require.NoError(t, runStop(args))
		} else {
			require.NoError(t, runKill(args))
		}
		select {
		case got := <-commands:
			require.Equal(t, cmd, got)
		case <-time.After(3 * time.Second):
			t.Fatal("未收到控制帧")
		}
	}
	_, err = dialInstance(dir, instanceInfo{UUID: uuid, WrapperPID: os.Getpid(), SocketAddr: daemon.SocketAddr(dir, uuid+"-other")})
	require.Error(t, err)
}

func TestDialTargetRejectsWrongPipeServer(t *testing.T) {
	if !isWindows() {
		t.Skip("仅 Windows 命名管道")
	}
	dir := t.TempDir()
	uuid := fmt.Sprintf("jmctl-peer-%d", os.Getpid())
	addr := daemon.SocketAddr(dir, uuid)
	listener, err := daemon.Listen(addr)
	require.NoError(t, err)
	defer listener.Close()
	writePID(t, dir, uuid, os.Getpid()+1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			defer conn.Close()
			_, _ = daemon.Decode(conn)
		}
	}()
	_, err = dialInstance(dir, instanceInfo{UUID: uuid, WrapperPID: os.Getpid() + 1, SocketAddr: addr})
	require.ErrorContains(t, err, "PID 与实例记录不符")
}

func TestDialTargetRejectsForeignWorkerProgram(t *testing.T) {
	if !isWindows() {
		t.Skip("仅 Windows 命名管道")
	}
	root, _ := opsTestManifest(t, "lobby", "arena")
	dir := filepath.Join(root, "workers", "arena", "data", "var", "servers")
	require.NoError(t, os.MkdirAll(dir, 0750))
	uuid := fmt.Sprintf("jmctl-copy-%d", os.Getpid())
	listener, err := daemon.Listen(daemon.SocketAddr(dir, uuid))
	require.NoError(t, err)
	defer listener.Close()
	writePID(t, dir, uuid, os.Getpid())
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			defer conn.Close()
			_, _ = daemon.Decode(conn)
		}
	}()
	require.ErrorContains(t, runStop([]string{uuid, "--dir", root, "--worker=arena"}), "不属于 Worker arena")
}
