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
	for _, frame := range []string{CtrlSafeStop + " invalid", control(uuid.NewString(), time.Second), control(run, -time.Second), control(run, time.Minute)} {
		w.handleControl(frame)
		require.Empty(t, in.String())
		require.Empty(t, w.safeStopID)
	}
	w.cfg.StopCommand = "end"
	w.handleControl(control(run, time.Second))
	require.Empty(t, in.String())
	w.cfg.StopCommand = "stop"
	w.handleControl(control(run, time.Second))
	w.handleControl(control(run, time.Second))
	require.Equal(t, "stop\n", in.String())
	require.Equal(t, StateStopping, w.state)
	require.Equal(t, op, w.safeStopID)
}

type rejectedStdin struct{ safeStopStdin }

func (*rejectedStdin) Write([]byte) (int, error) { return 0, os.ErrClosed }

func TestSafeStopWriteFailureLeavesRunning(t *testing.T) {
	w := &Wrapper{javaRunID: uuid.NewString(), javaCmd: &exec.Cmd{Process: &os.Process{Pid: 1}}, javaStdin: &rejectedStdin{}, state: StateRunning}
	w.handleControl(fmt.Sprintf("%s %s %s %d", CtrlSafeStop, w.javaRunID, uuid.NewString(), time.Now().Add(time.Second).UnixMilli()))
	require.Equal(t, StateRunning, w.state)
	require.Empty(t, w.safeStopID)
}
