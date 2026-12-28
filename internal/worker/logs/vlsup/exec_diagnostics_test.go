package vlsup

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// 子进程参数和模拟诊断输出使用同一段测试数据，避免两个输入随用例演进而脱节。
const diagnosticFixture = "constructed-split-secret-173"

// 辅助进程只处理本测试的构造输出，不调用shell、不接触真实日志。
func TestExecDiagnosticHelper(t *testing.T) {
	mode := os.Getenv("JM_VL_DIAGNOSTIC_HELPER")
	if mode == "" {
		return
	}
	secret := diagnosticFixture
	switch mode {
	case "reject":
		fmt.Fprintln(os.Stderr, "flag provided but not defined: constructed.invalid; password="+secret)
		os.Exit(2)
	case "nonzero":
		fmt.Fprintln(os.Stderr, "constructed disk failure")
		os.Exit(7)
	case "short":
		link := notifyParent()
		_ = link.SetReadDeadline(time.Now().Add(30 * time.Second))
		_, _ = link.Read(make([]byte, 1))
		_ = link.Close()
		os.Exit(7)
	case "normal":
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, os.Interrupt)
		_ = notifyParent().Close()
		<-ch
		os.Exit(0)
	case "storm":
		var wg sync.WaitGroup
		for _, f := range []*os.File{os.Stdout, os.Stderr} {
			wg.Add(1)
			go func(f *os.File) {
				defer wg.Done()
				fmt.Fprintln(f, strings.Repeat("x", 1<<20)+secret)
				for i := 0; i < 10000; i++ {
					fmt.Fprintln(f, "storm", secret)
				}
			}(f)
		}
		wg.Wait()
		os.Exit(9)
	}
	os.Exit(8)
}

func startDiagnosticHelper(t *testing.T, mode string, sink Sink) ExecHandle {
	t.Helper()
	env := []string{"JM_VL_DIAGNOSTIC_HELPER=" + mode}
	var gate *net.TCPListener
	if mode == "normal" {
		var err error
		gate, err = childGate()
		require.NoError(t, err)
		defer gate.Close()
		env = append(env, gateEnv(gate))
	}
	p, err := (RealFactory{Env: env, DiagnosticSink: sink}).Start(context.Background(), os.Args[0], []string{"-test.run=^TestExecDiagnosticHelper$", "--", "-httpAuth.password=" + diagnosticFixture})
	if err != nil {
		t.Fatal(err)
	}
	h := p.(ExecHandle)
	t.Cleanup(func() { _ = h.Stop(100 * time.Millisecond) })
	if gate != nil {
		link, err := waitForChild(gate, p)
		require.NoError(t, err)
		_ = link.Close()
	}
	return h
}

func awaitDiagnosticExit(t *testing.T, h ExecHandle) ProcessSnapshot {
	t.Helper()
	p := h.(*realProcess)
	select {
	case <-p.done:
	case <-time.After(15 * time.Second):
		t.Fatal("单Wait未结束")
	}
	select {
	case <-p.diagnostics.reported:
	case <-time.After(15 * time.Second):
		t.Fatal("诊断落点未完成")
	}
	return h.Snapshot()
}

