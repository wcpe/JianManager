package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func installAdminPanel(t *testing.T) componentTarget {
	t.Helper()
	req := installTestRequest(t)
	req.Mode = InstallCP
	req.Options.HTTPPort = 18080
	req.Options.GRPCPort = 19100
	_, err := InstallFromSource(req)
	require.NoError(t, err)
	target, err := (targetSelection{root: req.Destination}).resolve("control-plane")
	require.NoError(t, err)
	return target
}

func TestPanelInfoOnlyPrintsLocalFields(t *testing.T) {
	target := installAdminPanel(t)
	cfg := componentConfigPath(target)
	data := append(readInstalledFile(t, cfg), []byte("\njwt:\n  secret: test-secret\nproxy:\n  url: https://example.test/test-secret\n")...)
	require.NoError(t, os.WriteFile(cfg, data, 0600))
	file, err := os.CreateTemp(t.TempDir(), "info")
	require.NoError(t, err)
	defer file.Close()
	old := os.Stdout
	os.Stdout = file
	defer func() { os.Stdout = old }()
	require.NoError(t, runPanelAdmin("info", []string{"--dir", target.Root, "--json"}))
	_, err = file.Seek(0, io.SeekStart)
	require.NoError(t, err)
	raw, err := io.ReadAll(file)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "test-secret")
	require.NotContains(t, string(raw), "jianmanager.db")
	var out struct {
		Operation, Target string
		Result            struct {
			URL, Version, DataDir, ConfigPath, LogPath string
			HTTPPort, GRPCPort                         int
		}
	}
	require.NoError(t, json.Unmarshal(raw, &out))
	require.Equal(t, "info", out.Operation)
	require.Equal(t, target.Component.ServiceName, out.Target)
	require.Equal(t, "http://127.0.0.1:18080", out.Result.URL)
	require.Equal(t, target.Component.Version, out.Result.Version)
	require.Equal(t, 18080, out.Result.HTTPPort)
	require.Equal(t, 19100, out.Result.GRPCPort)
	require.Equal(t, componentDataRoot(target), out.Result.DataDir)
	require.Equal(t, cfg, out.Result.ConfigPath)
	require.Equal(t, componentLogPath(target), out.Result.LogPath)

	require.NoError(t, os.WriteFile(cfg, bytes.ReplaceAll(data, []byte("127.0.0.1"), []byte("user:test-secret@example.com")), 0600))
	err = runPanelAdmin("info", []string{"--dir", target.Root})
	require.Error(t, err)
	require.NotContains(t, err.Error(), "test-secret")
}

func TestPanelAccountRejectsUnsafeArguments(t *testing.T) {
	for _, args := range [][]string{
		{"--password-stdin"}, {"--user", "a", "-u", "b", "--password-stdin"},
		{"--user", "a", "--json"}, {"--user", "a\nb", "--password-stdin"},
		{"-u", "a", "--password=test-secret"}, {"-u", "a", "-p", "test-secret"},
		{"-u", "a", "test-secret"}, {"--name", "worker", "-u", "a", "--password-stdin"},
	} {
		_, err := parsePanelAdmin("reset-password", args)
		require.ErrorIs(t, err, errUsage)
		require.NotContains(t, err.Error(), "test-secret")
	}
	for _, action := range []string{"info", "users"} {
		_, err := parsePanelAdmin(action, []string{"--password-stdin"})
		require.ErrorIs(t, err, errUsage)
	}
	in, err := os.Open(os.DevNull)
	require.NoError(t, err)
	defer in.Close()
	old := os.Stdin
	os.Stdin = in
	defer func() { os.Stdin = old }()
	for _, arg := range []string{"--user", "-u"} {
		opts, err := parsePanelAdmin("reset-password", []string{arg, "account", "--password-stdin", "--json"})
		require.NoError(t, err)
		require.Equal(t, "account", opts.user)
		require.True(t, opts.json && opts.stdin)
	}
}

