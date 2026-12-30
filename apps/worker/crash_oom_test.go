package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/worker/crashreport"
	"github.com/wcpe/JianManager/internal/worker/daemon"
	"github.com/wcpe/JianManager/internal/worker/process"
)

func TestCrashTailPreservesKernelEvidence(t *testing.T) {
	record := daemon.OOMRecord{After: daemon.MemoryBaseline{OOM: 1, Kills: 2}, PeakBytes: 8 << 20}
	info := process.CrashInfo{OOMKilled: true, OOMDetail: record.Detail()}
	require.Equal(t, "killed", crashSignal(info))
	for _, buf := range [][]byte{nil, bytes.Repeat([]byte("hello\n"), 400), bytes.Repeat([]byte("x"), 70000)} {
		got := crashTail(buf, info)
		require.True(t, strings.HasSuffix(got, info.OOMDetail))
		require.LessOrEqual(t, len(got), crashreport.DefaultTailBytes)
		require.LessOrEqual(t, strings.Count(got, "\n")+1, crashreport.DefaultTailLines)
	}
	require.Equal(t, "plain", crashTail([]byte("plain"), process.CrashInfo{}))
}