func TestExecHandleRecordsActualExitAndBoundedRedactedDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		mode string
		code int
		root string
	}{{"reject", 2, "stderr: flag provided but not defined: constructed.invalid; password=[REDACTED]"}, {"nonzero", 7, "stderr: constructed disk failure"}, {"storm", 9, ""}} {
		t.Run(tc.mode, func(t *testing.T) {
			sink := &RecordingSink{}
			h := startDiagnosticHelper(t, tc.mode, sink)
			v := awaitDiagnosticExit(t, h)
			if !v.ExitCodeKnown || v.ExitCode != tc.code || v.StartedAt.IsZero() || v.ExitedAt.IsZero() || v.ExitedAt.Before(v.StartedAt) {
				t.Fatalf("真实退出证据错误: %+v", v)
			}
			before := v.ExitedAt
			if !h.Snapshot().ExitedAt.Equal(before) {
				t.Fatal("读取时间不能替代实际退出时间")
			}
			records := sink.Snapshot()
			require.NotEmpty(t, records)
			if tc.mode == "storm" {
				valid := map[string]bool{
					"exit: 进程退出 code=9":        true,
					"stdout: storm [REDACTED]": true, "stderr: storm [REDACTED]": true,
					"stdout: " + diagnosticHiddenLine: true, "stderr: " + diagnosticHiddenLine: true,
				}
				for _, line := range v.Diagnostics {
					require.True(t, valid[line])
				}
				for _, row := range records {
					require.True(t, valid[row.Err.Error()])
				}
			} else {
				expected := []string{tc.root, fmt.Sprintf("exit: 进程退出 code=%d", tc.code)}
				require.Equal(t, expected, v.Diagnostics)
				require.Len(t, records, len(expected))
				for i, record := range records {
					require.EqualError(t, record.Err, expected[i])
				}
			}
			if len(v.Diagnostics) > DiagnosticMaxLines {
				t.Fatal("环形缓冲超限")
			}
			for _, line := range v.Diagnostics {
				if len(line) > DiagnosticMaxLineBytes+16 {
					t.Fatal("脱敏后单行超限")
				}
			}
			if tc.mode == "storm" && (v.DroppedLines == 0 || v.TruncatedLines == 0) {
				t.Fatalf("风暴必须明确记录限流和截断: %+v", v)
			}
		})
	}
}

func TestExecHandleNormalStopIsSingleWaitAndExitZero(t *testing.T) {
	h := startDiagnosticHelper(t, "normal", &RecordingSink{})
	grace := time.Second
	if raceEnabled {
		grace = 5 * time.Second
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := h.Stop(grace); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	v := awaitDiagnosticExit(t, h)
	if !v.Stopped || !v.Exited || !v.ExitCodeKnown {
		t.Fatalf("正常停止错误: %+v", v)
	}
	if runtime.GOOS != "windows" && v.ExitCode != 0 {
		t.Fatalf("POSIX 正常停止应为退出码 0: %+v", v)
	}
}

func TestDiagnosticWriterRedactsSecretsAcrossWritesAndTruncation(t *testing.T) {
	sink := &RecordingSink{}
	d := newProcessDiagnostics("hot", sink, []string{"alpha-secret-omega"})
	w := &diagnosticWriter{d: d, stream: "stderr"}
	for _, part := range []string{"prefix alpha-", "secret-", "omega suffix\n", strings.Repeat("x", DiagnosticMaxLineBytes-5), "alpha-secret-omega\n"} {
		_, _ = w.Write([]byte(part))
	}
	w.flush()
	d.close()
	<-d.reported
	lines, _, truncated := d.snapshot()
	require.Equal(t, []string{"stderr: prefix [REDACTED] suffix", "stderr: " + diagnosticHiddenLine}, lines)
	require.EqualValues(t, 1, truncated)
	if len(w.pending) != 0 {
		t.Fatal("完整行后不能残留无界缓冲")
	}
}

type shortLifeFactory struct {
	count   int
	last    ExecHandle
	release net.Conn
}

func (f *shortLifeFactory) Start(ctx context.Context, _ string, args []string) (Process, error) {
	gate, err := childGate()
	if err != nil {
		return nil, err
	}
	defer gate.Close()
	p, err := (RealFactory{Env: []string{"JM_VL_DIAGNOSTIC_HELPER=short", gateEnv(gate)}, DiagnosticSink: &RecordingSink{}}).Start(ctx, os.Args[0], append([]string{"-test.run=^TestExecDiagnosticHelper$", "--"}, args...))
	if err == nil {
		f.count++
		f.last = p.(ExecHandle)
		f.release, err = waitForChild(gate, p)
	}
	return p, err
}

func TestGuardianRealShortLifeDoesNotRestartAtDelayedFirstObservation(t *testing.T) {
	f := &shortLifeFactory{}
	s := newTestSupervisor(t, f, &RecordingSink{}, false)
	if err := s.Start(context.Background(), NamespaceHot); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.StopAll(context.Background()) })
	require.NoError(t, f.release.Close())
	v := awaitDiagnosticExit(t, f.last)
	clock := newFakeClock()
	clock.Advance(31 * time.Second)
	s.checkOnce(context.Background(), guardianTestOptions(clock))
	if f.count != 1 {
		t.Fatal("真实短命进程在死后31s首次观察时不能重启")
	}
	if v.ExitedAt.Sub(v.StartedAt) >= 30*time.Second {
		t.Fatal("夹具实际活过了稳定窗，反例无效")
	}
	t.Logf("真实短命进程 started=%s exited=%s actual_alive=%s delayed_guard=31s starts=%d", v.StartedAt.Format(time.RFC3339Nano), v.ExitedAt.Format(time.RFC3339Nano), v.ExitedAt.Sub(v.StartedAt), f.count)
}

