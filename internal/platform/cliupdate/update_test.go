package cliupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func hash(data string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(data))) }

func testInstall(t *testing.T) (installation, options) {
	t.Helper()
	t.Setenv("JIANMANAGER_CLI_SOURCE", "")
	dir := filepath.Join(t.TempDir(), "命令 行")
	require.NoError(t, os.Mkdir(dir, 0700))
	name := "jm"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(exe, []byte("old"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".jm.install"), []byte("1.2.3 "+hash("old")+"\n"), 0600))
	inst, err := identify("jm", "1.2.3", exe, false)
	require.NoError(t, err)
	opts := options{source: t.TempDir(), version: "1.2.4"}
	require.NoError(t, os.WriteFile(filepath.Join(opts.source, inst.asset), []byte("new"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(opts.source, "checksums.txt"), []byte(hash("new")+"  "+inst.asset+"\n"), 0600))
	return inst, opts
}

func TestStandaloneUpdatePreflight(t *testing.T) {
	inst, opts := testInstall(t)
	opts.check = true
	result, err := inst.run(t.Context(), opts)
	require.NoError(t, err)
	require.True(t, result.Available)
	require.False(t, result.Changed)
	require.NoDirExists(t, inst.lock)
	opts.check = false
	_, err = inst.run(t.Context(), opts)
	require.ErrorContains(t, err, "程序")
	require.NoDirExists(t, inst.lock)
	require.NoError(t, os.WriteFile(filepath.Join(opts.source, inst.asset), []byte("changed"), 0755))
	_, err = inst.run(t.Context(), opts)
	require.ErrorContains(t, err, "摘要")
	require.NoDirExists(t, inst.lock)
	opts.version = "1.2.2"
	_, err = inst.run(t.Context(), opts)
	require.ErrorContains(t, err, "降级")
	opts.version = "1.2.3"
	_, err = inst.run(t.Context(), opts)
	require.ErrorContains(t, err, "同版")
	require.NoError(t, os.WriteFile(filepath.Join(opts.source, "checksums.txt"), []byte(hash("old")+"  "+inst.asset+"\n"), 0600))
	result, err = inst.run(t.Context(), opts)
	require.NoError(t, err)
	require.False(t, result.Available || result.Changed)
	require.NoDirExists(t, inst.lock)
	require.NoError(t, inst.verify())
}

func TestOfflineCheckRequiresArtifact(t *testing.T) {
	inst, opts := testInstall(t)
	require.NoError(t, os.Remove(filepath.Join(opts.source, inst.asset)))
	opts.check = true
	_, err := inst.run(t.Context(), opts)
	require.ErrorContains(t, err, "待更新制品")
}

func TestCleanupOwnedBackups(t *testing.T) {
	inst, _ := testInstall(t)
	old := inst.exe + "." + inst.current.digest + ".old"
	require.NoError(t, os.WriteFile(old, []byte("old"), 0755))
	_, err := identify("jm", "1.2.3", inst.exe, false)
	require.NoError(t, err)
	require.NoFileExists(t, old)
}

func TestStandaloneEntryGuards(t *testing.T) {
	for _, test := range []string{"npm", "managed", "full", "wrong-name", "receipt", "missing", "binary", "busy", "development"} {
		t.Run(test, func(t *testing.T) {
			inst, _ := testInstall(t)
			exe, version := inst.exe, "1.2.3"
			switch test {
			case "npm":
				t.Setenv("JIANMANAGER_CLI_SOURCE", "npm")
			case "managed":
				require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(filepath.Dir(exe)), "install.json"), nil, 0600))
			case "wrong-name":
				exe = filepath.Join(filepath.Dir(exe), "foreign")
			case "receipt":
				require.NoError(t, os.WriteFile(inst.receipt, []byte("1.2.3 "+hash("old")+"\nextra"), 0600))
			case "missing":
				require.NoError(t, os.Remove(inst.receipt))
			case "binary":
				require.NoError(t, os.WriteFile(exe, []byte("drift"), 0755))
			case "busy":
				require.NoError(t, os.Mkdir(inst.lock, 0700))
			case "development":
				version = "0.0.0-dev"
			}
			_, err := identify("jm", version, exe, test == "full")
			require.Error(t, err)
		})
	}
}

