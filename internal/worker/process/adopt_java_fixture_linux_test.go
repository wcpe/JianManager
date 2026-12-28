//go:build linux

package process

import (
	"encoding/binary"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// 验收补足：真实 java 进程夹具的编译与启动辅助（Linux）。
//
// 为什么需要真 java（而不是 `sleep`）：该目标登记为未验收的三项里，有两项恰好是 `sleep` 表达
// 不出来的——「健康巡检覆盖」要求实例真的监听（或不监听）某个端口，`sleep` 两者都不做，探针恒失败，
// 于是「巡检有没有检查到它」与「探针是否可达」两件事在断言上无法区分；「Stop 链路」要求被托管进程
// 真的消费 stdin 的 `stop` 并走优雅关服，`sleep` 不读 stdin，wrapper 只能等到优雅超时后强杀，
// 于是「走的是 wrapper 控制帧还是强杀」这个规格问题在 `sleep` 夹具下永远得不到答案。
//
// 同一个测试进程只编译一次，结束后清除产物，不复用其他进程或不同 JDK 的 class。
var stubBuild struct {
	sync.Once
	dir    string
	err    error
	output []byte
}

func TestMain(m *testing.M) {
	code := m.Run()
	if stubBuild.dir != "" {
		_ = os.RemoveAll(stubBuild.dir)
	}
	os.Exit(code)
}

// javaToolchain 返回 (java, javac) 可执行文件路径；任一缺失即跳过用例。
//
// 用 exec.LookPath 而非固定路径：开发机可能只有 java（JRE）没有 javac，那时编译型夹具必须跳过，
// 不能报失败。JDK 装在 PATH 之外的机器可通过 JM_TEST_JAVA_HOME 覆盖。
func javaToolchain(t *testing.T) (string, string) {
	t.Helper()
	bin := ""
	if home := os.Getenv("JM_TEST_JAVA_HOME"); home != "" {
		bin = filepath.Join(home, "bin") + string(os.PathSeparator)
	}
	java, err := exec.LookPath(bin + "java")
	if err != nil {
		t.Skip("未找到 java，跳过真实 java 进程验收（不影响 CI）")
	}
	javac, err := exec.LookPath(bin + "javac")
	if err != nil {
		t.Skip("未找到 javac（仅有 JRE），跳过真实 java 进程验收（不影响 CI）")
	}
	return java, javac
}

func compileMCStub(t *testing.T) string {
	t.Helper()
	_, javac := javaToolchain(t)
	stubBuild.Do(func() {
		stubBuild.dir, stubBuild.err = os.MkdirTemp("", "jm-mcstub-")
		if stubBuild.err != nil {
			return
		}
		src := filepath.Join("testdata", "mcstub", "MinecraftServerStub.java")
		cmd := exec.Command(javac, "-encoding", "UTF-8", "-d", stubBuild.dir, src)
		cmd.Env = filterJavaToolOptions(os.Environ())
		stubBuild.output, stubBuild.err = cmd.CombinedOutput()
	})
	require.NoErrorf(t, stubBuild.err, "无法编译 Java 夹具：%s", stubBuild.output)
	return stubBuild.dir
}

// filterJavaToolOptions 去掉 JAVA_TOOL_OPTIONS——开发机常把它设成 -Djava.io.tmpdir=...，
// 不让宿主机的临时目录配置影响夹具编译和启动。
func filterJavaToolOptions(env []string) []string {
	const key = "JAVA_TOOL_OPTIONS="
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if strings.HasPrefix(kv, key) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// 只绑定不监听。端口一直归夹具持有，其他进程无法抢先接收探测请求。
func unavailableProbePort(t *testing.T) int {
	t.Helper()
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = syscall.Close(fd) })
	require.NoError(t, syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}))
	addr, err := syscall.Getsockname(fd)
	require.NoError(t, err)
	return addr.(*syscall.SockaddrInet4).Port
}

const (
	stubReady byte = iota + 1
	stubConsoleStop
	stubSaved
	stubNormalExit
)

// 控制连接会在发出 stop 后关闭，另用回环连接接收 JVM 事件。
func mcStubStartCommand(t *testing.T, classes, name string, metrics bool) (string, *net.TCPListener) {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	java, _ := javaToolchain(t)
	cmd := shellQuote(java) + " -cp " + shellQuote(classes) + " MinecraftServerStub --name " + shellQuote(name) +
		" --events " + strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	if metrics {
		cmd += " --metrics"
	}
	return cmd, ln
}

func awaitMCStub(t *testing.T, ln *net.TCPListener) (net.Conn, int) {
	t.Helper()
	deadline := time.Now().Add(waitJavaListen(t))
	require.NoError(t, ln.SetDeadline(deadline))
	conn, err := ln.Accept()
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.SetReadDeadline(deadline))
	var ready struct {
		Event byte
		Port  uint16
	}
	require.NoError(t, binary.Read(conn, binary.BigEndian, &ready))
	require.Equal(t, stubReady, ready.Event)
	return conn, int(ready.Port)
}
