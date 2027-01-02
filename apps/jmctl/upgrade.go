package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/google/uuid"
)

const upgradeWarning = "仅切换程序和服务计划，保留当前配置、身份和业务数据。数据库迁移不能自动回退，升级前请单独备份数据并核实版本兼容性。"

type upgradeOptions struct {
	dockerEngineID string
	bindOnly       bool
	targetSelection
	role, action, source, version, expected string
	json, dryRun                            bool
	accepted                                []string
}

type upgradeResult struct {
	SchemaVersion int                      `json:"schemaVersion"`
	Operation     string                   `json:"operation"`
	Target        string                   `json:"target"`
	Revision      int64                    `json:"revision"`
	Version       string                   `json:"version,omitempty"`
	Components    []upgradeComponentResult `json:"components"`
	Warning       string                   `json:"warning"`
	Fingerprint   string                   `json:"fingerprint"`
	DryRun        bool                     `json:"dryRun"`
	BackupID      string                   `json:"backupId,omitempty"`
}

type upgradeComponentResult struct {
	DockerEndpoint  string         `json:"dockerEndpointSha256,omitempty"`
	Role            string         `json:"role"`
	NodeName        string         `json:"nodeName,omitempty"`
	Previous        string         `json:"previous"`
	Version         string         `json:"version"`
	SHA256          string         `json:"sha256"`
	EmergencySHA256 string         `json:"emergencySha256,omitempty"`
	Changed         bool           `json:"changed"`
	Registered      bool           `json:"registered"`
	Running         bool           `json:"running"`
	ResumeStep      string         `json:"resumeStep,omitempty"`
	ObservedPID     int            `json:"observedPid,omitempty"`
	Generation      uint64         `json:"generation,omitempty"`
	Impact          *impactPreview `json:"impact,omitempty"`
}

func parseUpgradeOptions(role, action string, args []string) (upgradeOptions, error) {
	if role == "" && len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		role, args = args[0], args[1:]
	}
	if role == "cp" {
		role = "control-plane"
	}
	if action == "update" {
		action = "upgrade"
	}
	o := upgradeOptions{role: role, action: action}
	fs := newFlagSet(action)
	o.bind(fs)
	fs.BoolVar(&o.json, "json", false, "输出 JSON")
	fs.BoolVar(&o.dryRun, "dry-run", false, "预检")
	fs.BoolVar(&o.dryRun, "preview", false, "预检")
	bindTargetValue(fs, "expected-plan", "复核预览指纹", &o.expected)
	if action == "upgrade" {
		fs.BoolVar(&o.bindOnly, "bind-only", false, "仅核实并登记当前节点的 Docker 引擎，不切换版本")
		bindTargetValue(fs, "docker-engine-id", "原 Worker 的 Docker 守护进程 ID（首次核对旧节点）", &o.dockerEngineID)
		bindTargetValue(fs, "source", "制品目录", &o.source)
		bindTargetValue(fs, "version", "目标版本", &o.version)
	}
	fs.Func("accept-impact", "确认一个 Worker 的停机影响", func(value string) error {
		if !strings.HasPrefix(value, "stop-") || len(value) <= 5 {
			return errUsage
		}
		o.accepted = append(o.accepted, value)
		return nil
	})
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || o.dryRun && len(o.accepted) > 0 ||
		action != "upgrade" && action != "rollback" || role != "" && role != "worker" && role != "control-plane" ||
		role == "control-plane" && o.worker != "" {
		return o, fmt.Errorf("%w: 请核对 %s 参数和组件目标", errUsage, action)
	}
	if o.worker != "" {
		o.role = "worker"
	}
	if o.bindOnly && (o.dockerEngineID == "" || o.version != "" || o.source != "" || len(o.accepted) > 0) {
		return o, fmt.Errorf("%w: --bind-only 需要 --docker-engine-id，不能指定制品、版本或停机影响", errUsage)
	}
	if o.dockerEngineID != "" && (o.role != "worker" || o.worker == "") {
		return o, fmt.Errorf("%w: --docker-engine-id 需要指定单个 Worker 名称", errUsage)
	}
	return o, nil
}

func runUpgrade(role, action string, args []string) error {
	o, err := parseUpgradeOptions(role, action, args)
	if err != nil {
		return err
	}
	result, err := o.run(context.Background(), systemUpgradeRuntime())
	if err != nil {
		return err
	}
	return printUpgradeResult(result, o.json)
}

func executeUpgrade(role, action string, args []string) (upgradeResult, error) {
	o, err := parseUpgradeOptions(role, action, args)
	if err != nil {
		return upgradeResult{}, err
	}
	return o.run(context.Background(), systemUpgradeRuntime())
}