func TestStandaloneVersionAndChecksum(t *testing.T) {
	for _, v := range []string{"", "1.2", "01.2.3", "2.0.0-alpha", "v1.1.1", "1.2.0+meta", "../2.3.4", "1.2.3\n"} {
		require.False(t, validVersion(v))
	}
	require.Positive(t, compareVersions("1.10.0", "1.9.99"))
	require.Negative(t, compareVersions("1.11.8", "2.0.0"))
	asset := "jm-linux-amd64"
	line := hash("ok") + "  " + asset + "\n"
	for _, s := range []string{"", "bad  " + asset, line + line, strings.TrimSpace(line) + ".bad", line + "bad  " + asset + "\n"} {
		_, err := checksum([]byte(s), asset)
		require.Error(t, err)
	}
	got, err := checksum([]byte(hash("ignored")+"  worker-linux-amd64\n"+line), asset)
	require.NoError(t, err)
	require.Equal(t, hash("ok"), got)
	for _, args := range [][]string{{"--source", t.TempDir()}, {"--version", "v1.2.3-alpha"}, {"--base-url", "example.com"}, {"--version", "1.2.3", "--version", "1.2.4"}, {"--source", "", "--version", "1.2.3"}} {
		_, err := parseOptions(args)
		require.Error(t, err)
	}
}

func TestStandaloneImageIdentity(t *testing.T) {
	info := &buildinfo.BuildInfo{Path: "github.com/wcpe/JianManager/apps/jm", Main: debug.Module{Path: "github.com/wcpe/JianManager"}, Settings: []debug.BuildSetting{{Key: "GOOS", Value: runtime.GOOS}, {Key: "GOARCH", Value: runtime.GOARCH}}}
	require.True(t, matchesBuild(info, "jm"))
	info.Settings = append(info.Settings, debug.BuildSetting{Key: "-tags", Value: "jmctl_full"})
	require.False(t, matchesBuild(info, "jm"))
	info.Settings = info.Settings[:2]
	require.False(t, matchesBuild(info, "jmctl"))
	info.Settings[1].Value = "wrong"
	require.False(t, matchesBuild(info, "jm"))
}

// 以测试程序模拟制品的 --version 回执。测试中禁止透传调用者的登录环境。
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "--distribution-id" {
		fmt.Println("jm")
		os.Exit(0)
	}
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		if os.Getenv("JM_TOKEN") != "" || os.Getenv("JM_URL") != "" {
			os.Exit(2)
		}
		fmt.Println("1.2.4")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestStandaloneVersionProbe(t *testing.T) {
	t.Setenv("JM_TOKEN", "fake")
	t.Setenv("JM_URL", "https://panel.example.com")
	exe, err := os.Executable()
	require.NoError(t, err)
	require.NoError(t, probeProgram(t.Context(), exe, "jm", "1.2.4"))
	require.ErrorContains(t, probeProgram(t.Context(), exe, "jmctl", "1.2.4"), "类型")
	require.ErrorContains(t, probeProgram(t.Context(), exe, "jm", "9.0.0"), "版本")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.Error(t, probeProgram(ctx, exe, "jm", "1.2.4"))
	var buf versionOutput
	_, err = buf.Write(make([]byte, 1024))
	require.Error(t, err)
}

func TestDistributionIdentity(t *testing.T) {
	for _, tc := range []struct {
		tool string
		full bool
		want string
	}{{"jm", false, "jm"}, {"jmctl", false, "jmctl"}, {"jmctl", true, "jmctl-full"}} {
		var out bytes.Buffer
		require.False(t, PrintDistributionID([]string{"--distribution-id", "extra"}, tc.tool, tc.full, &out))
		require.False(t, PrintDistributionID([]string{"api", "--distribution-id"}, tc.tool, tc.full, &out))
		require.Empty(t, out.String())
		require.True(t, PrintDistributionID([]string{"--distribution-id"}, tc.tool, tc.full, &out))
		require.Equal(t, tc.want+"\n", out.String())
	}
}

