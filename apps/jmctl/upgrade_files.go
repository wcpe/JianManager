package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/google/uuid"
	workerprocess "github.com/wcpe/JianManager/internal/worker/process"
)

// 回退记录只保存不可变制品信息，切换时从当前清单继承节点身份、绑定和启动策略。
type upgradeRevision struct {
	Version         string `json:"version"`
	SHA256          string `json:"sha256"`
	EmergencySHA256 string `json:"emergencySha256,omitempty"`
	SourceType      string `json:"sourceType"`
	BackupID        string `json:"backupId,omitempty"`
}

type upgradeChange struct {
	confirmLegacyEngine bool
	upgradeComponentResult
	target                                 componentTarget
	next                                   upgradeRevision
	source, emergency, configSHA, nodeUUID string
}

func upgradeRecord(c jmctlManifestComponent, backup string) upgradeRevision {
	return upgradeRevision{Version: c.Version, SHA256: c.SHA256, EmergencySHA256: c.EmergencySHA256, SourceType: c.SourceType, BackupID: backup}
}

func (rev upgradeRevision) validate(role string) error {
	validSHA := func(x string) bool { return len(x) == 64 && isLowerHex(x) }
	if !validInstallVersion(rev.Version) || !validSHA(rev.SHA256) ||
		role == "worker" && !validSHA(rev.EmergencySHA256) || role != "worker" && rev.EmergencySHA256 != "" {
		return errors.New("备份版本或摘要无效")
	}
	return nil
}

func (rev upgradeRevision) component(t componentTarget) jmctlManifestComponent {
	c := t.Component
	c.Version, c.SHA256, c.EmergencySHA256, c.SourceType = rev.Version, rev.SHA256, rev.EmergencySHA256, rev.SourceType
	program := installTarget(t.Root, InstallRequest{WorkerName: t.Worker}, ArtifactEntry{Role: t.Role, Version: rev.Version})
	rel, _ := filepath.Rel(t.Root, program)
	c.ProgramPath = filepath.ToSlash(rel)
	return c
}

func upgradeBackup(root, id string) (string, error) {
	if parsed, err := uuid.Parse(id); err != nil || parsed.String() != id {
		return "", errors.New("备份编号无效")
	}
	return jmctlSafePath(root, filepath.Join("backups", id))
}

func emergencyBinary(program string) string {
	return filepath.Join(filepath.Dir(program), "bin", installBinaryName("jmctl"))
}

// 回退会同时使用备份内的节点程序与轻量应急工具。不能用当前安装目录里的副本替代。
func (p upgradePending) verifyRollbackSet(t componentTarget) (string, error) {
	backup, err := upgradeBackup(t.Root, p.ID)
	if err != nil {
		return "", err
	}
	program := filepath.Join(backup, t.Component.ProgramPath)
	if err = verifyExistingBinary(program, t.Component.SHA256); err != nil {
		return "", err
	}
	if t.Role == "worker" {
		tool, _ := findManifestServiceComponent(t.Manifest, "jmctl", "")
		if err = verifyExistingBinary(emergencyBinary(program), upgradeEmergencySHA(t.Component, tool)); err != nil {
			return "", fmt.Errorf("节点回退备份的应急工具不完整: %w", err)
		}
	}
	return backup, nil
}

// 早期的清单只记录上一版本。覆盖回退点之前，核实仍在本机的上一版并保留其历史归属。
func (m *jmctlManifest) retainPreviousWorker(t componentTarget) error {
	p := t.Component.PreviousVersion
	if runtime.GOOS != "windows" || t.Role != "worker" || p == nil {
		return nil
	}
	key := workerImageKey(t.Worker, p.Version)
	if key == "" {
		return errors.New("旧版节点程序记录无效")
	}
	if digest, ok := m.RetainedWorkerImages[key]; ok && digest == p.SHA256 {
		return nil
	}
	path, err := jmctlSafePath(t.Root, key)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := verifyExistingBinary(path, p.SHA256); err != nil {
		return fmt.Errorf("旧版节点程序校验失败: %w", err)
	}
	return m.retainWorkerImage(p.component(t))
}

func verifyUpgradeEngine(ctx context.Context, t componentTarget, expected, legacyID string, commit bool) (string, error) {
	dir := filepath.Join(componentDataRoot(t), "var", "servers")
	if err := rejectInstallLinks(dir); err != nil {
		return "", err
	}
	return workerprocess.CheckUpgradeBinding(ctx, dir, workerprocess.UpgradeEngineCheck{Expected: expected, LegacyID: legacyID, Commit: commit})
}

