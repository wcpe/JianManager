package daemon

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type safeStopStdin struct{ bytes.Buffer }

func (*safeStopStdin) Close() error { return nil }

// 传输前检查无法代替 wrapper 写入前的二次校验。
func TestSafeStopFrameGuards(t *testing.T) {
	run, op := uuid.NewString(), uuid.NewString()
	control := func(id string, validFor time.Duration) string {
		return fmt.Sprintf("%s %s %s %d", CtrlSafeStop, id, op, time.Now().Add(validFor).UnixMilli())
	}
	in := &safeStopStdin{}
	w := &Wrapper{javaRunID: run, javaCmd: &exec.Cmd{Process: &os.Process{Pid: 1}}, state: StateRunning, javaStdin: in}
	w.pidFile = NewPIDFile(PIDFileName(t.TempDir(), "test"))
	require.NoError(t, w.pidFile.WriteRecord(PIDRecord{JavaRunID: run}))
	for _, frame := range []string{CtrlSafeStop + " invalid", control(uuid.NewString(), time.Second), control(run, -time.Second), control(run, time.Minute)} {
		w.handleControl(frame)
		require.Empty(t, in.String())
		require.Empty(t, w.safeStopID)
	}
	for _, cmd := range []string{"halt", "END", "end now", "stop\nend", "end\rstop"} {
		w.cfg.StopCommand = cmd
		w.handleControl(control(run, time.Second))
		require.Empty(t, in.String())
		require.Empty(t, w.safeStopID)
		require.Equal(t, StateRunning, w.state)
	}
	w.cfg.StopCommand = "stop"
	w.handleControl(control(run, time.Second))
	w.handleControl(control(run, time.Second))
	require.Equal(t, "stop\n", in.String())
	require.Equal(t, StateStopping, w.state)
	require.Equal(t, op, w.safeStopID)
}

func TestSafeStopUsesProxyCommandOnce(t *testing.T) {
	in := &safeStopStdin{}
	run, op := uuid.NewString(), uuid.NewString()
	w := &Wrapper{cfg: WrapperConfig{StopCommand: "end"}, javaRunID: run, javaCmd: &exec.Cmd{Process: &os.Process{Pid: 1}}, javaStdin: in, state: StateRunning}
	w.pidFile = NewPIDFile(PIDFileName(t.TempDir(), "test"))
	require.NoError(t, w.pidFile.WriteRecord(PIDRecord{JavaRunID: run}))
	frame := fmt.Sprintf("%s %s %s %d", CtrlSafeStop, run, op, time.Now().Add(2*time.Second).UnixMilli())
	w.handleControl(frame + " stop")
	require.Empty(t, in.String())
	w.handleControl(frame)
	w.handleControl(frame)
	require.Equal(t, "end\n", in.String())
	require.Equal(t, StateStopping, w.state)
	require.Equal(t, op, w.safeStopID)
	rec, err := w.pidFile.ReadRecord()
	require.NoError(t, err)
	require.Equal(t, op, rec.SafeStopID)
}

type rejectedStdin struct{ safeStopStdin }

func (*rejectedStdin) Write([]byte) (int, error) { return 0, os.ErrClosed }

func TestSafeStopWriteFailureLeavesRunning(t *testing.T) {
	w := &Wrapper{javaRunID: uuid.NewString(), javaCmd: &exec.Cmd{Process: &os.Process{Pid: 1}}, javaStdin: &rejectedStdin{}, state: StateRunning}
	w.pidFile = NewPIDFile(PIDFileName(t.TempDir(), "test"))
	require.NoError(t, w.pidFile.WriteRecord(PIDRecord{JavaRunID: w.javaRunID}))
	w.handleControl(fmt.Sprintf("%s %s %s %d", CtrlSafeStop, w.javaRunID, uuid.NewString(), time.Now().Add(time.Second).UnixMilli()))
	require.Equal(t, StateRunning, w.state)
	require.Empty(t, w.safeStopID)
}

func TestGameRunIDOnlyExistsInProcessEnv(t *testing.T) {
	cfg := WrapperConfig{WorkDir: t.TempDir(), EnvVars: map[string]string{gameRunKey: "untrusted", "jm_game_run_id": "untrusted", "OTHER": "ok"}}
	cmd := buildJavaCmd(cfg)
	id := uuid.NewString()
	got := withGameRunID(cmd.Env, id)
	require.Contains(t, got, gameRunKey+"="+id)
	require.NotContains(t, got, gameRunKey+"=untrusted")
	require.NotContains(t, got, "jm_game_run_id=untrusted")
	require.Contains(t, got, "OTHER=ok")
	data, err := os.ReadFile(cfg.WorkDir + "/.env")
	require.NoError(t, err)
	require.NotContains(t, string(data), gameRunKey)
	require.NotContains(t, string(data), id)
	require.NotContains(t, string(data), "untrusted")
}