func TestPanelAccountExactName(t *testing.T) {
	in, err := os.Open(os.DevNull)
	require.NoError(t, err)
	defer in.Close()
	old := os.Stdin
	os.Stdin = in
	defer func() { os.Stdin = old }()
	target := installAdminPanel(t)
	for _, user := range []string{"alice", " alice", "alice ", "　用户　"} {
		opts, err := parsePanelAdmin("reset-password", []string{"--user", user, "-u", user, "--password-stdin"})
		require.NoError(t, err)
		require.Equal(t, user, opts.user)
		cmd, err := panelAccountCommand(t.Context(), target, opts.user, nil)
		require.NoError(t, err)
		require.Equal(t, user, cmd.Args[len(cmd.Args)-2])
	}
	for _, args := range [][]string{
		{"--user", "  "}, {"--user", "--json"}, {"-u", "alice", "--user", " alice"}, {"--user", "alice\t"},
	} {
		_, err = parsePanelAdmin("reset-password", append(args, "--password-stdin"))
		require.ErrorIs(t, err, errUsage)
	}
}

func TestTUIResetPasswordExactName(t *testing.T) {
	root := t.TempDir()
	user := " alice "
	ui, out, calls := scriptedTUI([]string{"17", user, "y", "unread"})
	ui.component(jmctlDeploymentCandidate{Root: root}, jmctlDiscoveredComponent{Role: "control-plane"})
	require.Equal(t, [][]string{{"cp", "reset-password", "--dir", root, "--user", user}}, *calls)
	require.Contains(t, out.String(), `" alice "`)
	unread, err := io.ReadAll(ui.in)
	require.NoError(t, err)
	require.Equal(t, "unread\r\n", string(unread))
}

func TestPanelAccountRequiresTwoHiddenEntries(t *testing.T) {
	for _, tc := range []struct {
		second     string
		cancel, ok bool
	}{
		{"different", false, false}, {"test-secret", true, false}, {"test-secret", false, true},
	} {
		first := []byte("test-secret")
		second := []byte(tc.second)
		n := 0
		password, err := confirmPanelPassword(func(int) ([]byte, error) {
			n++
			if n == 1 {
				return first, nil
			}
			if tc.cancel {
				return second, errors.New("test-secret")
			}
			return second, nil
		})
		require.Equal(t, 2, n)
		require.Equal(t, make([]byte, len(second)), second)
		if tc.ok {
			require.NoError(t, err)
			require.Equal(t, []byte("test-secret"), password)
		} else {
			require.Error(t, err)
			require.NotContains(t, err.Error(), "test-secret")
			require.Empty(t, password)
			require.Equal(t, make([]byte, len(first)), first)
		}
	}
}

