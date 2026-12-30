package main

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/localipc"
	"github.com/wcpe/JianManager/internal/worker/process"
)

type workerStopFixture struct {
	*workerLocalManagementHandler
	paused  atomic.Bool
	stopped atomic.Int32
	known   bool
	tasks   []process.StopTaskEvidence
	bots    []process.StopTargetEvidence
}

func newStopFixture(t *testing.T) *workerStopFixture {
	t.Helper()
	f := &workerStopFixture{workerLocalManagementHandler: newWorkerLocalManagementHandler(process.NewManager(t.TempDir()), 7), known: true}
	f.nodeUUID = "node-a"
	f.tunnelOnline = func() bool { return true }
	f.shutdown = func() { f.stopped.Add(1) }
	f.setStopping = func(paused bool) bool {
		f.paused.Store(paused)
		return true
	}
	f.extra = func(context.Context) ([]process.StopTargetEvidence, []process.StopTaskEvidence, bool) {
		return f.bots, f.tasks, f.known
	}
	return f
}

func (f *workerStopFixture) request(t *testing.T, action string, payload any) localipc.Request {
	t.Helper()
	permission := localipc.PermissionControl
	if action == "preview_stop" || action == "status" || action == "health" {
		permission = localipc.PermissionRead
	}
	req, err := localipc.NewRequest(localipc.Identity{Generation: 7}, permission, action, payload)
	require.NoError(t, err)
	return req
}

func (f *workerStopFixture) call(t *testing.T, action string, payload any) any {
	t.Helper()
	result, err := f.Handle(t.Context(), f.request(t, action, payload))
	require.NoError(t, err)
	return result
}

func (f *workerStopFixture) reject(t *testing.T, action string, payload any, code localipc.ErrorCode) {
	t.Helper()
	_, err := f.Handle(t.Context(), f.request(t, action, payload))
	require.True(t, localipc.IsCode(err, code), "错误=%v", err)
}

func (f *workerStopFixture) inspect(t *testing.T) *workerStopPreview {
	t.Helper()
	return f.call(t, "preview_stop", nil).(*workerStopPreview)
}

func (f *workerStopFixture) reserve(t *testing.T, p *workerStopPreview) workerStopActionPayload {
	t.Helper()
	result := f.call(t, "prepare_stop", workerStopPreparePayload{OperationID: "op-1", Fingerprint: p.Fingerprint, AcceptImpact: true}).(map[string]any)
	require.True(t, result["prepared"].(bool))
	require.NotEmpty(t, result["ticket"])
	require.True(t, f.paused.Load())
	return workerStopActionPayload{OperationID: "op-1", Ticket: result["ticket"].(string)}
}

func TestWorkerLocalManagementPrepareCancelCommit(t *testing.T) {
	f := newStopFixture(t)
	status := f.call(t, "health", nil).(map[string]any)
	require.Equal(t, "node-a", status["nodeUuid"])
	require.Equal(t, true, status["ready"])
	require.Equal(t, true, status["tunnelOnline"])
	p := f.inspect(t)
	require.Empty(t, p.Blocked)
	require.Empty(t, p.Interruptions)
	require.Equal(t, p.Fingerprint, f.inspect(t).Fingerprint)
	raw, err := json.Marshal(p)
	require.NoError(t, err)
	require.JSONEq(t, `{"fingerprint":"`+p.Fingerprint+`","interruptions":[],"blocked":[],"daemons":[]}`, string(raw))
	op := f.reserve(t, p)
	f.reject(t, "preview_stop", nil, localipc.ErrorUnavailable)
	f.reject(t, "prepare_stop", workerStopPreparePayload{OperationID: "op-2", Fingerprint: p.Fingerprint}, localipc.ErrorUnavailable)
	f.reject(t, "cancel_stop", workerStopActionPayload{OperationID: "op-2", Ticket: op.Ticket}, localipc.ErrorInvalidRequest)
	f.reject(t, "commit_stop", workerStopActionPayload{OperationID: "op-1", Ticket: "bad"}, localipc.ErrorInvalidRequest)
	f.reject(t, "commit_stop", map[string]any{"operationId": op.OperationID, "ticket": op.Ticket, "results": []string{}}, localipc.ErrorInvalidRequest)
	require.True(t, f.paused.Load())
	require.Equal(t, map[string]bool{"cancelled": true}, f.call(t, "cancel_stop", op))
	require.False(t, f.paused.Load())
	f.reject(t, "commit_stop", op, localipc.ErrorInvalidRequest)
	f.reject(t, "prepare_stop", workerStopPreparePayload{OperationID: "op-1", Fingerprint: p.Fingerprint}, localipc.ErrorUnavailable)
	next := f.reserve(t, f.inspect(t))
	require.NotEqual(t, op.Ticket, next.Ticket)
	f.reject(t, "cancel_stop", op, localipc.ErrorInvalidRequest)
	for range 2 {
		require.Equal(t, map[string]bool{"submitted": true}, f.call(t, "commit_stop", next))
	}
	require.EqualValues(t, 1, f.stopped.Load())
	require.True(t, f.paused.Load())
	require.Equal(t, false, f.call(t, "status", nil).(map[string]any)["ready"])
}