func (rt upgradeRuntime) plan(ctx context.Context, t componentTarget, tool jmctlManifestComponent, artifacts map[string]PlannedArtifact, kind, legacyID string) (upgradeChange, error) {
	c := t.Component
	if t.Role == "worker" {
		c.EmergencySHA256 = upgradeEmergencySHA(c, tool)
		check := *t.Manifest
		if err := check.retainPreviousWorker(t); err != nil {
			return upgradeChange{}, err
		}
	}
	change := upgradeChange{target: t, next: upgradeRecord(c, "")}
	change.Role, change.NodeName, change.Previous = c.Role, c.NodeName, c.Version
	if err := change.next.validate(c.Role); err != nil {
		return change, err
	}
	if err := verifyUpgradeCurrent(t, c.EmergencySHA256); err != nil {
		return change, err
	}
	if artifacts != nil {
		a := artifacts[c.Role]
		change.next = upgradeRevision{Version: a.Entry.Version, SHA256: a.Entry.SHA256, SourceType: kind}
		change.source = a.SourcePath
		if c.Role == "worker" {
			change.next.EmergencySHA256 = artifacts["jmctl"].Entry.SHA256
			change.emergency = artifacts["jmctl"].SourcePath
		}
		if cmp, ok := compareReleaseVersions(c.Version, change.next.Version); ok && cmp > 0 {
			return change, errors.New("目标版本低于已安装版本，请核对 rollback 备份")
		}
	} else if kind != "binding" && c.PreviousVersion != nil {
		change.next = *c.PreviousVersion
		if err := change.next.validate(c.Role); err != nil {
			return change, err
		}
		backup, err := upgradeBackup(t.Root, change.next.BackupID)
		if err != nil {
			return change, err
		}
		change.source = filepath.Join(backup, change.next.component(t).ProgramPath)
		if err := verifyExistingBinary(change.source, change.next.SHA256); err != nil {
			return change, err
		}
		if c.Role == "worker" {
			change.emergency = emergencyBinary(change.source)
			if err := verifyExistingBinary(change.emergency, change.next.EmergencySHA256); err != nil {
				return change, err
			}
		}
	}
	next := change.next
	change.Version, change.SHA256, change.EmergencySHA256 = next.Version, next.SHA256, next.EmergencySHA256
	change.Changed = strings.TrimPrefix(next.Version, "v") != strings.TrimPrefix(c.Version, "v")
	if !change.Changed && (next.SHA256 != c.SHA256 || next.EmergencySHA256 != c.EmergencySHA256) {
		return change, errors.New("同版制品摘要不符，拒绝覆盖")
	}
	if c.Role == "jmctl" {
		return change, nil
	}
	if c.Role == "worker" && (change.Changed && artifacts != nil || legacyID != "") {
		endpoint, err := verifyUpgradeEngine(ctx, t, "", legacyID, false)
		if err != nil {
			return change, err
		}
		change.DockerEndpoint = endpoint
		change.confirmLegacyEngine = legacyID != ""
		if !change.Changed && legacyID != "" {
			change.ResumeStep = "核实并登记原 Docker 引擎，保留当前版本和运行状态"
		}
	}
	if change.Changed {
		if _, err := existingUpgradeDirectory(t, next); err != nil {
			return change, err
		}
	}
	var err error
	change.configSHA, _, err = repairDigest(componentConfigPath(t))
	if err != nil || change.configSHA == "" {
		return change, errors.New("配置校验失败")
	}
	state, err := rt.inspect(ctx, t.Root, t.Component)
	if err != nil && !errors.Is(err, ErrServiceTargetUnknown) {
		return change, err
	}
	change.Registered = err == nil
	change.Running = change.Registered && !state.Stopped
	if !change.Running {
		if t.Role == "worker" {
			return change, checkUpgradeWorkerStopped(t)
		}
		return change, nil
	}
	if !change.Changed {
		return change, nil
	}
	change.nodeUUID, err = rt.healthy(ctx, t, "")
	if err != nil {
		return change, err
	}
	if c.Role == "worker" {
		preview, err := rt.lifecycle(ctx, t, serviceStop, controlFlags{preview: true, json: true})
		if err != nil {
			return change, err
		}
		impact, ok := preview.(impactPreview)
		if !ok || !strings.HasPrefix(impact.Fingerprint, "stop-") {
			return change, errors.New("未取得 Worker 停机预览")
		}
		if len(impact.Blocked) == 0 && impact.Daemons != nil {
			if err := validateDaemonIdentities(impact.Daemons); err != nil {
				return change, err
			}
		}
		change.Impact = &impact
	}
	return change, nil
}

