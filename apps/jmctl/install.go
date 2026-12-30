package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// InstallMode controls which release components are staged.
type InstallMode string

const (
	InstallAll    InstallMode = "all"
	InstallCP     InstallMode = "cp"
	InstallWorker InstallMode = "worker"
)

// InstallRequest 将本地目录、在线下载和离线包解压后的制品交给同一安装流程。
type InstallRequest struct {
	Source      string
	Destination string
	Mode        InstallMode
	WorkerName  string
	Replace     bool
	SourceType  string
	Options     InstallOptions
}

// InstallPlan contains validated artifacts. Planning has no filesystem side effects.
type InstallPlan struct {
	Request   InstallRequest
	Root      string
	Manifest  ArtifactManifest
	Artifacts []PlannedArtifact
}

type PlannedArtifact struct {
	Entry      ArtifactEntry
	SourcePath string
	TargetPath string
}

type InstallResult struct {
	Root         string           `json:"root"`
	Version      string           `json:"version"`
	Components   []InstalledEntry `json:"components"`
	Manifest     string           `json:"manifest"`
	ServicePlans []string         `json:"servicePlans,omitempty"`
}

type InstalledEntry struct {
	Role         string `json:"role"`
	Version      string `json:"version"`
	Path         string `json:"path"`
	SHA256       string `json:"sha256"`
	NodeName     string `json:"nodeName,omitempty"`
	InstallPhase string `json:"installPhase,omitempty"`
}

// PlanLocalInstall 在任何落盘前验证目标、平台、摘要、配置及旧部署归属。
func PlanLocalInstall(req InstallRequest) (*InstallPlan, error) {
	req.Source = strings.TrimSpace(req.Source)
	req.Destination = strings.TrimSpace(req.Destination)
	if req.Source == "" || req.Destination == "" {
		return nil, errors.New("安装需要 source 和 destination")
	}
	if req.Replace {
		return nil, errors.New("不允许覆盖受管文件，请使用 repair")
	}
	if req.SourceType == "" {
		req.SourceType = "local"
	}
	if req.Mode == "" {
		req.Mode = InstallAll
	}
	roles, err := releaseRoles(req.Mode)
	if err != nil {
		return nil, err
	}
	if req.WorkerName == "" && req.Mode == InstallAll {
		req.WorkerName = "default"
	}
	if req.Mode != InstallCP && !validWorkerName(req.WorkerName) {
		return nil, errors.New("Worker 名称无效")
	}
	root, err := filepath.Abs(req.Destination)
	if err != nil || filepath.Dir(root) == root || strings.ContainsAny(root, "\x00\r\n") {
		return nil, errors.New("安装根无效，不能安装到文件系统根目录")
	}
	if err := rejectInstallLinks(root); err != nil {
		return nil, err
	}
	req.Source, err = filepath.Abs(req.Source)
	if err != nil {
		return nil, err
	}
	manifest, err := LoadArtifactManifest(req.Source)
	if err != nil {
		return nil, err
	}
	p := &InstallPlan{Request: req, Root: root, Manifest: manifest}
	for _, role := range roles {
		entry, err := manifest.SelectArtifact(role, runtime.GOOS, runtime.GOARCH)
		if err != nil {
			return nil, err
		}
		source, err := VerifyArtifact(req.Source, entry)
		if err != nil {
			return nil, err
		}
		p.Artifacts = append(p.Artifacts, PlannedArtifact{Entry: entry, SourcePath: source, TargetPath: installTarget(root, req, entry)})
	}
	if _, err := p.prepare(); err != nil {
		return nil, err
	}
	return p, nil
}

func installBinaryName(role string) string {
	if runtime.GOOS == "windows" {
		return role + ".exe"
	}
	return role
}

func installTarget(root string, req InstallRequest, entry ArtifactEntry) string {
	name := installBinaryName(entry.Role)
	switch entry.Role {
	case "jmctl":
		return filepath.Join(root, name)
	case "control-plane":
		return filepath.Join(root, "cp", "versions", entry.Version, name)
	case "worker":
		return filepath.Join(root, "workers", req.WorkerName, "versions", entry.Version, name)
	}
	return ""
}

