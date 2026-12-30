package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type managedUpgradeFixture struct {
	upgradeRuntime
	opts                                                upgradeOptions
	events                                              []string
	current                                             map[string]string
	stopped                                             map[string]bool
	failHealth, failSwitch, uncertainStop, denyRecovery bool
	interrupted, blocked                                bool
}

func newManagedUpgradeFixture(t *testing.T) *managedUpgradeFixture {
	t.Helper()
	files, source := offlineUpgradeFixture(t)
	_, err := InstallFromSource(InstallRequest{Source: files.source, Destination: files.root, Mode: InstallWorker, WorkerName: "survival"})
	require.NoError(t, err)
	f := &managedUpgradeFixture{current: map[string]string{}, stopped: map[string]bool{},
		opts: upgradeOptions{targetSelection: targetSelection{root: files.root}, json: true, source: source, action: "upgrade"}}
	for _, c := range files.manifest.Components {
		f.current[c.NodeName] = c.Version
	}
	f.current["survival"] = "v1"
	f.running = func(_ context.Context, t componentTarget) (fleetObservation, error) {
		if f.stopped[t.Worker] || f.current[t.Worker] != t.Component.Version {
			return fleetObservation{}, errRefused
		}
		return fleetObservation{Running: true, PID: 11, Generation: 22}, nil
	}
	f.observe = func(_ context.Context, s serviceSwitch) (serviceSwitchState, error) {
		name := s.from.NodeName
		active := f.current[name]
		from, to := filepath.Base(filepath.Dir(s.from.ProgramPath)), filepath.Base(filepath.Dir(s.to.ProgramPath))
		if active != from && active != to {
			return serviceSwitchState{}, ErrServiceNotManaged
		}
		return serviceSwitchState{registrationState: registrationState{Stopped: f.stopped[name]}, atTarget: active == to}, nil
	}
	f.inspect = func(_ context.Context, _ string, c jmctlManifestComponent) (registrationState, error) {
		if c.Version != f.current[c.NodeName] {
			return registrationState{}, ErrServiceNotManaged
		}
		return registrationState{Stopped: f.stopped[c.NodeName]}, nil
	}
	f.switchService = func(_ context.Context, _ string, b, a jmctlManifestComponent, registered bool) error {
		require.True(t, registered)
		require.True(t, f.stopped[a.NodeName])
		require.Equal(t, b.ConfigPath, a.ConfigPath)
		require.Equal(t, b.DataPath, a.DataPath)
		require.Equal(t, b.ServiceScope, a.ServiceScope)
		f.events = append(f.events, "switch "+a.Role+"/"+a.NodeName+" "+a.Version)
		if a.Version == "v2" && f.failSwitch {
			return errors.New("registration failed")
		}
		f.current[a.NodeName] = a.Version
		return nil
	}
	f.lifecycle = func(_ context.Context, target componentTarget, action serviceAction, o controlFlags) (any, error) {
		c := target.Component
		require.Equal(t, f.current[c.NodeName], c.Version)
		require.True(t, o.json)
		if action == serviceStop && c.Role == "worker" {
			preview := impactPreview{Fingerprint: "stop-" + c.NodeName + "-" + c.Version, Daemons: []daemonIdentity{}}
			if f.interrupted || f.denyRecovery && c.Version == "v2" {
				preview.Interruptions = []string{"fixture"}
			}
			if f.blocked && c.NodeName == "survival" {
				preview.Blocked = []string{"busy"}
			}
			if o.preview {
				return preview, nil
			}
			if len(preview.Interruptions) > 0 && o.accept != preview.Fingerprint {
				return nil, errRefused
			}
			if c.Version == "v1" {
				require.Equal(t, preview.Fingerprint, o.accept)
			}
		}
		require.False(t, o.preview)
		require.Equal(t, action == serviceStart, f.stopped[c.NodeName])
		f.events = append(f.events, string(action)+" "+c.Role+"/"+c.NodeName+" "+c.Version)
		f.stopped[c.NodeName] = action == serviceStop
		if action == serviceStop && f.uncertainStop {
			return nil, errPartial
		}
		return nil, nil
	}
	f.healthy = func(_ context.Context, target componentTarget, expected string) (string, error) {
		require.False(t, f.stopped[target.Worker])
		require.Equal(t, f.current[target.Worker], target.Component.Version)
		if target.Component.Version == "v2" && target.Worker == "lobby" && f.failHealth {
			return "", errors.New("unhealthy")
		}
		if expected != "" {
			require.Equal(t, target.Worker, expected)
		}
		return target.Worker, nil
	}
	return f
}

func (f *managedUpgradeFixture) run() (upgradeResult, error) {
	return f.opts.run(context.Background(), f.upgradeRuntime)
}

func TestUpgradeSerialPreviewsAndStops(t *testing.T) {
	f := newManagedUpgradeFixture(t)
	f.interrupted = true
	f.opts.dryRun = true
	preview, err := f.run()
	require.NoError(t, err)
	require.Equal(t, "stop-lobby-v1", preview.Components[1].Impact.Fingerprint)
	f.opts.dryRun = false
	f.opts.expected = preview.Fingerprint
	_, err = f.run()
	require.ErrorIs(t, err, errRefused)
	f.opts.accepted = []string{"stop-lobby-v1", "stop-survival-v1"}
	f.blocked = true
	_, err = f.run()
	require.ErrorContains(t, err, "预览已变化")
	f.opts.expected = ""
	_, err = f.run()
	require.ErrorContains(t, err, "busy")
	require.Empty(t, f.events)
	f.blocked = false
	_, err = f.run()
	require.NoError(t, err)
	require.Equal(t, []string{"stop control-plane/ v1", "switch control-plane/ v2", "start control-plane/ v2",
		"stop worker/lobby v1", "switch worker/lobby v2", "start worker/lobby v2",
		"stop worker/survival v1", "switch worker/survival v2", "start worker/survival v2"}, f.events)
}