func TestWorkerLocalManagementRejectsReadPermission(t *testing.T) {
	f := newStopFixture(t)
	for _, action := range []string{"prepare_stop", "commit_stop", "cancel_stop"} {
		req := f.request(t, action, nil)
		req.Permission = localipc.PermissionRead
		_, err := f.Handle(t.Context(), req)
		require.True(t, localipc.IsCode(err, localipc.ErrorPermissionDenied))
	}
	f.reject(t, "preview_stop", map[string]any{"evidence": map[string]any{}}, localipc.ErrorInvalidRequest)
	op := f.reserve(t, f.inspect(t))
	req := f.request(t, "commit_stop", op)
	req.Generation++
	_, err := f.Handle(t.Context(), req)
	require.True(t, localipc.IsCode(err, localipc.ErrorGenerationMismatch))
	f.call(t, "cancel_stop", op)
}

func TestWorkerLocalManagementRejectsChangedOrUnknown(t *testing.T) {
	f := newStopFixture(t)
	task := process.StopTaskEvidence{ID: "transfer", Kind: process.StopTaskMigration, Active: true, Cancellable: true}
	p := f.inspect(t)
	f.tasks = []process.StopTaskEvidence{task}
	f.reject(t, "prepare_stop", workerStopPreparePayload{OperationID: "op", Fingerprint: p.Fingerprint, AcceptImpact: true}, localipc.ErrorUnavailable)
	require.False(t, f.paused.Load())
	require.NotEmpty(t, f.inspect(t).Blocked)
	f.tasks = nil
	op := f.reserve(t, f.inspect(t))
	f.known = false
	f.reject(t, "commit_stop", op, localipc.ErrorUnavailable)
	require.False(t, f.paused.Load())
	require.NotEmpty(t, f.inspect(t).Blocked)
	f.known = true
	f.takeoverFailed = true
	require.NotEmpty(t, f.inspect(t).Blocked)
	f.takeoverFailed = false
	f.bots = []process.StopTargetEvidence{{ID: "bot-0", Active: true, BotShards: 1, BotConnections: 2, Generation: "gen"}}
	bot := f.inspect(t)
	require.NotEmpty(t, bot.Interruptions)
	require.NotEmpty(t, bot.Blocked)
	f.reject(t, "prepare_stop", workerStopPreparePayload{OperationID: "op", Fingerprint: bot.Fingerprint, AcceptImpact: true}, localipc.ErrorUnavailable)
	require.Zero(t, f.stopped.Load())
}

func TestWorkerLocalManagementTimeoutAndBackup(t *testing.T) {
	f := newStopFixture(t)
	require.NoError(t, f.manager.Create("example", "example", "", "", t.TempDir(), nil, false, process.ProcessTypeDirect, "", "", 0, 0))
	p := f.inspect(t)
	p.expires = time.Now().Add(-time.Second)
	f.reject(t, "prepare_stop", workerStopPreparePayload{OperationID: "op", Fingerprint: p.Fingerprint}, localipc.ErrorUnavailable)
	op := f.reserve(t, f.inspect(t))
	_, _, err := f.manager.BeginBackupRestore(t.Context(), "example")
	require.Error(t, err)
	f.mu.Lock()
	f.prepared.timer.Reset(time.Millisecond)
	f.mu.Unlock()
	require.Eventually(t, func() bool { return !f.paused.Load() }, time.Second, time.Millisecond)
	f.reject(t, "commit_stop", op, localipc.ErrorInvalidRequest)
	_, release, err := f.manager.BeginBackupRestore(t.Context(), "example")
	require.NoError(t, err)
	require.NotEmpty(t, f.inspect(t).Blocked)
	release()
	op = f.reserve(t, f.inspect(t))
	f.mu.Lock()
	f.prepared.expires = time.Now().Add(-time.Second)
	f.mu.Unlock()
	f.reject(t, "commit_stop", op, localipc.ErrorInvalidRequest)
	require.False(t, f.paused.Load())
	require.Zero(t, f.stopped.Load())
}

func TestWorkerStopGracefulHelper(t *testing.T) {
	if os.Getenv("JM_TEST_STOP_HELPER") != "1" {
		return
	}
	require.NoError(t, os.WriteFile("ready", nil, 0600))
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		if in.Text() == "end" {
			require.NoError(t, os.WriteFile("saved", nil, 0600))
			return
		}
	}
}

