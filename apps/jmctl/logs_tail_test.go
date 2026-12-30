package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestJmctlLogStreamRejectsJSON(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, writeJmctlManifest(root, &jmctlManifest{
		SchemaVersion: 1, DeploymentID: "test", Components: []jmctlManifestComponent{
			{Role: "worker", NodeName: "lobby", Managed: true, ProgramPath: "workers/lobby/worker"},
		},
	}))
	_, err := parseLogsArgs("worker", []string{"--dir", root, "--name", "lobby", "-f", "--json"})
	require.ErrorContains(t, err, "--json")
	require.ErrorIs(t, err, errUsage)
	for _, args := range [][]string{{"--lines", "10001"}, {"--lines=0"}, {"--lines"}} {
		_, err := parseLogsArgs("worker", args)
		require.ErrorIs(t, err, errUsage)
	}
}

func TestJmctlLogTailMasksCredentials(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.log")
	require.NoError(t, os.WriteFile(path, []byte("token=sample-value name=lobby\nAuthorization: Bearer sample-value\n"), 0o600))
	got, err := readTail(path, 2)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Contains(t, got[0], "name=lobby")
	for _, line := range got {
		require.NotContains(t, line, "sample-value")
	}
}

func TestJmctlLogTailLineBoundaries(t *testing.T) {
	long := strings.Repeat("长", 40000)
	for _, tc := range []struct {
		text  string
		count int
		want  []string
	}{
		{"", 2, []string{}},
		{"\n", 1, []string{""}},
		{"one\r\ntwo\r\nthree", 2, []string{"two", "three"}},
		{"one\n\nthree\n", 2, []string{"", "three"}},
		{"one\nlast\n", 10, []string{"one", "last"}},
		{"one\n" + long + "\nlast\n", 2, []string{long, "last"}},
	} {
		path := filepath.Join(t.TempDir(), "worker.log")
		require.NoError(t, os.WriteFile(path, []byte(tc.text), 0o600))
		got, err := readTail(path, tc.count)
		require.NoError(t, err)
		require.Equal(t, tc.want, got)
	}
}

// 模拟最后一页之前无法读取的超大日志，确保读取最近一行不扫历史。
type lastLogPage struct{ *testing.T }

func (p lastLogPage) ReadAt(buf []byte, off int64) (int, error) {
	require.GreaterOrEqual(p, off, int64(1<<40)-32768)
	copy(buf[len(buf)-5:], "\nnew\n")
	return len(buf), nil
}

func TestJmctlLogTailSkipsHistory(t *testing.T) {
	start, err := logTailStart(lastLogPage{t}, 1<<40, 1)
	require.NoError(t, err)
	require.Equal(t, int64(1<<40)-4, start)
}

func TestJmctlLogFollowRotationAndTruncation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.log")
	require.NoError(t, os.WriteFile(path, []byte("old\nlast\n"), 0o600))
	appendLog := func(text string) {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		require.NoError(t, err)
		_, err = f.WriteString(text)
		require.NoError(t, err)
		require.NoError(t, f.Close())
	}
	var c logCursor
	var got []string
	poll := func() {
		require.NoError(t, c.read(path, 1, true, func(line string) error {
			got = append(got, line)
			if len(got) == 1 {
				appendLog("during output\n")
			}
			return nil
		}))
	}
	poll()
	require.Equal(t, []string{"last"}, got)
	poll()
	poll()
	require.Equal(t, []string{"last", "during output"}, got)
	require.NoError(t, os.Rename(path, path+".1"))
	poll()
	long := strings.Repeat("z", 96*1024)
	require.NoError(t, os.WriteFile(path, []byte("old\nlast\nduring output\n"+long+"\n"), 0o600))
	poll()
	require.Equal(t, []string{"old", "last", "during output", long}, got[2:])
	require.NoError(t, os.WriteFile(path, []byte("small\n"), 0o600))
	poll()
	require.NoError(t, os.WriteFile(path, []byte("regrown larger\n"), 0o600))
	poll()
	appendLog("two")
	poll()
	appendLog(" parts\n")
	poll()
	require.Equal(t, []string{"small", "regrown larger", "two parts"}, got[6:])
}

func TestJmctlLogErrorsHaveCause(t *testing.T) {
	dir := t.TempDir()
	_, err := readTail(filepath.Join(dir, "absent"), 1)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.ErrorContains(t, err, "系统服务")
	_, err = readTail(dir, 1)
	require.ErrorContains(t, err, "普通文件")
}

func TestJmctlLogFollowCancelled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "control-plane.log")
	require.NoError(t, os.WriteFile(path, []byte("old log\n"), 0o600))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.NoError(t, followLog(ctx, path, 0))
}

func TestJmctlLogUsesComponentDataRoot(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, writeJmctlManifest(root, &jmctlManifest{
		SchemaVersion: 1, DeploymentID: "test", Components: []jmctlManifestComponent{
			{Role: "control-plane", Managed: true, ProgramPath: "cp/control-plane", DataPath: "cp/state"},
			{Role: "worker", NodeName: "lobby", Managed: true, ProgramPath: "workers/lobby/worker", DataPath: "workers/lobby/state"},
		},
	}))
	for _, tc := range []struct{ role, log string }{
		{"cp", "cp/state/var/log/control-plane.log"},
		{"worker", "workers/lobby/state/var/log/worker.log"},
	} {
		opts, err := parseLogsArgs(tc.role, []string{"--dir", root, "--lines", "3"})
		require.NoError(t, err)
		require.Equal(t, 3, opts.lines)
		require.Equal(t, filepath.Join(root, tc.log), componentLogPath(opts.componentTarget))
	}
}