func printUpgradeResult(result upgradeResult, jsonOut bool) error {
	if jsonOut || result.DryRun {
		return printJSONValue(result)
	}
	for _, c := range result.Components {
		name := c.Role
		if c.NodeName != "" {
			name += "/" + c.NodeName
		}
		fmt.Printf("%s %s → %s\n", name, c.Previous, c.Version)
		if c.ResumeStep != "" {
			fmt.Println(c.ResumeStep)
		}
	}
	if result.BackupID != "" {
		fmt.Println("程序及配置备份", filepath.Join(result.Target, "backups", result.BackupID))
	}
	fmt.Println(result.Warning)
	return nil
}

// 每个组件按自己的锁定版本核对安装布局。定向切换后同一部署可以短暂混用多个版本。
func validateUpgradeLayout(root string, m *jmctlManifest) error {
	if m.DeploymentID != deploymentID(root) || m.Revision < 1 || (m.ServiceScope != "system" && m.ServiceScope != "user") {
		return errors.New("部署标识、修订号或服务范围不符")
	}
	for _, c := range m.Components {
		if !validInstallVersion(c.Version) || c.EmergencySHA256 != "" && (c.Role != "worker" || len(c.EmergencySHA256) != 64 || !isLowerHex(c.EmergencySHA256)) {
			return errors.New("组件版本或应急工具摘要无效")
		}
		p := InstallPlan{Root: root, Manifest: ArtifactManifest{Version: c.Version}}
		if err := p.validateLayout(&jmctlManifest{Components: []jmctlManifestComponent{c}}); err != nil {
			return err
		}
	}
	return nil
}

func upgradeEmergencySHA(c, tool jmctlManifestComponent) string {
	if c.EmergencySHA256 != "" {
		return c.EmergencySHA256
	}
	if c.Version == tool.Version {
		return tool.SHA256
	}
	return ""
}

func upgradeSelection(root string, m *jmctlManifest, role, worker string) ([]componentTarget, InstallMode, error) {
	if role == "" || role == "control-plane" || role == "cp" {
		if cp, ok := findManifestServiceComponent(m, "control-plane", ""); ok && cp.Managed {
			if err := validatePanelRoot(root); err != nil {
				return nil, "", err
			}
		}
	}
	if err := validateUpgradeLayout(root, m); err != nil {
		return nil, "", err
	}
	if role != "" {
		t, err := selectManifestComponent(root, m, role, worker)
		if err != nil {
			return nil, "", err
		}
		switch t.Role {
		case "control-plane":
			return []componentTarget{t}, InstallCP, nil
		case "worker":
			return []componentTarget{t}, InstallWorker, nil
		default:
			return nil, "", errors.New("未知升级目标")
		}
	}
	var targets []componentTarget
	var cp, workers bool
	for _, c := range m.Components {
		if !c.Managed || c.InstallPhase == "detached" || c.Role == "jmctl" {
			continue
		}
		t, err := selectManifestComponent(root, m, c.Role, c.NodeName)
		if err != nil {
			return nil, "", err
		}
		cp = cp || t.Role == "control-plane"
		workers = workers || t.Role == "worker"
		targets = append(targets, t)
	}
	slices.SortFunc(targets, func(a, b componentTarget) int { return strings.Compare(a.Role+"/"+a.Worker, b.Role+"/"+b.Worker) })
	switch {
	case cp && workers:
		return targets, InstallAll, nil
	case cp:
		return targets, InstallCP, nil
	case workers:
		return targets, InstallWorker, nil
	default:
		return nil, "", errors.New("未找到受管组件")
	}
}

