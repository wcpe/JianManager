package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// 直接执行生产路径的持久化步骤，在清单提交之前截断；续办时重新构建计划，不带入任何内存状态。
func stageInterruptedInstall(t *testing.T, req InstallRequest) (*InstallPlan, *installChange, string) {
	t.Helper()
	p, err := PlanLocalInstall(req)
	require.NoError(t, err)
	c, err := p.prepare()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(p.Root, 0750))
	if req.lease != nil {
		require.NoError(t, req.lease.materialized(p.Root))
	}
	require.NoError(t, c.checkpoint(p, "staging", nil))
	stage := filepath.Join(p.Root, ".jmctl-staging-"+p.snapshot.LastOperation.ID)
	require.NoError(t, c.stageFiles(p, stage))
	return p, c, stage
}

func publishInstallPrefix(t *testing.T, p *InstallPlan, c *installChange, stage string, n int) {
	t.Helper()
	for _, rel := range c.publish[:n] {
		path := filepath.Join(p.Root, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0750))
		require.NoError(t, os.Rename(filepath.Join(stage, rel), path))
	}
}

func TestInstallResumesAfterEveryPublication(t *testing.T) {
	req := installTestRequest(t)
	plan, err := PlanLocalInstall(req)
	require.NoError(t, err)
	change, err := plan.prepare()
	require.NoError(t, err)
	require.NoDirExists(t, req.Destination)
	for n := 0; n <= len(change.publish); n++ {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			req := installTestRequest(t)
			p, c, stage := stageInterruptedInstall(t, req)
			const key = "cp/data/etc/jmctl-jwt.key"
			original := readInstalledFile(t, filepath.Join(stage, key))
			before := readInstalledFile(t, jmctlManifestPath(p.Root))
			require.NotContains(t, string(before), string(original))
			publishInstallPrefix(t, p, c, stage, n)
			_, err := PlanLocalInstall(req)
			require.NoError(t, err)
			require.Equal(t, before, readInstalledFile(t, jmctlManifestPath(p.Root)))
			_, err = lockDeployment(p.Root)
			require.ErrorIs(t, err, errPartial)
			lease, err := acquireDeploymentLease(p.Root, "install")
			require.NoError(t, err)
			defer lease.release()
			req.lease = lease
			result, err := InstallFromSource(req)
			require.NoError(t, err)
			require.Equal(t, c.result.ServicePlans, result.ServicePlans)
			require.Equal(t, original, readInstalledFile(t, filepath.Join(p.Root, key)))
			require.NoDirExists(t, stage)
			m, err := loadJmctlManifest(p.Root)
			require.NoError(t, err)
			require.False(t, m.hasPendingOperation())
			require.Equal(t, int64(1), m.Revision)
			require.Equal(t, "complete", m.LastOperation.Phase)
			require.Equal(t, p.snapshot.LastOperation.ID, m.LastOperation.ID)
		})
	}
}

func TestInstallResumesInterruptedStagingAndPreservesKey(t *testing.T) {
	req := installTestRequest(t)
	req.Options.Scope = defaultServiceScope()
	p, _, stage := stageInterruptedInstall(t, req)
	req.Options.Scope = ""
	const key = "cp/data/etc/jmctl-jwt.key"
	original := readInstalledFile(t, filepath.Join(stage, key))
	m := p.snapshot
	m.LastOperation.Phase = "staging"
	m.PendingInstall.Files = nil
	require.NoError(t, writeJmctlManifest(p.Root, m))
	binary := filepath.Join(stage, installBinaryName("jmctl"))
	require.NoError(t, os.Remove(binary))
	require.NoError(t, os.WriteFile(binary+".partial", []byte("incomplete"), 0600))
	_, err := InstallFromSource(req)
	require.NoError(t, err)
	require.Equal(t, original, readInstalledFile(t, filepath.Join(p.Root, key)))
	require.NoDirExists(t, stage)
}

