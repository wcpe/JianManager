package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shirou/gopsutil/v4/process"
	"github.com/stretchr/testify/require"
)

func TestLegacyOfflineGuard(t *testing.T) {
	root := t.TempDir()
	check, processes := legacyServiceCheck, legacyProcesses
	t.Cleanup(func() { legacyServiceCheck, legacyProcesses = check, processes })
	legacyServiceCheck = func(path string) error {
		require.Equal(t, root, path)
		return errors.New("SCM unavailable")
	}
	legacyProcesses = func() ([]*process.Process, error) { return nil, nil }
	require.ErrorContains(t, checkLegacyOffline(root), "SCM unavailable")
	legacyServiceCheck = func(string) error { return nil }
	require.NoError(t, checkLegacyOffline(root))
	legacyProcesses = func() ([]*process.Process, error) { return nil, errors.New("no process access") }
	require.ErrorContains(t, checkLegacyOffline(root), "no process access")
	require.Error(t, checkLegacyOffline("."))
}

func TestLegacyOfflineGuardProcess(t *testing.T) {
	if os.Getenv("JM_TEST_LEGACY_GUARD_CHILD") == "1" {
		fmt.Println("ready")
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}
	root := t.TempDir()
	work := t.TempDir()
	exe, err := os.Executable()
	require.NoError(t, err)
	program := filepath.Join(root, installBinaryName("jianmanager-worker"))
	// Windows 上正在执行的主测试文件不能解除硬链接，子进程使用独立临时副本。
	digest, _, err := sha256File(exe)
	require.NoError(t, err)
	require.NoError(t, stageInstallBinary(exe, program, digest))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, "-test.run=^TestLegacyOfflineGuardProcess$")
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "JM_TEST_LEGACY_GUARD_CHILD=1")
	in, err := cmd.StdinPipe()
	require.NoError(t, err)
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	defer func() { _ = in.Close(); require.NoError(t, cmd.Wait()) }()
	ready, err := bufio.NewReader(out).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "ready", strings.TrimSpace(ready))
	check, processes := legacyServiceCheck, legacyProcesses
	t.Cleanup(func() { legacyServiceCheck, legacyProcesses = check, processes })
	legacyServiceCheck = func(string) error { return nil }
	legacyProcesses = func() ([]*process.Process, error) {
		return []*process.Process{{Pid: int32(cmd.Process.Pid)}}, nil
	}
	require.ErrorContains(t, checkLegacyOffline(root), "旧目录内")
	require.ErrorContains(t, checkLegacyOffline(work), "仍使用旧部署目录")
	require.NoError(t, checkLegacyOffline(t.TempDir()))
}

func TestLegacyRootReferences(t *testing.T) {
	root := filepath.Join(t.TempDir(), "legacy with spaces")
	require.NoError(t, os.Mkdir(root, 0700))
	bin := filepath.Join(root, "current", installBinaryName("jianmanager-worker"))
	require.True(t, legacyRootReferenced(root, `"`+root+`"`))
	require.True(t, legacyRootReferenced(root, "ExecStart={ path="+bin+" ; argv[]=ignored }"))
	require.True(t, legacyRootReferenced(root, "WorkingDirectory="+root+"\n"))
	require.True(t, legacyRootReferenced(root, "JIANMANAGER_DATA_DIR="+filepath.Join(root, "data")))
	require.False(t, legacyRootReferenced(root, "WorkingDirectory="+root+"-other\n"))
	require.False(t, legacyRootReferenced(root, "WorkingDirectory="+filepath.Dir(root)))
}

func TestLegacySystemdGuard(t *testing.T) {
	root := filepath.Join(t.TempDir(), "legacy with spaces")
	program := filepath.Join(root, "current", "jianmanager-cp")
	other := "Id=other.service\nActiveState=active\nWorkingDirectory=" + root + "-other\n\n"
	unit := "Id=custom.service\nMainPID=0\nNeedDaemonReload=no\nActiveState=inactive\nUnitFileState=disabled\n"
	args := "ExecStart={ path=" + program + " ; argv[]=--token secret }\n"
	saved := discoveryCommand
	t.Cleanup(func() { discoveryCommand = saved })
	for _, tc := range []struct {
		name, result string
		user, block  bool
	}{
		{"stopped", unit + args, false, false},
		{"autostart", strings.Replace(unit, "disabled", "enabled", 1) + args, true, true},
		{"active", strings.Replace(unit, "inactive", "active", 1) + args, false, true},
		{"unknown", "Id=custom.service\n" + args, true, true},
		{"pending", strings.Replace(unit, "Reload=no", "Reload=yes", 1) + args, false, true},
		{"cwdOnly", "Id=custom.service\nWorkingDirectory=" + root, true, true},
		{"unrelated", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			discoveryCommand = func(cmd string, argv ...string) ([]byte, error) {
				require.Equal(t, "systemctl", cmd)
				require.Equal(t, tc.user, argv[0] == "--user")
				if tc.user {
					argv = argv[1:]
				}
				if argv[0] == "list-unit-files" {
					return []byte("custom.service enabled enabled\n"), nil
				}
				require.Equal(t, "show", argv[0])
				require.Contains(t, argv, "custom.service")
				require.Contains(t, argv, "*.service")
				return []byte(other + tc.result), nil
			}
			err := checkLegacySystemd(root, tc.user)
			if tc.block {
				require.ErrorContains(t, err, "custom.service")
				require.NotContains(t, err.Error(), "secret")
			} else {
				require.NoError(t, err)
			}
		})
	}
	discoveryCommand = func(string, ...string) ([]byte, error) { return nil, errors.New("inaccessible") }
	require.ErrorContains(t, checkLegacySystemd(root, false), "inaccessible")
}

