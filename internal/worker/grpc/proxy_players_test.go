package grpc

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/proto/workerpb"
	"google.golang.org/protobuf/proto"
)

// 只在测试中登记一份内存实例。回环监听器只回答状态查询，不启动游戏服务。
func localProxyTarget(t *testing.T) (*Server, *process.Manager, net.Listener) {
	t.Helper()
	dir := t.TempDir()
	mgr := process.NewManager(dir)
	require.NoError(t, mgr.Create("proxy-id", "test", "", "", dir, nil, false, process.ProcessTypeDaemon, "", "", 0, 0))
	inst, _ := mgr.GetInstance("proxy-id")
	inst.State = process.StateRunning
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	mgr.SetServerPort("proxy-id", ln.Addr().(*net.TCPAddr).Port)
	return NewServer(mgr, "node", nil, nil, nil), mgr, ln
}

func servePlayerStatus(ln net.Listener, reply string, beforeReply func()) <-chan error {
	done := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		br := bufio.NewReader(conn)
		for range 2 {
			size, e := binary.ReadUvarint(br)
			if e != nil || size == 0 || size > 512 {
				done <- errors.New("握手或状态查询帧异常")
				return
			}
			if _, e = io.CopyN(io.Discard, br, int64(size)); e != nil {
				done <- e
				return
			}
		}
		if beforeReply != nil {
			beforeReply()
		}
		if _, err = conn.Write(append([]byte{byte(len(reply) + 2), 0, byte(len(reply))}, reply...)); err != nil {
			done <- err
			return
		}
		var ping [10]byte
		if _, err = io.ReadFull(br, ping[:]); err != nil {
			done <- err
			return
		}
		if ping[0] != 9 || ping[1] != 1 {
			done <- errors.New("SLP 没有完成 Ping")
			return
		}
		_, err = conn.Write(ping[:])
		done <- err
	}()
	return done
}

func TestProxyPlayersInResourceSample(t *testing.T) {
	for _, tt := range []struct {
		name, reply string
		want        *int32
		changed     bool
	}{
		{"online", `{"players":{"online":24,"max":100}}`, new(int32(24)), false},
		{"real zero", `{"players":{"online":0,"max":100}}`, new(int32(0)), false},
		{"missing", `{"players":{"max":100}}`, nil, false},
		{"port changed", `{"players":{"online":18}}`, nil, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, mgr, ln := localProxyTarget(t)
			done := servePlayerStatus(ln, tt.reply, func() {
				if tt.changed {
					mgr.SetServerPort("proxy-id", 0)
				}
			})
			before := time.Now().UnixMilli()
			got, err := s.GetInstanceResourceSnapshot(t.Context(), &workerpb.GetInstanceResourceSnapshotRequest{InstanceUuid: "proxy-id", IncludeProxyPlayers: true, OmitWorkDir: true})
			require.NoError(t, err)
			select {
			case err := <-done:
				require.NoError(t, err)
			case <-time.After(3 * time.Second):
				t.Fatal("没有完成代理状态探测")
			}
			raw, err := proto.Marshal(got)
			require.NoError(t, err)
			decoded := new(workerpb.GetInstanceResourceSnapshotResponse)
			require.NoError(t, proto.Unmarshal(raw, decoded))
			require.Equal(t, tt.want, decoded.OnlinePlayers)
			if tt.want == nil {
				require.Zero(t, decoded.OnlinePlayersObservedAtUnixMs)
			} else {
				require.GreaterOrEqual(t, decoded.OnlinePlayersObservedAtUnixMs, before)
			}
		})
	}
}