func TestInstallResumesOnlyOriginalWorkerAndVerifiedFiles(t *testing.T) {
	req := installTestRequest(t)
	_, err := InstallFromSource(req)
	require.NoError(t, err)
	const existing = "workers/lobby/data/etc/node-identity.json"
	identity := filepath.Join(req.Destination, existing)
	require.NoError(t, os.WriteFile(identity, []byte("original identity"), 0600))
	req.Mode, req.WorkerName = InstallWorker, "second"
	p, c, stage := stageInterruptedInstall(t, req)
	publishInstallPrefix(t, p, c, stage, 1)
	other := req
	other.Options.WSPort = 17001
	_, err = InstallFromSource(other)
	require.Error(t, err)
	other = req
	other.SourceType = "online"
	_, err = InstallFromSource(other)
	require.Error(t, err)
	path := filepath.Join(p.Root, "workers", "second", "worker.yml")
	config := readInstalledFile(t, path)
	require.NoError(t, os.WriteFile(path, []byte("changed"), 0600))
	_, err = InstallFromSource(req)
	require.ErrorContains(t, err, "摘要")
	require.Equal(t, "changed", string(readInstalledFile(t, path)))
	require.NoError(t, os.WriteFile(path, config, 0600))
	extra := filepath.Join(p.Root, "workers", "second", "data", "etc", "node-identity.json")
	require.NoError(t, os.WriteFile(extra, []byte("unexpected"), 0600))
	_, err = InstallFromSource(req)
	require.Error(t, err)
	require.Equal(t, "unexpected", string(readInstalledFile(t, extra)))
	require.NoError(t, os.Remove(extra))
	_, err = InstallFromSource(req)
	require.NoError(t, err)
	require.Equal(t, "original identity", string(readInstalledFile(t, identity)))
	m, err := loadJmctlManifest(p.Root)
	require.NoError(t, err)
	require.Equal(t, int64(2), m.Revision)
	require.Len(t, m.Components, 4)
	require.Nil(t, m.PendingInstall)
}

func TestDeploymentLockIndependentOfTempAndRootCreation(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "demo")
	first, second := t.TempDir(), t.TempDir()
	setTemp := func(dir string) {
		for _, name := range []string{"TEMP", "TMP", "TMPDIR"} {
			t.Setenv(name, dir)
		}
	}
	setTemp(first)
	release, err := lockDeployment(root)
	require.NoError(t, err)
	defer release()
	require.NoDirExists(t, root)
	require.NoError(t, os.Mkdir(root, 0700))
	setTemp(second)
	other, err := lockDeployment(filepath.Join(base, "another"))
	require.NoError(t, err)
	defer other()
	if again, err := lockDeployment(root); err == nil {
		again()
		t.Fatal("不同临时目录绕开了同一部署的操作锁")
	} else {
		require.ErrorIs(t, err, errRefused)
	}
}

func TestInstallRejectsStaleRevision(t *testing.T) {
	req := installTestRequest(t)
	req.Mode = InstallCP
	_, err := InstallFromSource(req)
	require.NoError(t, err)
	req.Mode = InstallWorker
	plan, err := PlanLocalInstall(req)
	require.NoError(t, err)
	req.WorkerName = "second"
	_, err = InstallFromSource(req)
	require.NoError(t, err)
	before := readInstalledFile(t, jmctlManifestPath(req.Destination))
	_, err = ExecuteLocalInstall(plan)
	require.Error(t, err)
	require.Equal(t, before, readInstalledFile(t, jmctlManifestPath(req.Destination)))
	require.NoDirExists(t, filepath.Join(req.Destination, "workers", "lobby"))
}

func TestInstallResumesInterruptedFirstManifestOnlyForMatchingPlan(t *testing.T) {
	req := installTestRequest(t)
	p, err := PlanLocalInstall(req)
	require.NoError(t, err)
	c, err := p.prepare()
	require.NoError(t, err)
	digest, err := c.fingerprint(p)
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(p.Root, 0750))
	temp, err := os.CreateTemp(p.Root, initialInstallPrefix(digest)+"*")
	require.NoError(t, err)
	_, err = temp.WriteString("{")
	require.NoError(t, err)
	require.NoError(t, temp.Close())
	other := req
	other.Options.HTTPPort = 18001
	_, err = InstallFromSource(other)
	require.ErrorContains(t, err, "非空")
	require.NoFileExists(t, jmctlManifestPath(p.Root))
	_, err = InstallFromSource(req)
	require.NoError(t, err)
	require.Equal(t, "{", string(readInstalledFile(t, temp.Name())))
}

func TestInstallResumesWithoutOverwritingConcurrentFile(t *testing.T) {
	base := t.TempDir()
	src, dst := filepath.Join(base, "staged"), filepath.Join(base, "existing")
	require.NoError(t, os.WriteFile(src, []byte("new"), 0600))
	require.NoError(t, os.WriteFile(dst, []byte("keep"), 0600))
	require.Error(t, publishInstallPath(src, dst, false))
	require.Equal(t, "keep", string(readInstalledFile(t, dst)))
	require.Equal(t, "new", string(readInstalledFile(t, src)))
}