func TestPanelAccountCommandDoesNotInheritCredentials(t *testing.T) {
	target := installAdminPanel(t)
	t.Setenv("JIANMANAGER_JWT_SECRET", "test-secret")
	t.Setenv("JIANMANAGER_DATABASE_DSN", "test-secret")
	t.Setenv("JIANMANAGER_DATA_DIR", "test-secret")
	password := []byte("test-password")
	cmd, err := panelAccountCommand(t.Context(), target, "recover", password)
	require.NoError(t, err)
	program := filepath.Join(target.Root, target.Component.ProgramPath)
	require.Equal(t, program, cmd.Path)
	require.Equal(t, []string{program, "reset-password", "-c", componentConfigPath(target), "--json", "-u", "recover", "--password-stdin"}, cmd.Args)
	require.Equal(t, filepath.Join(target.Root, "cp"), cmd.Dir)
	require.Contains(t, cmd.Env, "JIANMANAGER_DATA_DIR="+componentDataRoot(target))
	require.Contains(t, cmd.Env, "JIANMANAGER_JMCTL_WORKDIR="+cmd.Dir)
	require.Contains(t, cmd.Env, "JIANMANAGER_JMCTL_MANAGED=1")
	require.NotContains(t, strings.Join(cmd.Env, "\n"), "test-secret")
	require.NotContains(t, strings.Join(cmd.Env, "\n"), string(password))
	require.Equal(t, io.Discard, cmd.Stderr)
	read, err := io.ReadAll(cmd.Stdin)
	require.NoError(t, err)
	require.Equal(t, password, read)
	list, err := panelAccountCommand(t.Context(), target, "", nil)
	require.NoError(t, err)
	require.Nil(t, list.Stdin)
	require.Equal(t, []string{program, "reset-password", "-c", componentConfigPath(target), "--json", "-list"}, list.Args)
	require.NoFileExists(t, filepath.Join(componentDataRoot(target), "jianmanager.db"))

	cfg := componentConfigPath(target)
	old := readInstalledFile(t, cfg)
	require.NoError(t, os.WriteFile(cfg, bytes.ReplaceAll(old, []byte("jianmanager.db"), []byte("test-secret.db")), 0600))
	_, err = panelAccountCommand(t.Context(), target, "recover", password)
	require.ErrorIs(t, err, errRefused)
	require.NotContains(t, err.Error(), "test-secret")
	require.NoError(t, os.WriteFile(cfg, old, 0600))
	require.NoError(t, os.WriteFile(program, []byte("changed"), 0700))
	_, err = panelAccountCommand(t.Context(), target, "", nil)
	require.ErrorIs(t, err, errRefused)
}

func TestPanelRejectsMovedProgramAndChangedManifest(t *testing.T) {
	target := installAdminPanel(t)
	changed := *target.Manifest
	changed.Revision++
	require.NoError(t, writeJmctlManifest(target.Root, &changed))
	_, err := executePanelAccount(target, "recover", []byte("test-password"))
	require.ErrorIs(t, err, errRefused)
	for i, c := range changed.Components {
		if c.Role == "control-plane" {
			changed.Components[i].ProgramPath = "cp/data/program"
		}
	}
	require.NoError(t, writeJmctlManifest(target.Root, &changed))
	err = runPanelAdmin("users", []string{"--dir", target.Root})
	require.ErrorIs(t, err, errRefused)
}

func TestPanelAccountListKeepsExactNames(t *testing.T) {
	names, err := decodePanelAccount([]byte(`{"users":["normal"," has,space ","has\ttab","has\nline","\u001b[30m"]}`), "")
	require.NoError(t, err)
	require.Equal(t, `"normal", " has,space ", "has\ttab", "has\nline", "\x1b[30m"`, formatPanelUserNames(names))
	require.Equal(t, []string{"normal", " has,space ", "has\ttab", "has\nline", "\x1b[30m"}, names)
	raw, err := json.Marshal(names)
	require.NoError(t, err)
	require.JSONEq(t, `["normal"," has,space ","has\ttab","has\nline","\u001b[30m"]`, string(raw))
}

func TestPanelAccountRejectsPlaintextAndUnexpectedReceipts(t *testing.T) {
	names, err := decodePanelAccount([]byte("{\"users\":[\"alice\",\"中文\"]}"), "")
	require.NoError(t, err)
	require.Equal(t, []string{"alice", "中文"}, names)
	_, err = decodePanelAccount([]byte("{\"reset\":true}"), "alice")
	require.NoError(t, err)
	for _, raw := range []string{"新密码: test-secret", "{}", "{\"users\":[\"test-secret\\n\"],\"reset\":true}", "{\"reset\":false}"} {
		_, err := decodePanelAccount([]byte(raw), "")
		require.Error(t, err)
		require.NotContains(t, err.Error(), "test-secret")
		_, err = decodePanelAccount([]byte(raw), "alice")
		require.ErrorIs(t, err, errPartial)
		require.NotContains(t, err.Error(), "test-secret")
	}
}