type secretStopProcess struct{ Process }

func (p secretStopProcess) Stop(time.Duration) error {
	return errors.New("constructed stop failure auth=local-only")
}

func TestRuntimeRegressionStopAndHealthErrorsAreRedacted(t *testing.T) {
	for _, mode := range []string{"stop", "health"} {
		t.Run(mode, func(t *testing.T) {
			sink := &RecordingSink{}
			s := newTestSupervisor(t, &fakeFactory{}, sink, false)
			if err := s.Start(context.Background(), NamespaceHot); err != nil {
				t.Fatal(err)
			}
			var err error
			if mode == "stop" {
				s.mu.Lock()
				s.instances[NamespaceHot].proc = secretStopProcess{s.instances[NamespaceHot].proc}
				s.mu.Unlock()
				err = s.Stop(context.Background(), NamespaceHot)
			} else {
				s.newClient = func(string, string, string) (*Client, error) {
					return nil, errors.New("constructed client failure auth=local-only")
				}
				err = s.Health(context.Background(), NamespaceHot)
			}
			if err == nil {
				t.Fatal("构造错误必须返回")
			}
			status, _ := s.Status(NamespaceHot)
			if mode == "stop" {
				const cause = "constructed stop failure auth=[REDACTED]"
				require.Equal(t, cause, status.LastError)
				require.EqualError(t, err, "vlsup: stop hot: "+cause)
				records := sink.Snapshot()
				require.Len(t, records, 1)
				require.EqualError(t, records[0].Err, err.Error())
			} else {
				require.EqualError(t, err, "constructed client failure auth=[REDACTED]")
				require.Empty(t, status.LastError)
				require.Empty(t, sink.Snapshot())
			}
		})
	}
}

type rejectingSecretFactory struct{}

func (rejectingSecretFactory) Start(ctx context.Context, _ string, args []string) (Process, error) {
	return (RealFactory{Env: []string{"JM_VL_DIAGNOSTIC_HELPER=reject"}, DiagnosticSink: &RecordingSink{}}).Start(ctx, os.Args[0], append([]string{"-test.run=^TestExecDiagnosticHelper$", "--"}, args...))
}

func TestSupervisorNeverLeaksProcessSecretToStatusOrReturnedError(t *testing.T) {
	bin, sha := writeFakeBinary(t)
	sink := &RecordingSink{}
	s, err := New(Options{BinaryPath: bin, AssetSHA256: sha, DataRoot: t.TempDir(), AuthUsername: "jm", AuthPassword: "constructed-split-secret-173", Factory: rejectingSecretFactory{}, Sink: sink})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Start(context.Background(), NamespaceHot)
	if err == nil {
		t.Fatal("错误参数进程必须拒绝启动")
	}
	st, _ := s.Status(NamespaceHot)
	expected := fmt.Sprintf("vlsup: %s exited immediately after start; exit_code=2; diagnostic=stderr: flag provided but not defined: constructed.invalid; password=[REDACTED] | exit: 进程退出 code=2", NamespaceHot)
	require.EqualError(t, err, expected)
	require.Equal(t, expected, st.LastError)
	for _, r := range sink.Snapshot() {
		require.EqualError(t, r.Err, expected)
	}
	if !st.ExitCodeKnown || st.ExitCode != 2 || st.ExitedAt.IsZero() {
		t.Fatalf("失败状态必须保留真实退出证据: %+v", st)
	}
}
