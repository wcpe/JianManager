package metrics

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// 复现代理只有处理 Ping 才归还本次计数的逻辑。所有流量都在临时回环端口内。
func TestSLPCompletesPingAfterStatus(t *testing.T) {
	for _, mode := range []string{"pong", "silent", "closed"} {
		t.Run(mode, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			defer ln.Close()
			done := make(chan error, 1)
			go func() {
				conn, err := ln.Accept()
				if err != nil {
					done <- err
					return
				}
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
				br := bufio.NewReader(conn)
				for range 2 {
					n, e := readVarInt(br)
					if e != nil || n < 1 || n > 512 {
						done <- errors.New("状态查询帧无效")
						return
					}
					if _, err := io.CopyN(io.Discard, br, int64(n)); err != nil {
						done <- err
						return
					}
				}
				var reply bytes.Buffer
				writeVarInt(&reply, 0)
				writeString(&reply, `{"players":{"max":10,"online":5},"description":"ready"}`)
				if _, err := conn.Write(framePacket(reply.Bytes())); err != nil {
					done <- err
					return
				}
				if mode == "closed" {
					done <- nil
					return
				}
				var frame [10]byte
				if _, err := io.ReadFull(br, frame[:]); err != nil {
					done <- err
					return
				}
				if frame[0] != 9 || frame[1] != 1 || binary.BigEndian.Uint64(frame[2:]) == 0 {
					done <- errors.New("未收到完整 Ping")
					return
				}
				if mode == "pong" {
					_, err = conn.Write(frame[:])
				} else {
					_ = conn.SetReadDeadline(time.Now().Add(time.Second))
					_, err = br.ReadByte()
					if errors.Is(err, io.EOF) {
						err = nil
					}
				}
				done <- err
			}()
			snap, err := PingSLP("127.0.0.1", ln.Addr().(*net.TCPAddr).Port, 2*time.Second)
			require.NoError(t, err)
			require.EqualValues(t, 5, snap.PlayersOnline)
			require.NoError(t, <-done)
		})
	}
}

func TestSLPPingRespectsDeadline(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	_ = client.SetDeadline(time.Now().Add(time.Second))
	finishSLPPing(client, time.Now().Add(-time.Second))
	_ = server.SetReadDeadline(time.Now().Add(10 * time.Millisecond))
	_, err := server.Read(make([]byte, 1))
	require.ErrorIs(t, err, os.ErrDeadlineExceeded)
}

func TestDirectPlayersRemainIndependentOfCachedProbeAndNameSample(t *testing.T) {
	probe := &ProbeSnapshot{PlayersOnline: 23}
	for _, count := range []int32{24, 0} {
		telemetry := Orchestrate(probe, &SLPSnapshot{PlayersOnline: count, PlayerSample: []string{"sample"}}, &QuerySnapshot{PlayersOnline: 4, PlayersOnlineAvailable: true})
		require.EqualValues(t, 23, telemetry.PlayersOnline)
		require.Equal(t, &count, telemetry.DirectOnlinePlayers)
	}
	withQuery := Orchestrate(probe, &SLPSnapshot{PlayersOnline: -1}, &QuerySnapshot{PlayersOnline: 19, PlayersOnlineAvailable: true})
	require.Equal(t, new(int32(19)), withQuery.DirectOnlinePlayers)
	require.Nil(t, Orchestrate(probe, nil, nil).DirectOnlinePlayers)
}