func TestResourceSnapshotNoImplicitProxyProbe(t *testing.T) {
	s, mgr, ln := localProxyTarget(t)
	req := &workerpb.GetInstanceResourceSnapshotRequest{InstanceUuid: "proxy-id"}
	got, err := s.GetInstanceResourceSnapshot(t.Context(), req)
	require.NoError(t, err)
	require.Nil(t, got.OnlinePlayers)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req.IncludeProxyPlayers = true
	got, err = s.GetInstanceResourceSnapshot(ctx, req)
	require.NoError(t, err)
	require.Nil(t, got.OnlinePlayers)
	mgr.SetServerPort("proxy-id", 0)
	got, err = s.GetInstanceResourceSnapshot(t.Context(), req)
	require.NoError(t, err)
	require.Nil(t, got.OnlinePlayers)
	require.NoError(t, ln.(*net.TCPListener).SetDeadline(time.Now().Add(20*time.Millisecond)))
	c, err := ln.Accept()
	if c != nil {
		_ = c.Close()
		t.Fatal("普通配额查询、取消请求和未登记端口不应连接代理")
	}
	var ne net.Error
	require.ErrorAs(t, err, &ne)
	require.True(t, ne.Timeout())
}

func TestResourceProxyStatusTimeoutDoesNotFabricateZero(t *testing.T) {
	s, _, ln := localProxyTarget(t)
	ctx, cancel := context.WithTimeout(t.Context(), 240*time.Millisecond)
	defer cancel()
	start := time.Now()
	got, err := s.GetInstanceResourceSnapshot(ctx, &workerpb.GetInstanceResourceSnapshotRequest{InstanceUuid: "proxy-id", IncludeProxyPlayers: true})
	require.NoError(t, err)
	require.Nil(t, got.OnlinePlayers)
	require.Less(t, time.Since(start), time.Second)
	_ = ln.Close()
}

func TestResourceProxyFallsBackToQueryOnlyWhenSLPHasNoPlayers(t *testing.T) {
	s, mgr, ln := localProxyTarget(t)
	pc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer pc.Close()
	mgr.SetQueryPort("proxy-id", pc.LocalAddr().(*net.UDPAddr).Port)
	req := &workerpb.GetInstanceResourceSnapshotRequest{InstanceUuid: "proxy-id", IncludeProxyPlayers: true, OmitWorkDir: true}
	pong := servePlayerStatus(ln, `{"players":{"online":0,"max":50}}`, nil)
	got, err := s.GetInstanceResourceSnapshot(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, new(int32(0)), got.OnlinePlayers)
	require.NoError(t, <-pong)
	_ = pc.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
	var buf [512]byte
	_, _, err = pc.ReadFromUDP(buf[:])
	var ne net.Error
	require.ErrorAs(t, err, &ne)
	require.True(t, ne.Timeout(), "真实零人时不应再查询其他口径")
	_ = pc.SetReadDeadline(time.Now().Add(2 * time.Second))
	done := make(chan error, 1)
	go func() {
		for _, payload := range []string{"12345\x00", "splitnum\x00\x80\x00numplayers\x0019\x00\x00\x01player_\x00\x00\x00"} {
			n, peer, e := pc.ReadFromUDP(buf[:])
			if e != nil || n < 7 {
				done <- errors.New("未收到 Query 请求")
				return
			}
			if _, e = pc.WriteToUDP(append(append([]byte(nil), buf[2:7]...), payload...), peer); e != nil {
				done <- e
				return
			}
		}
		done <- nil
	}()
	pong = servePlayerStatus(ln, `{"players":{"max":50}}`, nil)
	got, err = s.GetInstanceResourceSnapshot(t.Context(), req)
	require.NoError(t, err)
	require.NoError(t, <-pong)
	require.NoError(t, <-done)
	require.Equal(t, new(int32(19)), got.OnlinePlayers)
}

// 代理忙碌时仍可能在本次采样窗口内给出有效人数。不能退回到几十秒前的心跳。
func TestResourceProxyAcceptsDelayedLiveReply(t *testing.T) {
	s, _, ln := localProxyTarget(t)
	done := servePlayerStatus(ln, `{"players":{"online":24}}`, func() { time.Sleep(225 * time.Millisecond) })
	r, err := s.GetInstanceResourceSnapshot(t.Context(), &workerpb.GetInstanceResourceSnapshotRequest{InstanceUuid: "proxy-id", IncludeProxyPlayers: true, OmitWorkDir: true})
	require.NoError(t, err)
	require.True(t, r.ProxyPlayersSupported)
	require.Equal(t, new(int32(24)), r.OnlinePlayers)
	require.NoError(t, <-done)
}
