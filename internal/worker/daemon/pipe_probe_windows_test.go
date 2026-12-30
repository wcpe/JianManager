package daemon

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestWindowsWrapperProbeDoesNotAccept(t *testing.T) {
	dir := t.TempDir()
	id := fmt.Sprintf("probe-no-handoff-%d", os.Getpid())
	listener, e := Listen(SocketAddr(dir, id))
	require.NoError(t, e)
	defer listener.Close()
	accepted := make(chan struct{}, 3)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
			accepted <- struct{}{}
		}
	}()
	require.True(t, SocketServed(dir, id))
	select {
	case <-accepted:
		t.Fatal("只读探测触发 Accept，可能抢占现有连接")
	case <-time.After(30 * time.Millisecond):
	}
}