func TestUpgradeFailedHealthStopsBatchAndRestoresOnlyCurrent(t *testing.T) {
	f := newManagedUpgradeFixture(t)
	f.failHealth = true
	_, err := f.run()
	require.ErrorIs(t, err, errPartial)
	require.ErrorContains(t, err, "unhealthy")
	require.Equal(t, []string{"stop control-plane/ v1", "switch control-plane/ v2", "start control-plane/ v2",
		"stop worker/lobby v1", "switch worker/lobby v2", "start worker/lobby v2",
		"stop worker/lobby v2", "switch worker/lobby v1", "start worker/lobby v1"}, f.events)
	m, err := loadJmctlManifest(f.opts.root)
	require.NoError(t, err)
	require.Nil(t, m.PendingUpgrade)
	require.Equal(t, "recovered", m.LastOperation.Phase)
	f.failHealth = false
	f.events = nil
	_, err = f.run()
	require.NoError(t, err)
	require.Equal(t, "stop worker/lobby v1", f.events[0])
}

func TestUpgradeRollbackRequiresFreshImpactAfterFailedHealth(t *testing.T) {
	f := newManagedUpgradeFixture(t)
	f.opts.role, f.opts.worker = "worker", "lobby"
	f.failHealth, f.denyRecovery = true, true
	_, err := f.run()
	require.ErrorIs(t, err, errPartial)
	m, err := loadJmctlManifest(f.opts.root)
	require.NoError(t, err)
	require.NotNil(t, m.PendingUpgrade)
	require.Equal(t, "recovering", m.PendingUpgrade.Phase)
	f.opts.action, f.opts.source, f.opts.dryRun = "rollback", "", true
	result, err := f.run()
	require.NoError(t, err)
	require.Equal(t, "stop-lobby-v2", result.Components[0].Impact.Fingerprint)
	f.opts.dryRun = false
	f.opts.accepted = []string{"stop-lobby-v1"}
	_, err = f.run()
	require.ErrorIs(t, err, errRefused)
	require.False(t, f.stopped["lobby"])
	f.opts.accepted = []string{"stop-lobby-v2"}
	_, err = f.run()
	require.NoError(t, err)
	require.Equal(t, "v1", f.current["lobby"])
	require.False(t, f.stopped["lobby"])
}

func TestUpgradeResumesWithoutDuplicateStop(t *testing.T) {
	f := newManagedUpgradeFixture(t)
	f.opts.role, f.opts.worker = "worker", "lobby"
	f.uncertainStop = true
	_, err := f.run()
	require.ErrorIs(t, err, errPartial)
	f.opts.version = "v3"
	_, err = f.run()
	require.ErrorIs(t, err, errRefused)
	f.opts.version = "v2"
	f.stopped["lobby"] = false
	_, err = f.run()
	require.ErrorIs(t, err, errPartial)
	f.stopped["lobby"] = true
	f.opts.source = "" // 从已核验的版本目录续办，不重新查询在线最新版。
	_, err = f.run()
	require.NoError(t, err)
	require.Equal(t, []string{"stop worker/lobby v1", "switch worker/lobby v2", "start worker/lobby v2"}, f.events)
}

func TestUpgradeSwitchFailureAndStoppedService(t *testing.T) {
	f := newManagedUpgradeFixture(t)
	f.opts.role = "control-plane"
	f.failSwitch = true
	_, err := f.run()
	require.ErrorContains(t, err, "registration failed")
	require.False(t, f.stopped[""])
	require.Equal(t, "v1", f.current[""])
	f.failSwitch = false
	f.stopped[""] = true
	f.events = nil
	_, err = f.run()
	require.NoError(t, err)
	require.Equal(t, []string{"switch control-plane/ v2"}, f.events)
}

func TestUpgradeRejectsUnsafeSelectionAndScope(t *testing.T) {
	for _, args := range [][]string{{"cp", "--worker", "lobby"}, {"--accept-impact", "wrong"}, {"--preview", "--accept-impact", "stop-abc"}, {"worker", "junk"}} {
		_, err := parseUpgradeOptions("", "upgrade", args)
		require.ErrorIs(t, err, errUsage)
	}
	_, err := parseUpgradeOptions("", "rollback", []string{"--source", "directory"})
	require.ErrorIs(t, err, errUsage)
	files, _ := offlineUpgradeFixture(t)
	files.manifest.Components[0].ServiceScope = "user"
	require.Error(t, validateJmctlManifest(files.root, files.manifest))
	files.manifest.Components[0].ServiceScope = ""
	files.manifest.ServiceScope = "user"
	require.Error(t, validateJmctlManifest(files.root, files.manifest))
}

func TestUpgradePreservesChangedConfigAndRebuildsMissingOldVersion(t *testing.T) {
	files, source := offlineUpgradeFixture(t)
	_, err := executeUpgrade("cp", "upgrade", []string{"--source", source, "--dir", files.root})
	require.NoError(t, err)
	cfg := filepath.Join(files.root, "cp", "control-plane.yml")
	updated := string(readInstalledFile(t, cfg)) + "\n# preserved\n"
	require.NoError(t, os.WriteFile(cfg, []byte(updated), 0600))
	require.NoError(t, os.Remove(files.panel))
	require.NoError(t, os.Remove(filepath.Dir(files.panel)))
	result, err := executeUpgrade("cp", "rollback", []string{"--dir", files.root})
	require.NoError(t, err)
	require.True(t, strings.Contains(result.Warning, "数据库"))
	checkRepairBytes(t, cfg, updated)
	checkRepairBytes(t, files.panel, "control-plane")
}