// 复用续装对原数据库路径、节点绑定、现有身份、配置目录及制品的只读核验。
func verifyUpgradeCurrent(t componentTarget, emergencySHA string) error {
	c := t.Component
	var s installSettings
	var err error
	switch c.Role {
	case "worker":
		err = readInstallConfig(t.Root, c, &s.worker)
	case "control-plane":
		err = readInstallConfig(t.Root, c, &s.cp)
	}
	if err != nil {
		return err
	}
	p := InstallPlan{Root: t.Root, Artifacts: []PlannedArtifact{{Entry: ArtifactEntry{Role: "jmctl", SHA256: emergencySHA}}}}
	return s.reuse(&p, &c)
}

// 只复用字节完全一致的旧版本目录，不在现有目录中添加或覆盖文件。
func existingUpgradeDirectory(t componentTarget, next upgradeRevision) (bool, error) {
	path, err := jmctlSafePath(t.Root, next.component(t).ProgramPath)
	if err != nil {
		return false, err
	}
	if _, err = os.Lstat(filepath.Dir(path)); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if err := verifyExistingBinary(path, next.SHA256); err != nil {
		return false, err
	}
	if t.Role == "worker" {
		if err := verifyExistingBinary(emergencyBinary(path), next.EmergencySHA256); err != nil {
			return false, err
		}
	}
	return true, nil
}

func prepareUpgradeFiles(root, id string, changes []upgradeChange) error {
	backup, err := upgradeBackup(root, id)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(backup), 0700); err != nil {
		return err
	}
	if err = makeInstallPrivateDir(backup); err != nil {
		return err
	}
	if err = backupUpgradeConfig(root, backup, jmctlManifestFile, ""); err != nil {
		return err
	}
	for _, change := range changes {
		c := change.target.Component
		program := filepath.Join(root, c.ProgramPath)
		saved := filepath.Join(backup, c.ProgramPath)
		if err = stageInstallBinary(program, saved, c.SHA256); err != nil {
			return err
		}
		if c.Role == "jmctl" {
			if err = stageInstallBinary(change.source, filepath.Join(backup, "next", c.ProgramPath), change.SHA256); err != nil {
				return err
			}
			continue
		}
		if c.Role == "worker" {
			tool, _ := findManifestServiceComponent(change.target.Manifest, "jmctl", "")
			if err = stageInstallBinary(emergencyBinary(program), emergencyBinary(saved), upgradeEmergencySHA(c, tool)); err != nil {
				return err
			}
		}
		if err = backupUpgradeConfig(root, backup, c.ConfigPath, change.configSHA); err != nil {
			return err
		}
		plan, err := managedRegistrationPlan(root, c)
		if err != nil {
			return err
		}
		if err = backupUpgradeConfig(root, backup, filepath.Join("services", c.ServiceName+".json"), ""); err != nil {
			return err
		}
		if plan.SystemdUnit != "" {
			if err = backupUpgradeConfig(root, backup, filepath.Join("services", c.ServiceName+".service"), ""); err != nil {
				return err
			}
		}
		if err = publishUpgradeDirectory(change); err != nil {
			return err
		}
	}
	return nil
}

func backupUpgradeConfig(root, backup, rel, want string) error {
	src, err := jmctlSafePath(root, rel)
	if err != nil {
		return err
	}
	digest, _, err := repairDigest(src)
	if err != nil || digest == "" || want != "" && digest != want {
		return fmt.Errorf("备份前文件已变化 %s", rel)
	}
	dst, err := jmctlSafePath(backup, rel)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return err
	}
	if err = writeNewServiceFile(dst, data, 0600); err != nil {
		return err
	}
	return verifyExistingBinary(dst, digest)
}

// 同卷构造完整版本目录，节点及其应急工具一起发布。旧版本目录原地保留。
func publishUpgradeDirectory(change upgradeChange) error {
	t := change.target
	if exists, err := existingUpgradeDirectory(t, change.next); exists || err != nil {
		return err
	}
	dst := filepath.Join(t.Root, change.next.component(t).ProgramPath)
	versions := filepath.Dir(filepath.Dir(dst))
	stage, err := os.MkdirTemp(versions, ".jmctl-upgrade-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	program := filepath.Join(stage, filepath.Base(dst))
	if err = stageInstallBinary(change.source, program, change.SHA256); err != nil {
		return err
	}
	if t.Role == "worker" {
		if err = stageInstallBinary(change.emergency, emergencyBinary(program), change.EmergencySHA256); err != nil {
			return err
		}
	}
	if err = requireInstallAbsent(filepath.Dir(dst)); err != nil {
		return err
	}
	return os.Rename(stage, filepath.Dir(dst))
}
