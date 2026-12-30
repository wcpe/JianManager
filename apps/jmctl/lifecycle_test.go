package main

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestParseServiceProperties(t *testing.T) {
	props := parseServiceProperties("LoadState=loaded" + string(rune(10)) + "ActiveState=active" + string(rune(10)) + "MainPID=42" + string(rune(10)))
	require.Equal(t, "loaded", props["LoadState"])
	require.Equal(t, "active", props["ActiveState"])
	require.Equal(t, "42", props["MainPID"])
}

func TestManageServiceRejectsUnmanagedTargetBeforeCommand(t *testing.T) {
	called := false
	old := lifecycleCommand
	lifecycleCommand = func(context.Context, string, ...string) ([]byte, error) {
		called = true
		return nil, nil
	}
	t.Cleanup(func() { lifecycleCommand = old })

	_, err := manageService(context.Background(), serviceTarget{Name: "worker", Unit: "jianmanager-worker", Managed: false}, serviceStart, time.Second)
	require.ErrorIs(t, err, ErrServiceNotManaged)
	require.False(t, called)
}

func TestManageServiceStartUsesSystemdAndPolls(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("systemd stub test")
	}
	old := lifecycleCommand
	running := false
	var commands []string
	lifecycleCommand = func(_ context.Context, name string, args ...string) ([]byte, error) {
		commands = append(commands, name+" "+strings.Join(args, " "))
		if name == "systemctl" && len(args) > 0 && args[0] == "start" {
			running = true
			return []byte(""), nil
		}
		if name == "systemctl" && len(args) > 0 && args[0] == "show" {
			state := "inactive"
			if running {
				state = "active"
			}
			return []byte("LoadState=loaded" + string(rune(10)) + "ActiveState=" + state + string(rune(10)) + "MainPID=42" + string(rune(10))), nil
		}
		return nil, nil
	}
	t.Cleanup(func() { lifecycleCommand = old })

	result, err := manageService(context.Background(), serviceTarget{Name: "worker", Unit: "jianmanager-worker.service", Managed: true}, serviceStart, time.Second)
	require.NoError(t, err)
	require.True(t, result.After.Running)
	require.True(t, result.Changed)
	require.Contains(t, strings.Join(commands, string(rune(10))), "systemctl start jianmanager-worker.service")
}

func TestManageServiceStopAlreadyStoppedIsIdempotent(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("systemd stub test")
	}
	old := lifecycleCommand
	called := false
	lifecycleCommand = func(_ context.Context, name string, args ...string) ([]byte, error) {
		called = true
		require.Equal(t, "systemctl", name)
		require.Equal(t, "show", args[0])
		return []byte("LoadState=loaded" + string(rune(10)) + "ActiveState=inactive" + string(rune(10))), nil
	}
	t.Cleanup(func() { lifecycleCommand = old })

	result, err := manageService(context.Background(), serviceTarget{Name: "cp", Unit: "jianmanager-cp.service", Managed: true}, serviceStop, time.Second)
	require.ErrorIs(t, err, ErrServiceAlreadyStopped)
	require.False(t, result.Changed)
	require.True(t, called)
}

func TestManageServiceMapsPermissionFailure(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("systemd stub test")
	}
	old := lifecycleCommand
	lifecycleCommand = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if args[0] == "show" {
			return []byte("LoadState=loaded" + string(rune(10)) + "ActiveState=inactive" + string(rune(10))), nil
		}
		return []byte("Access is denied."), errors.New("exit status 5")
	}
	t.Cleanup(func() { lifecycleCommand = old })

	_, err := manageService(context.Background(), serviceTarget{Name: "cp", Unit: "jianmanager-cp.service", Managed: true}, serviceStart, time.Second)
	require.ErrorIs(t, err, ErrServicePermission)
}

func TestManageServiceTimesOutWhenStateDoesNotChange(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("systemd stub test")
	}
	old := lifecycleCommand
	lifecycleCommand = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if args[0] == "show" {
			return []byte("LoadState=loaded" + string(rune(10)) + "ActiveState=active" + string(rune(10))), nil
		}
		return nil, nil
	}
	t.Cleanup(func() { lifecycleCommand = old })

	_, err := manageService(context.Background(), serviceTarget{Name: "worker", Unit: "jianmanager-worker.service", Managed: true}, serviceStop, 20*time.Millisecond)
	require.ErrorIs(t, err, ErrServiceTimeout)
}
