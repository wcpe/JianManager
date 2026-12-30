package process

import (
	"context"
	"net"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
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