func TestWorkerLocalManagementGracefulDirect(t *testing.T) {
	t.Setenv("JIANMANAGER_JMCTL_MANAGED", "1")
	f := newStopFixture(t)
	dir := t.TempDir()
	exe, err := os.Executable()
	require.NoError(t, err)
	cmd := `"` + exe + `" -test.run=TestWorkerStopGracefulHelper`
	env := map[string]string{"JM_TEST_STOP_HELPER": "1"}
	if runtime.GOOS == "windows" {
		// cmd /c 经 os/exec 传入带引号的复合参数时会重写引号。
		env["JM_TEST_EXE"] = `"` + exe + `"`
		cmd = "%JM_TEST_EXE% -test.run=TestWorkerStopGracefulHelper"
	}
	f.manager.SetMemGuard(process.MemGuardConfig{Disabled: true})
	require.NoError(t, f.manager.Create("direct-test", "test", cmd, "end", dir, env, false, process.ProcessTypeDirect, "", "", 0, 15))
	require.NoError(t, f.manager.Start("direct-test"))
	t.Cleanup(func() {
		if f.manager.GetInstancePID("direct-test") != 0 {
			f.manager.SetManagedStopping(false)
			_ = f.manager.SendCommand("direct-test", "end")
			require.Eventually(t, func() bool { return f.manager.GetInstancePID("direct-test") == 0 }, 15*time.Second, 25*time.Millisecond)
		}
	})
	require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(dir, "ready")); return err == nil }, 30*time.Second, 25*time.Millisecond)
	p := f.inspect(t)
	require.Empty(t, p.Blocked)
	require.Len(t, p.Interruptions, 1)
	require.Contains(t, p.Interruptions[0], "direct-test")
	f.reject(t, "prepare_stop", workerStopPreparePayload{OperationID: "op", Fingerprint: p.Fingerprint}, localipc.ErrorUnavailable)
	require.False(t, f.paused.Load())
	op := f.reserve(t, p)
	require.Error(t, f.manager.Restart("direct-test"))
	require.NoFileExists(t, filepath.Join(dir, "saved"))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	_, err = f.Handle(ctx, f.request(t, "commit_stop", op))
	require.NoError(t, err)
	require.EqualValues(t, 1, f.stopped.Load())
	require.FileExists(t, filepath.Join(dir, "saved"))
	st, err := f.manager.GetState("direct-test")
	require.NoError(t, err)
	require.Equal(t, process.StateStopped, st)
}

func TestWorkerLocalManagementVerifiesRemainingLoad(t *testing.T) {
	before := process.StopPreflightEvidence{LoadKnown: true, LoadFresh: true, Targets: []process.StopTargetEvidence{
		{ID: "daemon", ProcessType: process.ProcessTypeDaemon, Active: true, DaemonPreserved: true, Generation: "v1"},
		{ID: "direct", ProcessType: process.ProcessTypeDirect, Active: true},
		{ID: "docker", ProcessType: process.ProcessTypeDocker, Active: true, ContainerID: "container", Generation: "v1"},
	}}
	after := before
	after.Targets = append([]process.StopTargetEvidence(nil), before.Targets...)
	direct, docker := &after.Targets[1], &after.Targets[2]
	require.False(t, verifiedWorkerStop(before, after))
	direct.Active = false
	require.False(t, verifiedWorkerStop(before, after))
	direct.ExitVerified = true
	docker.Active = false
	require.False(t, verifiedWorkerStop(before, after))
	docker.ContainerStopped = true
	require.True(t, verifiedWorkerStop(before, after))
	docker.Generation = "v2"
	require.False(t, verifiedWorkerStop(before, after))
	docker.Generation = "v1"
	after.Targets[0].Generation = "v2"
	require.False(t, verifiedWorkerStop(before, after))
	after.LoadKnown = false
	require.False(t, verifiedWorkerStop(before, after))
}

func TestWorkerLocalManagementRefusesLateTask(t *testing.T) {
	f := newStopFixture(t)
	op := f.reserve(t, f.inspect(t))
	reads := 0
	f.extra = func(context.Context) ([]process.StopTargetEvidence, []process.StopTaskEvidence, bool) {
		reads++
		if reads == 2 {
			return nil, []process.StopTaskEvidence{{ID: "late", Kind: process.StopTaskOperation, Active: true}}, true
		}
		return nil, nil, true
	}
	f.reject(t, "commit_stop", op, localipc.ErrorUnavailable)
	require.False(t, f.paused.Load())
	require.Zero(t, f.stopped.Load())
}
