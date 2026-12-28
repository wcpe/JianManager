package vlsup

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wcpe/JianManager/internal/platform/logasset"
)

// 参数拒绝必须来自真正批准引擎，而不是只用夹具打印同形错误。
func TestApprovedVLRuntimeRejectedFlagRetainsCauseAndExitCode(t *testing.T) {
	bin := os.Getenv("JM_VL_BIN")
	if bin == "" {
		t.Skip("本地批准二进制未指定")
	}
	bin, err := filepath.Abs(bin)
	if err != nil {
		t.Fatal(err)
	}
	if err = VerifyAsset(bin, logasset.LinuxExecutableSHA256); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	sink := &RecordingSink{}
	p, err := (RealFactory{DiagnosticSink: sink}).Start(ctx, bin, []string{"-constructed.invalid.flag=1", "-httpAuth.username=constructed", "-httpAuth.password=constructed-cli-reject-secret"})
	if err != nil {
		t.Fatal(err)
	}
	h := p.(ExecHandle)
	t.Cleanup(func() { _ = h.Stop(time.Second) })
	v := awaitDiagnosticExit(t, h)
	// 引擎不同版本可本地化错误文案；稳定协议是参数拒绝退出码与诊断投递。
	if !v.ExitCodeKnown || v.ExitCode != 2 || len(v.Diagnostics) == 0 || len(sink.Snapshot()) == 0 {
		t.Fatalf("批准引擎未按参数拒绝协议退出，退出码 %d，诊断行数 %d", v.ExitCode, len(v.Diagnostics))
	}
	t.Logf("approved=%s exit=%d diagnostic_count=%d", logasset.LinuxExecutableSHA256, v.ExitCode, len(v.Diagnostics))
}
