package process

import (
	"context"
	"net"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/daemon"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type safeWriteFailure struct{ net.Conn }

func (safeWriteFailure) Write([]byte) (int, error) { return 0, os.ErrClosed }

func TestSafeStopEncodingFailureNeverKills(t *testing.T) {
	local, peer := net.Pipe()
	defer peer.Close()
	defer local.Close()
	d := &daemonStrategy{state: StateRunning, conn: &safeWriteFailure{local}}
	err := d.issueSafeStop(context.Background(), &workerpb.SafeStopRequest{ExpectedProcessId: uuid.NewString(), OperationId: uuid.NewString(), ValidUntilMs: time.Now().Add(time.Second).UnixMilli()})
	require.Error(t, err)
	require.Equal(t, StateRunning, d.state)
}

// 控制帧写入成功后，wrapper 可能因过期或写盘失败而未向业务进程发送 stop。
// 等待过期并重验同代 PID 记录后，只有确实未接收的请求可以重试。
func TestSafeStopRetryAfterUnacceptedFrame(t *testing.T) {
	m, fixture, file, alive := newLifecycleDaemon(t)
	d := fixture.daemonStrategy
	inst := m.instances["test"]
	inst.strategy, inst.ServerPort = d, 25565
	alive[101], alive[102] = true, true
	rec, err := file.ReadRecord()
	require.NoError(t, err)
	rec.JavaRunID = uuid.NewString()
	require.NoError(t, file.WriteRecord(*rec))
	local, peer := net.Pipe()
	defer local.Close()
	defer peer.Close()
	d.conn = local
	req := &workerpb.SafeStopRequest{Target: &workerpb.SafeLifecycleTarget{InstanceUuid: "test", ServerPort: 25565},
		ExpectedProcessId: rec.JavaRunID, OperationId: uuid.NewString()}
	send := func() {
		t.Helper()
		req.ValidUntilMs = time.Now().Add(time.Second).UnixMilli()
		read := make(chan error, 1)
		go func() {
			_, e := daemon.Decode(peer)
			read <- e
		}()
		require.NoError(t, d.issueSafeStop(t.Context(), req))
		require.NoError(t, <-read)
	}
	send()
	rec.SafeStopID = req.OperationId
	require.NoError(t, file.WriteRecord(*rec))
	time.Sleep(time.Until(time.UnixMilli(req.ValidUntilMs).Add(time.Millisecond)))
	_, err = m.InspectSafeLifecycle(t.Context(), req.Target)
	require.ErrorIs(t, err, ErrSafeStopBlocked)
	require.Equal(t, StateStopping, d.State())
	rec.SafeStopID = ""
	require.NoError(t, file.WriteRecord(*rec))
	receipt, err := m.InspectSafeLifecycle(t.Context(), req.Target)
	require.NoError(t, err)
	require.Equal(t, rec.JavaRunID, receipt.ProcessId)
	send()
}

func TestSafeStopRejectsAmbiguousRetry(t *testing.T) {
	local, peer := net.Pipe()
	defer local.Close()
	defer peer.Close()
	d := &daemonStrategy{state: StateStopping, conn: local}
	run := uuid.NewString()
	require.False(t, d.confirmRunning(run, 2), "普通停止不能复位")
	d.safeStop = &safeStopDispatch{conn: local, runID: run, until: 1}
	require.False(t, d.confirmRunning(run, 1), "过期前的采样不能复位")
	require.False(t, d.confirmRunning(uuid.NewString(), 2), "不同代次不能复位")
	d.conn = peer
	require.False(t, d.confirmRunning(run, 2), "换连后不能复位旧帧")
	require.Equal(t, StateStopping, d.state)
}