func (o upgradeOptions) run(ctx context.Context, rt upgradeRuntime) (upgradeResult, error) {
	var result upgradeResult
	root, m, err := o.manifest()
	if err != nil {
		return result, err
	}
	if !o.dryRun {
		release, err := lockDeployment(root)
		if err != nil {
			return result, err
		}
		defer release()
		if err = checkUpgradeManifest(root, m); err != nil {
			return result, err
		}
	}
	targets, mode, err := upgradeSelection(root, m, o.role, o.worker)
	if err != nil {
		return result, fmt.Errorf("%w: %w", errRefused, err)
	}
	tool, err := selectManifestComponent(root, m, "jmctl", "")
	if err != nil {
		return result, err
	}
	if o.role == "" {
		targets = append(targets, tool)
	}
	if m.PendingUpgrade != nil {
		if o.dockerEngineID != "" {
			return result, fmt.Errorf("%w: 续办时不能重新指定引擎身份", errUsage)
		}
		return rt.resume(ctx, o, targets)
	}
	var artifacts map[string]PlannedArtifact
	var kind string
	if o.bindOnly {
		if len(targets) != 1 || targets[0].Role != "worker" || o.dockerEngineID == "" {
			return result, errUsage
		}
		kind, result.Version = "binding", targets[0].Component.Version
	} else if o.action == "upgrade" {
		input, err := openUpgradeSource(ctx, o.source, o.version, mode, false)
		if err != nil {
			return result, err
		}
		defer input.cleanup()
		artifacts, kind, result.Version = input.artifacts, input.kind, input.manifest.Version
	}
	result.SchemaVersion, result.Operation, result.Target, result.Revision, result.Warning = 1, o.action, root, m.Revision, upgradeWarning
	if o.bindOnly {
		result.Operation = "bind-docker-engine"
		result.Warning = "仅核实并登记 Docker 引擎，不下载制品、不切换版本、不启停服务。"
	}
	if last := m.LastOperation; last != nil && last.Phase == "partial" {
		result.Warning += " " + upgradeGapNotice(last.ID, last.AffectedWorker, last.DaemonGaps)
	}
	for _, t := range targets {
		if t.Role == "worker" {
			result.Warning += " 若节点管理 Docker 实例，升级前请确认宿主 Engine API 不低于 1.40。旧引擎只允许核对无关容器，发现管理记录或无法确认归属时仍会阻止停机。"
			break
		}
	}
	var changes []upgradeChange
	for _, t := range targets {
		change, err := rt.plan(ctx, t, tool.Component, artifacts, kind, o.dockerEngineID)
		if err != nil {
			return result, fmt.Errorf("%w: %s %s: %w", errRefused, t.Role, t.Worker, err)
		}
		result.Components = append(result.Components, change.upgradeComponentResult)
		if change.Changed {
			changes = append(changes, change)
		}
	}
	if len(changes) == 0 && o.action == "rollback" {
		return result, fmt.Errorf("%w: 未找到可回退的版本备份", errRefused)
	}
	if err := o.verifyPlan(&result); err != nil || o.dryRun {
		return result, err
	}
	if err = o.confirmImpacts(changes); err != nil {
		return result, err
	}
	if len(changes) == 0 && o.dockerEngineID != "" {
		if len(targets) != 1 || targets[0].Role != "worker" || result.Components[0].DockerEndpoint == "" {
			return result, errRefused
		}
		if err := checkUpgradeManifest(root, m); err != nil {
			return result, err
		}
		if _, err := verifyUpgradeEngine(ctx, targets[0], result.Components[0].DockerEndpoint, o.dockerEngineID, true); err != nil {
			return result, fmt.Errorf("%w: Docker 身份确认失败: %w", errRefused, err)
		}
	}
	if len(changes) == 0 {
		return result, nil
	}
	if err = checkUpgradeManifest(root, m); err != nil {
		return result, err
	}
	id := uuid.NewString()
	if err = prepareUpgradeFiles(root, id, changes); err != nil {
		return result, err
	}
	result.BackupID = id
	for i, change := range changes {
		if err = rt.apply(ctx, change, o.action, id); err != nil {
			if i > 0 {
				err = fmt.Errorf("%w: 前 %d 个组件已切换，后续暂停: %w", errPartial, i, err)
			}
			return result, fmt.Errorf("%s %s: %w。%s", change.Role, change.NodeName, err, upgradeWarning)
		}
	}
	return result, nil
}

func (o upgradeOptions) verifyPlan(result *upgradeResult) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	result.Fingerprint = fmt.Sprintf("%x", sha256.Sum256(raw))
	result.DryRun = o.dryRun
	if o.expected != "" && o.expected != result.Fingerprint {
		return fmt.Errorf("%w: 预览已变化，请重新核对", errRefused)
	}
	return nil
}

func checkUpgradeManifest(root string, m *jmctlManifest) error {
	current, err := loadJmctlManifest(root)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(current, m) {
		return fmt.Errorf("%w: 安装清单已改变，请重新核对", errRefused)
	}
	return nil
}

// 在第一个组件停机前确认整批影响。执行时仍将每个指纹交给当前 Worker 二次核验。
func (o upgradeOptions) confirmImpacts(changes []upgradeChange) error {
	accepted := map[string]bool{}
	for _, token := range o.accepted {
		accepted[token] = true
	}
	for _, change := range changes {
		impact := change.Impact
		if impact == nil {
			continue
		}
		if len(impact.Blocked) > 0 || len(impact.Fingerprint) <= 5 {
			return fmt.Errorf("%w: Worker %s 停机受阻 %s", errRefused, change.NodeName, strings.Join(impact.Blocked, "、"))
		}
		confirmed := accepted[impact.Fingerprint]
		delete(accepted, impact.Fingerprint)
		if confirmed || len(impact.Interruptions) == 0 {
			continue
		}
		if len(o.accepted) > 0 || o.json || !isInteractiveTerminal(os.Stdin) || !isInteractiveTerminal(os.Stdout) {
			return fmt.Errorf("%w: 请用 --dry-run 核对 Worker %s 的影响，再用 --accept-impact 确认", errRefused, change.NodeName)
		}
		fmt.Printf("Worker %s 将中断 %s，输入 yes 确认: ", change.NodeName, strings.Join(impact.Interruptions, "、"))
		var answer string
		if _, err := fmt.Fscanln(os.Stdin, &answer); err != nil || answer != "yes" {
			return errContinue
		}
	}
	if len(accepted) != 0 {
		return fmt.Errorf("%w: 停机影响或目标变化，请重新预览", errRefused)
	}
	return nil
}
