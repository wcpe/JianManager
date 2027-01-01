package grpc

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/metrics"
)

func TestObservationChecksListener(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux listener ownership")
	}
	l, e := net.Listen("tcp4", net.JoinHostPort(net.IPv4(127, 0, 0, 1).String(), "0"))
	require.NoError(t, e)
	defer l.Close()
	_, e = listenerStarted(t.Context(), os.Getpid(), l.Addr().(*net.TCPAddr).Port)
	require.NoError(t, e)
	client, e := net.Dial("tcp", l.Addr().String())
	require.NoError(t, e)
	defer client.Close()
	peer, e := l.Accept()
	require.NoError(t, e)
	defer peer.Close()
	require.True(t, ownedConnection(t.Context(), os.Getpid(), client))
	require.False(t, ownedConnection(t.Context(), -1, client))
}
func TestVelocityRequiresLiveStatusAndStableFile(t *testing.T) {
	for _, scenario := range []string{"verified", "not-loaded", "offline", "wrong-value", "changed", "restarted", "passthrough"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			f := filepath.Join(dir, "velocity.toml")
			body := "show-max-players = 60\n"
			if scenario == "passthrough" {
				body += "[ping-passthrough]\nplayers=true\n"
			}
			require.NoError(t, os.WriteFile(f, []byte(body), 0600))
			stamp := time.Now().Add(-time.Hour)
			require.NoError(t, os.Chtimes(f, stamp, stamp))
			started := time.Now().Add(-time.Minute).UnixMilli()
			if scenario == "not-loaded" {
				started = stamp.Add(-time.Second).UnixMilli()
			}
			v, e := velocityObservation(t.Context(), dir, 25565, func() (int64, error) { return started, nil }, func() (*metrics.SLPSnapshot, error) {
				switch scenario {
				case "offline":
					return nil, errVelocityObservation
				case "wrong-value":
					return &metrics.SLPSnapshot{PlayersMax: 61}, nil
				case "changed":
					require.NoError(t, os.WriteFile(f, []byte("show-max-players = 61\n"), 0600))
				case "restarted":
					started++
				}
				return &metrics.SLPSnapshot{PlayersMax: 60}, nil
			})
			if scenario != "verified" {
				require.Error(t, e)
				require.Nil(t, v)
				return
			}
			require.NoError(t, e)
			require.EqualValues(t, 60, v.ObservedMax)
			require.Len(t, v.ConfigDigest, 64)
		})
	}
}

func TestVelocityResolvesManagedShell(t *testing.T) {
	root := &fakeProcNode{pid: 11, name: "sh", createdAtUnixMs: 100}
	_, e := velocityJVM(t.Context(), root)
	require.Error(t, e)
	root.children = []procNode{&fakeProcNode{pid: 12, name: "java", createdAtUnixMs: 120}}
	id, e := velocityJVM(t.Context(), root)
	require.NoError(t, e)
	require.Equal(t, 12, id)
	root.children = append(root.children, &fakeProcNode{pid: 13, name: "java", createdAtUnixMs: 130})
	_, e = velocityJVM(t.Context(), root)
	require.Error(t, e)
}
