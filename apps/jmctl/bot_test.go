package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/localipc"
	"gopkg.in/yaml.v3"
)

func TestInspectJmctlBotConfigStates(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "worker.yml")
	status, err := inspectJmctlBotConfig(config, "")
	require.NoError(t, err)
	require.Equal(t, jmctlBotMissing, status.State)
	content := "bot_worker:\n  binary: ./mcbot" + func() string {
		if runtime.GOOS == "windows" {
			return ".exe"
		}
		return ""
	}() + "\n"
	require.NoError(t, os.WriteFile(config, []byte(content), 0o600))
	status, err = inspectJmctlBotConfig(config, "")
	require.NoError(t, err)
	require.Equal(t, jmctlBotMissing, status.State)
}

func TestInspectJmctlBotConfigDoesNotImplyReadiness(t *testing.T) {
	dir := t.TempDir()
	name := "mcbot"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	binary := filepath.Join(dir, name)
	data := []byte("test mcbot binary")
	require.NoError(t, os.WriteFile(binary, data, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "worker.yml"), []byte("bot_worker:\n  binary: "+name+"\n"), 0o600))
	digest := sha256.Sum256(data)
	expected := hex.EncodeToString(digest[:])
	status, err := inspectJmctlBotConfig(filepath.Join(dir, "worker.yml"), expected)
	require.NoError(t, err)
	require.Equal(t, jmctlBotInvalid, status.State)
	status, err = inspectJmctlBotConfig(filepath.Join(dir, "worker.yml"), strings.Repeat("0", 64))
	require.NoError(t, err)
	require.Equal(t, jmctlBotDigestMismatch, status.State)
	require.NoError(t, os.WriteFile(binary, nil, 0o700))
	status, err = inspectJmctlBotConfig(filepath.Join(dir, "worker.yml"), "")
	require.NoError(t, err)
	require.Equal(t, jmctlBotInvalid, status.State)
}

func TestJmctlBotErrorExitCode(t *testing.T) {
	config := filepath.Join(t.TempDir(), "worker.yml")
	args := []string{"bot", "status", "--config", config}
	require.Equal(t, 1, runCLI(args))
	require.Equal(t, 1, runCLI(append(args, "--json")))
	require.ErrorIs(t, runJmctlBot([]string{"status", "--config", config, "--name", "lobby"}), errUsage)
	require.ErrorIs(t, runJmctlBot([]string{"status", "--sha256"}), errUsage)
	require.ErrorIs(t, runJmctlBot([]string{"unknown"}), errUsage)
	require.NoError(t, os.WriteFile(config, []byte("{}"), 0600))
	require.ErrorIs(t, runJmctlBot(args[1:]), errReported)
}

func TestJmctlBotStatusResolvesOnlyMatchingConfig(t *testing.T) {
	req := installTestRequest(t)
	_, err := InstallFromSource(req)
	require.NoError(t, err)
	path := filepath.Join(req.Destination, "workers", req.WorkerName, "worker.yml")
	target, ok := botTargetByConfig(path)
	require.True(t, ok)
	require.Equal(t, req.WorkerName, target.Worker)
	_, ok = botTargetByConfig(filepath.Join(filepath.Dir(path), "copy.yml"))
	require.False(t, ok)
	require.ErrorIs(t, runJmctlBot([]string{"status", "--dir", req.Destination, "--name", req.WorkerName}), errReported)
}

func TestJmctlBotStatusRequiresLiveReply(t *testing.T) {
	target := overviewTestTarget(t, "worker")
	dir := componentDataRoot(target)
	binary := "mcbot"
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(binary)))
	server, _, err := localipc.Start(t.Context(), dir, dir, localipc.RoleWorker, target.Worker, 42, func(_ context.Context, req localipc.Request) (any, error) {
		if req.Action != "status" || req.NodeID != target.Worker || req.Permission != localipc.PermissionRead {
			return nil, fmt.Errorf("收到非只读请求")
		}
		return map[string]any{"role": "worker", "ready": true, "bot": map[string]any{
			"state": "ready", "shards": 2, "readyShards": 2, "binaryId": id,
		}}, nil
	})
	require.NoError(t, err)
	defer server.Close()
	probe := overviewTestProbe(t, target, overviewStatus{})
	probe.service = func(context.Context, serviceTarget) (serviceStatus, error) {
		return serviceStatus{Source: "fixture", Running: true, PID: os.Getpid()}, nil
	}
	probe.ipc = callComponentIPC
	actual := probe.inspect(target, false)
	state := func(c overviewComponent) jmctlBotState {
		st := jmctlBotStatus{State: jmctlBotUnknown, Binary: binary}
		st.applyRuntime(c)
		return st.State
	}
	require.Equal(t, jmctlBotReady, state(actual))
	actual.Bot.ReadyShards--
	require.Equal(t, jmctlBotUnavailable, state(actual))
	actual.Bot.ReadyShards, actual.Bot.State = 0, "not_started"
	require.Equal(t, jmctlBotNotStarted, state(actual))
	actual.Bot.BinaryID = "changed"
	require.Equal(t, jmctlBotUnknown, state(actual))
	actual.Bot = nil
	require.Equal(t, jmctlBotUnknown, state(actual))
	require.Equal(t, jmctlBotNotStarted, state(overviewComponent{ServiceState: "stopped"}))
}

// 生产格式的可执行文件通过静态核验，缺少运行回执仍不能判为就绪。
func TestJmctlBotRealBinaryOffline(t *testing.T) {
	binary := os.Getenv("JM_TEST_MCBOT_BINARY")
	if binary == "" {
		t.Skip("未指定本地 mcbot")
	}
	var cfg jmctlBotConfig
	cfg.BotWorker.Binary = binary
	data, err := yaml.Marshal(cfg)
	require.NoError(t, err)
	file := filepath.Join(t.TempDir(), "worker.yml")
	require.NoError(t, os.WriteFile(file, data, 0600))
	st, err := inspectJmctlBotConfig(file, "")
	require.NoError(t, err)
	require.Equal(t, jmctlBotUnknown, st.State, st.Reason)
	require.NotEmpty(t, st.SHA256)
	require.ErrorIs(t, runJmctlBot([]string{"status", "--config", file, "--json"}), errReported)
}