func TestLegacySystemdUsesActualEnableState(t *testing.T) {
	saved := discoveryCommand
	t.Cleanup(func() { discoveryCommand = saved })
	for _, tc := range []struct {
		name, listing string
		want          []string
	}{
		{"empty", "", nil},
		{"no enabled units", "old.service disabled enabled\nhelper.service static -\n", nil},
		{"enabled and runtime", "custom.service enabled disabled\nother.service enabled-runtime -\ntemplate@.service enabled enabled\nmasked.service masked enabled\n", []string{"custom.service", "other.service"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checked := false
			discoveryCommand = func(cmd string, argv ...string) ([]byte, error) {
				require.Equal(t, "systemctl", cmd)
				require.Equal(t, "--user", argv[0])
				if argv[1] == "list-unit-files" {
					// systemd 257 在状态过滤结果为空时会无输出退出 1。
					for _, arg := range argv {
						if strings.HasPrefix(arg, "--state") {
							return nil, errors.New("exit status 1")
						}
					}
					return []byte(tc.listing), nil
				}
				require.Equal(t, "show", argv[1])
				require.Equal(t, append([]string{"*.service"}, tc.want...), argv[len(argv)-1-len(tc.want):])
				require.NotContains(t, argv, "old.service")
				require.NotContains(t, argv, "masked.service")
				require.NotContains(t, argv, "template@.service")
				checked = true
				return nil, nil
			}
			require.NoError(t, checkLegacySystemd(t.TempDir(), true))
			require.True(t, checked)
		})
	}
	for _, failing := range []string{"list-unit-files", "show"} {
		discoveryCommand = func(_ string, argv ...string) ([]byte, error) {
			if argv[0] == failing {
				return nil, errors.New("exit status 1")
			}
			return nil, nil
		}
		require.ErrorContains(t, checkLegacySystemd(t.TempDir(), false), "exit status 1")
	}
}

func TestLegacyOfflineInstances(t *testing.T) {
	data := t.TempDir()
	require.NoError(t, checkLegacyInstances(data))
	servers := filepath.Join(data, "var", "servers")
	require.NoError(t, os.MkdirAll(servers, 0700))
	pid := strconv.Itoa(os.Getpid())
	for _, tc := range []struct {
		name, file, content string
		block               bool
	}{
		{"legacy", "one.pid", pid, true},
		{"wrapper", "two.pid", `{"wrapper_pid":` + pid + `}`, true},
		{"game", "three.pid", `{"wrapper_pid":2147483647,"java_pid":` + pid + `}`, true},
		{"adopted", "four.adopted", `{"pid":` + pid + `,"cmdline":"secret"}`, true},
		{"direct", "instances.json", `{"instances":[{"state":"STOPPED","pid":` + pid + `}]}`, true},
		{"docker", "instances.json", `{"instances":[{"state":"RUNNING","processType":"docker"}]}`, true},
		{"stopped", "instances.json", `{"instances":[{"state":"STOPPED"},{"state":"CRASHED"}]}`, false},
		{"corrupt", "five.pid", "secret", true},
		{"corruptIndex", "instances.json", "secret", true},
		{"emptyIndex", "instances.json", "{}", true},
		{"unknownPID", "six.pid", "0", true},
		{"receipt", "seven.pid.exited", pid, false},
		{"stale", "eight.pid", "2147483647", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(servers, tc.file)
			require.NoError(t, os.WriteFile(path, []byte(tc.content), 0600))
			t.Cleanup(func() { require.NoError(t, os.Remove(path)) })
			err := checkLegacyInstances(data)
			if tc.block {
				require.Error(t, err)
				require.NotContains(t, err.Error(), "secret")
			} else {
				require.NoError(t, err)
			}
			require.FileExists(t, path)
		})
	}
}