func (p *InstallPlan) component(a PlannedArtifact) jmctlManifestComponent {
	rel, _ := filepath.Rel(p.Root, a.TargetPath)
	c := jmctlManifestComponent{
		Role: a.Entry.Role, Version: a.Entry.Version, SHA256: a.Entry.SHA256, SourceType: p.Request.SourceType,
		ProgramPath: filepath.ToSlash(rel), Managed: true, InstallPhase: "installed",
	}
	prefix := "jianmanager-" + deploymentID(p.Root) + "-"
	switch c.Role {
	case "control-plane":
		c.ConfigPath, c.DataPath = "cp/control-plane.yml", "cp/data"
		c.ServiceName = prefix + "cp"
		c.DisableAutostart = p.Request.Options.NoAutostart
		c.AutoStart = !c.DisableAutostart
	case "worker":
		c.NodeName = p.Request.WorkerName
		c.ServiceName = prefix + "worker-" + c.NodeName
		c.ConfigPath = "workers/" + c.NodeName + "/worker.yml"
		c.DataPath = "workers/" + c.NodeName + "/data"
		c.InstallPhase = "pending-enrollment"
		c.DisableAutostart = p.Request.Options.NoAutostart
	}
	return c
}

type installChange struct {
	kind     string
	manifest *jmctlManifest
	settings installSettings
	add      []jmctlManifestComponent
	restored bool
	result   InstallResult
}

// 续办前连同本次未选中的组件一起复查布局，避免将其他部署的端口或配置当成可信来源。
func (p *InstallPlan) validateLayout(m *jmctlManifest) error {
	for _, c := range m.Components {
		if c.Version != p.Manifest.Version {
			return errors.New("只允许续装相同版本，禁止升级或回滚")
		}
		if (c.Role == "worker" && !validWorkerName(c.NodeName)) || (c.Role != "worker" && c.NodeName != "") {
			return fmt.Errorf("安装清单中的组件名称无效: %s", c.Role)
		}
		if c.GRPCBind != "" && (c.Role != "control-plane" || net.ParseIP(c.GRPCBind) == nil) {
			return errors.New("安装清单中的 gRPC 监听 IP 无效")
		}
		if c.Role == "jmctl" && (!c.Managed || c.InstallPhase == "detached") {
			return errors.New("根工具未受管，禁止接管")
		}
		existing := *p
		existing.Request.WorkerName = c.NodeName
		entry := ArtifactEntry{Role: c.Role, Version: c.Version}
		target := installTarget(p.Root, existing.Request, entry)
		if target == "" {
			return fmt.Errorf("安装清单中的组件不受支持: %s", c.Role)
		}
		expected := existing.component(PlannedArtifact{Entry: entry, TargetPath: target})
		if c.SHA256 == "" || c.ProgramPath != expected.ProgramPath || c.ConfigPath != expected.ConfigPath ||
			c.DataPath != expected.DataPath || c.ServiceName != expected.ServiceName || (!c.Managed && c.InstallPhase != "detached") {
			return fmt.Errorf("组件 %s 路径或归属不符，禁止接管", c.Role)
		}
	}
	return nil
}

func validateStableLayout(root string, m *jmctlManifest) error {
	if m.PendingUpgrade != nil {
		return errors.New("存在未完成的版本切换，请先完成升级或回滚")
	}
	return validateUpgradeLayout(root, m)
}

