package grpc

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	sysproc "github.com/shirou/gopsutil/v4/process"

	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"github.com/wcpe/JianManager/internal/worker/metrics"
	"github.com/wcpe/JianManager/proto/workerpb"
)

var errRuntimeObservation = errors.New("无法证实当前实例的运行值")

// 只认当前受管 Java 进程持有的监听端口。查不到所有者时不降级为探测任意同端口服务。
func listenerStarted(ctx context.Context, pid, port int) (int64, error) {
	p, e := sysproc.NewProcessWithContext(ctx, int32(pid))
	if e != nil {
		return 0, errRuntimeObservation
	}
	started, e := p.CreateTimeWithContext(ctx)
	if e != nil || started <= 0 {
		return 0, errRuntimeObservation
	}
	sockets, e := p.ConnectionsWithContext(ctx)
	if e != nil {
		return 0, errRuntimeObservation
	}
	for _, s := range sockets {
		ip := net.ParseIP(s.Laddr.IP)
		if s.Pid == int32(pid) && s.Status == "LISTEN" && s.Laddr.Port == uint32(port) && (ip.IsLoopback() || ip.IsUnspecified()) {
			return started, nil
		}
	}
	return 0, errRuntimeObservation
}

// 核对同一条已建立连接，避免双栈监听和端口复用时把另一进程的响应记给本实例。
func ownedConnection(ctx context.Context, pid int, conn net.Conn) bool {
	local, lok := conn.LocalAddr().(*net.TCPAddr)
	remote, rok := conn.RemoteAddr().(*net.TCPAddr)
	if !lok || !rok || !local.IP.IsLoopback() || !remote.IP.IsLoopback() {
		return false
	}
	p, err := sysproc.NewProcessWithContext(ctx, int32(pid))
	if err != nil {
		return false
	}
	// TCP 握手可以早于代理 accept，短暂等待服务端拿到连接。
	for attempt := 0; attempt < 6; attempt++ {
		sockets, e := p.ConnectionsWithContext(ctx)
		if e != nil {
			return false
		}
		for _, socket := range sockets {
			if socket.Pid == int32(pid) && socket.Status == "ESTABLISHED" && socket.Laddr.Port == uint32(remote.Port) && socket.Raddr.Port == uint32(local.Port) &&
				net.ParseIP(socket.Laddr.IP).Equal(remote.IP) && net.ParseIP(socket.Raddr.IP).Equal(local.IP) {
				return true
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(25 * time.Millisecond):
		}
	}
	return false
}

func velocityJVM(ctx context.Context, root procNode) (int, error) {
	tree, e := collectProcessTreeIn(ctx, root)
	if e != nil {
		return 0, errRuntimeObservation
	}
	pid := 0
	for _, node := range tree {
		name, e := node.Name(ctx)
		if e != nil {
			return 0, errRuntimeObservation
		}
		if strings.EqualFold(name, "java") || strings.EqualFold(name, "java.exe") {
			if pid != 0 {
				return 0, errRuntimeObservation
			}
			pid = int(node.PID())
		}
	}
	if pid <= 0 {
		return 0, errRuntimeObservation
	}
	return pid, nil
}

func runtimeProbe(ctx context.Context, rootPID, port int) (func() (int64, error), func() (*metrics.SLPSnapshot, error)) {
	pid := 0
	return func() (int64, error) {
			root, e := sysproc.NewProcessWithContext(ctx, int32(rootPID))
			if e != nil {
				return 0, errRuntimeObservation
			}
			next, e := velocityJVM(ctx, &gopsutilNode{proc: root})
			if e != nil || pid != 0 && pid != next {
				return 0, errRuntimeObservation
			}
			pid = next
			return listenerStarted(ctx, pid, port)
		}, func() (*metrics.SLPSnapshot, error) {
			host := net.IPv4(127, 0, 0, 1).String()
			dialer := net.Dialer{Timeout: time.Second}
			conn, e := dialer.DialContext(ctx, "tcp4", net.JoinHostPort(host, strconv.Itoa(port)))
			if e != nil {
				return nil, errRuntimeObservation
			}
			defer conn.Close()
			if !ownedConnection(ctx, pid, conn) {
				return nil, errRuntimeObservation
			}
			return metrics.PingSLPConn(conn, host, port, 1500*time.Millisecond)
		}
}

func velocityObservation(ctx context.Context, dir string, port int, started func() (int64, error), ping func() (*metrics.SLPSnapshot, error)) (*workerpb.VelocityObservation, error) {
	ms, e := started()
	if e != nil || ms <= 0 || port <= 0 || port > 65535 {
		return nil, errRuntimeObservation
	}
	const name = gitopsconfig.Velocity
	paths := map[string]bool{name: true}
	before, code := scanSample(ctx, dir, paths, true)
	if code != "" || len(before.files) != 1 {
		return nil, errRuntimeObservation
	}
	file := before.files[0]
	modified := before.seen[name].info.ModTime().UnixMilli()
	if modified <= 0 || modified >= ms {
		return nil, errRuntimeObservation
	}
	var doc map[string]any
	if toml.Unmarshal(file.Content, &doc) != nil {
		return nil, errRuntimeObservation
	}
	max, ok := doc["show-max-players"].(int64)
	if !ok || max <= 0 || max > 1<<31-1 {
		return nil, errRuntimeObservation
	}
	switch passthrough := doc["ping-passthrough"].(type) {
	case nil:
	case string:
		if passthrough != "DISABLED" {
			return nil, errRuntimeObservation
		}
	case map[string]any:
		if passthrough["players"] != false {
			return nil, errRuntimeObservation
		}
	default:
		return nil, errRuntimeObservation
	}
	live, e := ping()
	if e != nil || live == nil || live.PlayersOnline < 0 || int64(live.PlayersMax) != max {
		return nil, errRuntimeObservation
	}
	after, code := scanSample(ctx, dir, paths, false)
	if code != "" || !before.sameFiles(after) {
		return nil, errRuntimeObservation
	}
	again, e := started()
	if e != nil || ms != again || ctx.Err() != nil {
		return nil, errRuntimeObservation
	}
	return &workerpb.VelocityObservation{ConfigDigest: file.Sha256, ProcessStartedMs: ms, FileModifiedMs: modified,
		ConfiguredMax: int32(max), ObservedMax: live.PlayersMax, ServerPort: uint32(port)}, nil
}

// 后端启动时会重写 properties。前后两次稳定采样与控制面的冻结语义、实时响应共同作为证据。
func backendObservation(ctx context.Context, dir string, port int, started func() (int64, error), ping func() (*metrics.SLPSnapshot, error), companions ...string) (*workerpb.BackendObservation, error) {
	ms, e := started()
	if e != nil || ms <= 0 || port <= 0 || port > 65535 {
		return nil, errRuntimeObservation
	}
	paths := map[string]bool{gitopsconfig.Properties: true}
	for _, name := range companions {
		if paths[name] || !gitopsconfig.BackendCompanion(name) {
			return nil, errRuntimeObservation
		}
		paths[name] = true
		paths[gitopsconfig.Directory] = false
	}
	before, code := scanSample(ctx, dir, paths, true)
	if code != "" || len(before.files) != 1+len(companions) {
		return nil, errRuntimeObservation
	}
	var file *workerpb.GitOpsConfigFile
	semantic := map[string]string{}
	for _, f := range before.files {
		if f.Path == gitopsconfig.Properties {
			file = f
			continue
		}
		if f.SemanticSha256 == "" || !paths[f.Path] {
			return nil, errRuntimeObservation
		}
		semantic[f.Path] = f.SemanticSha256
	}
	if file == nil || len(semantic) != len(companions) {
		return nil, errRuntimeObservation
	}
	expected, ok := gitopsconfig.ReadBackendSettings(string(file.Content))
	if !ok {
		return nil, errRuntimeObservation
	}
	live, e := ping()
	if e != nil || live == nil || live.PlayersOnline < 0 || live.PlayersMax != expected.Max {
		return nil, errRuntimeObservation
	}
	motd := gitopsconfig.PlainMOTD(live.PlainDescription)
	if expected.MOTD != "" && motd != expected.MOTD {
		return nil, errRuntimeObservation
	}
	after, code := scanSample(ctx, dir, paths, false)
	if code != "" || !before.sameFiles(after) {
		return nil, errRuntimeObservation
	}
	again, e := started()
	if e != nil || ms != again || ctx.Err() != nil {
		return nil, errRuntimeObservation
	}
	return &workerpb.BackendObservation{CompanionSemantics: semantic, ConfigDigest: file.Sha256, SemanticDigest: expected.Semantic, ProcessStartedMs: ms, ObservedMax: live.PlayersMax, MotdDigest: motd, ServerPort: uint32(port)}, nil
}