func TestStandaloneLockAndDrift(t *testing.T) {
	inst, o := testInstall(t)
	require.NoError(t, os.Mkdir(inst.lock, 0700))
	_, err := inst.run(t.Context(), o)
	require.ErrorContains(t, err, "锁")
	require.DirExists(t, inst.lock)
	old := inst.exe + "." + inst.current.digest + ".old"
	require.NoError(t, os.WriteFile(old, []byte("other"), 0600))
	staged := filepath.Join(inst.lock, "test")
	require.NoError(t, os.WriteFile(staged, []byte("new"), 0755))
	err = inst.publish(staged, receipt{"1.2.4", hash("new")}, os.Rename)
	require.Error(t, err)
	require.NoError(t, verifyDigest(old, hash("other")))
	require.NoError(t, inst.verify())
}

func TestStandaloneReplaceRollback(t *testing.T) {
	for _, fail := range []bool{false, true} {
		inst, _ := testInstall(t)
		require.NoError(t, os.Mkdir(inst.lock, 0700))
		staged := filepath.Join(inst.lock, "next")
		require.NoError(t, os.WriteFile(staged, []byte("new"), 0755))
		release := receipt{"1.2.4", hash("new")}
		commit := os.Rename
		if fail {
			commit = func(string, string) error { return errors.New("injected") }
		}
		err := inst.publish(staged, release, commit)
		want := "1.2.4"
		if fail {
			require.ErrorContains(t, err, "injected")
			want = "1.2.3"
		} else {
			require.NoError(t, err)
		}
		inst.current, err = readReceipt(inst.receipt)
		require.NoError(t, err)
		require.Equal(t, want, inst.current.version)
		require.NoError(t, inst.verify())
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (fn roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }
func TestLatestPinsStableRelease(t *testing.T) {
	inst, opts := testInstall(t)
	opts = options{check: true}
	var paths []string
	inst.client = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.URL.String())
		require.Empty(t, r.Header.Get("Authorization"))
		body := "{\"tag_name\":\"v1.3.0\"}"
		if strings.Contains(r.URL.Path, "checksums.txt") {
			body = hash("new") + "  " + inst.asset + "\n"
		} else if len(paths) > 1 {
			body = "new"
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	_, err := inst.run(context.Background(), opts)
	require.NoError(t, err)
	require.Equal(t, []string{"https://api.github.com/repos/wcpe/JianManager/releases/latest", "https://github.com/wcpe/JianManager/releases/download/v1.3.0/checksums.txt", "https://github.com/wcpe/JianManager/releases/download/v1.3.0/" + inst.asset}, paths)
}

func TestStandaloneRefusalJSON(t *testing.T) {
	t.Setenv("JIANMANAGER_CLI_SOURCE", "npm")
	var out, stderr bytes.Buffer
	code := Command(t.Context(), "jm", "1.2.3", false, []string{"--check", "--json"}, &out, &stderr)
	require.NotZero(t, code)
	require.True(t, json.Valid(out.Bytes()))
	require.Contains(t, out.String(), "@wcpe/jm")
	require.Empty(t, stderr.String())
	t.Setenv("JIANMANAGER_CLI_SOURCE", "container")
	out.Reset()
	require.Equal(t, 4, Command(t.Context(), "jm", "1.2.3", false, []string{"--check", "--json"}, &out, &stderr))
	require.Contains(t, out.String(), "容器")
	for _, args := range [][]string{{"-o", "json", "--check"}, {"--check", "--output=json"}} {
		out.Reset()
		require.Equal(t, 4, Command(t.Context(), "jm", "1.2.3", false, args, &out, &stderr))
		require.True(t, json.Valid(out.Bytes()))
	}
}