func (p *InstallPlan) prepare() (*installChange, error) {
	if p.Request.Replace || !validInstallVersion(p.Manifest.Version) || p.Request.Mode != InstallCP && !validWorkerName(p.Request.WorkerName) {
		return nil, errors.New("安装请求无效")
	}
	if err := rejectInstallLinks(jmctlManifestPath(p.Root)); err != nil {
		return nil, err
	}
	scope := p.Request.Options.Scope
	if !validPlatformServiceScope(runtime.GOOS, scope) {
		return nil, errors.New("当前平台不支持指定的服务范围")
	}
	m, err := loadJmctlManifest(p.Root)
	if errors.Is(err, errJmctlManifestNotFound) {
		files, err := os.ReadDir(p.Root)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if len(files) != 0 {
			return nil, errors.New("安装目录非空且没有受管清单，禁止覆盖已有部署")
		}
		if scope == "" {
			scope = "system"
		}
		m = &jmctlManifest{SchemaVersion: 1, DeploymentID: deploymentID(p.Root), InstallRoot: p.Root, ServiceScope: scope}
	} else if err != nil {
		return nil, err
	} else if err := validateStableLayout(p.Root, m); err != nil {
		return nil, err
	} else if scope != "" && scope != m.ServiceScope {
		return nil, errors.New("不能通过续装变更已有部署的服务范围")
	}
	change := &installChange{manifest: m, result: InstallResult{Root: p.Root, Version: p.Manifest.Version, Manifest: jmctlManifestPath(p.Root)}}
	if err := change.settings.resolve(p, m); err != nil {
		return nil, err
	}
	roles, err := releaseRoles(p.Request.Mode)
	if err != nil || len(roles) != len(p.Artifacts) {
		return nil, errors.New("安装计划与所选组件不符")
	}
	var tool jmctlManifestComponent
	for i, a := range p.Artifacts {
		entry, err := p.Manifest.SelectArtifact(roles[i], runtime.GOOS, runtime.GOARCH)
		if err != nil || entry != a.Entry || entry.Version != p.Manifest.Version ||
			a.TargetPath != installTarget(p.Root, p.Request, entry) || !pathWithin(p.Root, a.TargetPath) ||
			a.SourcePath != filepath.Join(p.Request.Source, filepath.FromSlash(entry.File)) {
			return nil, errors.New("安装计划与制品清单不一致")
		}
		c := p.component(a)
		c.ServiceScope = m.ServiceScope
		if c.Role == "worker" {
			c.EmergencySHA256 = p.Artifacts[0].Entry.SHA256
		}
		change.settings.configure(&c)
		var prior *jmctlManifestComponent
		for idx := range m.Components {
			cur := &m.Components[idx]
			if cur.Role == c.Role && cur.NodeName == c.NodeName {
				prior = cur
				break
			}
		}
		if prior != nil {
			if prior.ServiceScope != m.ServiceScope && !(prior.ServiceScope == "" && m.ServiceScope == "system") {
				return nil, errors.New("已有组件与部署的服务范围不一致")
			}
			// 定向升级后根工具可与所选组件不同版。续装只核验原入口，绝不替换它。
			if c.Role == "jmctl" && prior.Version != c.Version {
				c = *prior
			}
			if prior.Version != c.Version {
				return nil, fmt.Errorf("组件 %s 仅允许续装原版本，禁止升级或回滚", c.Role)
			}
			if prior.SHA256 != c.SHA256 || c.Role == "worker" && upgradeEmergencySHA(*prior, tool) != c.EmergencySHA256 {
				return nil, fmt.Errorf("组件 %s 的归属、路径或摘要不符，禁止覆盖", c.Role)
			}
			if err := change.settings.reuse(p, prior); err != nil {
				return nil, err
			}
			if prior.InstallPhase == "detached" {
				prior.Managed = true
				prior.InstallPhase = c.InstallPhase
				prior.DisableAutostart = prior.DisableAutostart || c.DisableAutostart
				prior.AutoStart = c.Role == "control-plane" && !prior.DisableAutostart
				if c.Role == "worker" && change.settings.hasIdentity {
					prior.InstallPhase = "enrolled"
					prior.AutoStart = !prior.DisableAutostart
				}
				change.restored = true
			}
			c = *prior
		} else {
			if c.Role == "jmctl" && m.Revision > 0 {
				return nil, errors.New("安装清单缺少根工具，拒绝接管")
			}
			target := a.TargetPath
			if c.Role != "jmctl" {
				version := tool.Version
				if cp, ok := findManifestServiceComponent(m, "control-plane", ""); ok && c.Role == "worker" {
					version = cp.Version
				}
				if c.Version != version {
					return nil, fmt.Errorf("新增组件 %s 需要与部署的目标版本 %s 一致", c.Role, version)
				}
				target = filepath.Dir(filepath.Join(p.Root, c.ConfigPath))
			}
			if err := requireInstallAbsent(target); err != nil {
				return nil, err
			}
			m.Components = append(m.Components, c)
			change.add = append(change.add, c)
		}
		if c.Role == "jmctl" {
			tool = c
		}
		change.result.Components = append(change.result.Components, InstalledEntry{Role: c.Role, NodeName: c.NodeName, InstallPhase: c.InstallPhase, Path: a.TargetPath, Version: c.Version, SHA256: c.SHA256})
	}
	return change, nil
}

func requireInstallAbsent(path string) error {
	if err := rejectInstallLinks(path); err != nil {
		return err
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return fmt.Errorf("拒绝覆盖现有文件或目录: %s", path)
	}
	return nil
}

// ExecuteLocalInstall 只发布本次新增的工具和组件目录，不替换已有程序或配置。服务由 apply 单独注册。
func ExecuteLocalInstall(p *InstallPlan) (InstallResult, error) {
	if p == nil || p.Root == "" || len(p.Artifacts) == 0 {
		return InstallResult{}, errors.New("安装计划为空")
	}
	change, err := p.prepare()
	if err != nil {
		return InstallResult{}, err
	}
	if len(change.add) == 0 && !change.restored {
		return change.result, nil
	}
	if err := os.MkdirAll(p.Root, 0o750); err != nil {
		return InstallResult{}, err
	}
	staging, err := os.MkdirTemp(p.Root, ".jmctl-staging-")
	if err != nil {
		return InstallResult{}, err
	}
	defer os.RemoveAll(staging)
	var publish []string
	for _, c := range change.add {
		var artifact PlannedArtifact
		for _, a := range p.Artifacts {
			if a.Entry.Role == c.Role {
				artifact = a
				break
			}
		}
		stagedProgram := filepath.Join(staging, c.ProgramPath)
		if err := stageInstallBinary(artifact.SourcePath, stagedProgram, c.SHA256); err != nil {
			return InstallResult{}, err
		}
		if c.Role == "jmctl" {
			publish = append(publish, c.ProgramPath)
			continue
		}
		if c.Role == "worker" {
			tool := p.Artifacts[0]
			emergency := filepath.Join(filepath.Dir(stagedProgram), "bin", installBinaryName("jmctl"))
			if err := stageInstallBinary(tool.SourcePath, emergency, c.EmergencySHA256); err != nil {
				return InstallResult{}, err
			}
		}
		if err := change.settings.write(staging, c); err != nil {
			return InstallResult{}, err
		}
		publish = append(publish, filepath.Dir(c.ConfigPath))
	}
	if err := change.commit(p, staging, publish); err != nil {
		return InstallResult{}, err
	}
	return change.result, nil
}

func (change *installChange) commit(p *InstallPlan, staging string, publish []string) (err error) {
	var created []string
	var cleanupDirs []string
	for _, name := range []string{"workers", "services"} {
		dir := filepath.Join(p.Root, name)
		if _, statErr := os.Lstat(dir); errors.Is(statErr, os.ErrNotExist) {
			cleanupDirs = append(cleanupDirs, dir)
		}
	}
	defer func() {
		if err == nil {
			return
		}
		for _, file := range change.result.ServicePlans {
			_ = os.Remove(file)
		}
		for _, rel := range created {
			if rollbackErr := os.Rename(filepath.Join(p.Root, rel), filepath.Join(staging, rel)); rollbackErr != nil {
				err = errors.Join(err, fmt.Errorf("回收本次安装的 %s 失败: %w", rel, rollbackErr))
			}
		}
		// 只移除本次创建的空目录，保留并发出现的任何文件。
		for _, dir := range cleanupDirs {
			if info, statErr := os.Lstat(dir); statErr == nil && info.IsDir() && !isInstallLink(info) {
				_ = os.Remove(dir)
			}
		}
	}()
	for _, rel := range publish {
		dst := filepath.Join(p.Root, rel)
		if err := requireInstallAbsent(dst); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
			return err
		}
		if err := os.Rename(filepath.Join(staging, rel), dst); err != nil {
			return fmt.Errorf("发布 %s 失败: %w", rel, err)
		}
		created = append(created, rel)
	}
	if len(change.add) > 0 {
		change.result.ServicePlans, err = WriteServiceRegistrationPlans(p.Root, change.add)
		if err != nil {
			return fmt.Errorf("写入服务注册计划失败: %w", err)
		}
	}
	m := change.manifest
	now := time.Now().UTC()
	m.Revision++
	kind := change.kind
	if kind == "" {
		kind = "install"
	}
	m.LastOperation = &jmctlManifestOperation{ID: fmt.Sprintf("%s-%d", m.DeploymentID, m.Revision), Kind: kind, Phase: "complete", Version: p.Manifest.Version, SourceType: p.Request.SourceType, StartedAt: now, UpdatedAt: now}
	if err := writeJmctlManifest(p.Root, m); err != nil {
		return fmt.Errorf("写入安装清单失败: %w", err)
	}
	return nil
}

func InstallFromSource(req InstallRequest) (InstallResult, error) {
	p, err := PlanLocalInstall(req)
	if err != nil {
		return InstallResult{}, err
	}
	return ExecuteLocalInstall(p)
}

// 预检结束后来源可能改变。只把本次实际写入的字节与锁定摘要一致的制品发布到目标目录。
func stageInstallBinary(src, dst, digest string) error {
	if err := rejectInstallLinks(src); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("制品不是普通文件")
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(out, h), in)
	if err := errors.Join(copyErr, out.Close()); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != digest {
		return fmt.Errorf("%s 制品摘要变化，已停止安装", filepath.Base(src))
	}
	return nil
}

func validWorkerName(name string) bool {
	if len(name) < 1 || len(name) > 32 || installDeviceName(name) {
		return false
	}
	for i, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || (r == '-' && i > 0 && i < len(name)-1) {
			continue
		}
		return false
	}
	return true
}

func deploymentID(root string) string {
	// Stable, local-only identifier. It is intentionally opaque and does not contain a machine name.
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(root))))
	return fmt.Sprintf("%x", sum[:8])
}
func atomicWrite(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".jmctl-state-")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
