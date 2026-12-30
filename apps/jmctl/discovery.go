package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

type jmctlDeploymentCandidate struct {
	Root       string                     `json:"root"`
	Kind       string                     `json:"kind"`
	Managed    bool                       `json:"managed"`
	Deployment string                     `json:"deploymentId,omitempty"`
	Alias      string                     `json:"alias,omitempty"`
	Components []jmctlDiscoveredComponent `json:"components,omitempty"`
	Evidence   []string                   `json:"evidence,omitempty"`
	Conflicts  []string                   `json:"conflicts,omitempty"`
	Readable   bool                       `json:"readable"`
	Manifest   *jmctlManifest             `json:"-"`
}

type jmctlDiscoveredComponent struct {
	Role         string `json:"role"`
	NodeName     string `json:"nodeName,omitempty"`
	Config       string `json:"config,omitempty"`
	Program      string `json:"program,omitempty"`
	Managed      bool   `json:"managed"`
	InstallPhase string `json:"installPhase,omitempty"`
	Version      string `json:"version,omitempty"`
	record       *jmctlManifestComponent
}

type jmctlDiscoveryResult struct {
	Candidates []jmctlDeploymentCandidate `json:"candidates"`
	Warnings   []string                   `json:"warnings,omitempty"`
}

func discoverSelectedDeployments(root, deployment string) jmctlDiscoveryResult {
	var roots []string
	if root != "" {
		roots = []string{root}
	}
	result := discoverJmctlDeployments(roots)
	if deployment != "" {
		selected := result.Candidates[:0]
		for _, candidate := range result.Candidates {
			if candidate.Deployment == deployment {
				selected = append(selected, candidate)
			}
		}
		result.Candidates = selected
	}
	return result
}

// 显式给定目录时完全跳过全机服务、进程和其他约定目录。
// 发现仅收集定位依据。运行状态必须在选定组件并核验服务归属后查询。
func discoverJmctlDeployments(explicit []string) jmctlDiscoveryResult {
	roots := explicit
	var external []jmctlExternalEvidence
	if len(explicit) == 0 {
		roots = jmctlCandidateRoots()
		external = jmctlExternalDeploymentEvidence()
	}
	evidenceByRoot := map[string][]string{}
	for _, item := range external {
		roots = append(roots, item.Root)
		abs, err := filepath.Abs(item.Root)
		if err == nil {
			key := discoveryPathKey(abs)
			evidenceByRoot[key] = appendUniqueEvidence(evidenceByRoot[key], item.Evidence)
		}
	}
	result := jmctlDiscoveryResult{Candidates: []jmctlDeploymentCandidate{}}
	seen := map[string]bool{}
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		abs, err := filepath.Abs(root)
		if err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("忽略无法解析的目录 %q", root))
			continue
		}
		abs = filepath.Clean(abs)
		key := discoveryPathKey(abs)
		if seen[key] {
			continue
		}
		seen[key] = true
		candidate, ok := discoverJmctlRoot(abs)
		if ok {
			candidate.Evidence = appendUniqueEvidence(candidate.Evidence, evidenceByRoot[key]...)
			result.Candidates = append(result.Candidates, candidate)
		}
	}
	sort.Slice(result.Candidates, func(i, j int) bool {
		return discoveryPathKey(result.Candidates[i].Root) < discoveryPathKey(result.Candidates[j].Root)
	})
	// 被复制的清单即使各自更新过 installRoot，也不能据同一个部署标识选中服务。
	owners := map[string]*jmctlDeploymentCandidate{}
	for i := range result.Candidates {
		candidate := &result.Candidates[i]
		if candidate.Deployment == "" {
			continue
		}
		if prior := owners[candidate.Deployment]; prior != nil {
			for _, conflicted := range []*jmctlDeploymentCandidate{prior, candidate} {
				conflicted.Kind = "conflict"
				conflicted.Conflicts = appendUniqueEvidence(conflicted.Conflicts, "多个目录声明同一部署标识，请核对原安装目录")
			}
		} else {
			owners[candidate.Deployment] = candidate
		}
	}
	return result
}

func discoveryPathKey(path string) string {
	path = filepath.Clean(path)
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}

func appendUniqueEvidence(existing []string, values ...string) []string {
	seen := make(map[string]bool, len(existing)+len(values))
	for _, item := range existing {
		if strings.TrimSpace(item) != "" {
			seen[item] = true
		}
	}
	for _, item := range values {
		if item = strings.TrimSpace(item); item != "" && !seen[item] {
			existing = append(existing, item)
			seen[item] = true
		}
	}
	return existing
}

func jmctlCandidateRoots() []string {
	roots := indexedDeploymentRoots()
	if dir, err := defaultInstallRoot(); err == nil {
		roots = append(roots, dir)
	}
	if env := strings.TrimSpace(os.Getenv("JIANMANAGER_INSTALL_ROOT")); env != "" {
		roots = append(roots, env)
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		roots = append(roots, dir, filepath.Dir(dir))
		if installed, err := manifestRootFromEntry(exe); err == nil && installed != "" {
			roots = append(roots, installed)
		}
		if runtime.GOOS == "windows" {
			roots = append(roots, filepath.Join(dir, "jm"))
		}
	}
	if cwd, err := os.Getwd(); err == nil {
		roots = append(roots, cwd, filepath.Join(cwd, "jm"))
	}
	return roots
}

func discoverJmctlRoot(root string) (jmctlDeploymentCandidate, bool) {
	candidate := jmctlDeploymentCandidate{Root: root, Readable: true}
	info, err := os.Stat(root)
	if errors.Is(err, os.ErrPermission) {
		candidate.Kind, candidate.Readable = "conflict", false
		candidate.Conflicts = []string{"无权读取目标目录，请核对访问权限"}
		return candidate, true
	}
	if err != nil || !info.IsDir() {
		return candidate, false
	}
	manifest, err := loadJmctlManifest(root)
	if err == nil {
		candidate.Kind, candidate.Managed = "managed", true
		candidate.Manifest = manifest
		candidate.Deployment, candidate.Alias = manifest.DeploymentID, manifest.Alias
		candidate.Evidence = append(candidate.Evidence, jmctlManifestFile)
		seenUnits := map[string]bool{}
		for i := range manifest.Components {
			c := &manifest.Components[i]
			if c.Role != "control-plane" && c.Role != "worker" {
				continue
			}
			if c.Managed && c.ServiceName != "" {
				key := strings.ToLower(c.ServiceName)
				if seenUnits[key] {
					candidate.Kind = "conflict"
					candidate.Conflicts = appendUniqueEvidence(candidate.Conflicts, "多个组件声明同一服务，请核对清单")
				}
				seenUnits[key] = true
			}
			candidate.Components = append(candidate.Components, jmctlDiscoveredComponent{
				Role: c.Role, NodeName: c.NodeName, Config: c.ConfigPath, Program: c.ProgramPath,
				Managed: c.Managed && c.InstallPhase != "detached", InstallPhase: c.InstallPhase, Version: c.Version, record: c,
			})
		}
		return candidate, true
	}
	if !errors.Is(err, errJmctlManifestNotFound) {
		candidate.Kind = "conflict"
		candidate.Readable = !errors.Is(err, os.ErrPermission)
		candidate.Conflicts = append(candidate.Conflicts, "安装清单不可读或校验失败，请核对权限、格式与安装目录")
		candidate.Evidence = append(candidate.Evidence, jmctlManifestFile)
		return candidate, true
	}
	components := discoverJmctlComponents(root)
	if len(components) == 0 {
		return candidate, false
	}
	candidate.Kind, candidate.Managed = "legacy", false
	candidate.Components = components
	for _, c := range components {
		if c.Config != "" {
			candidate.Evidence = append(candidate.Evidence, c.Config)
		}
		if c.Program != "" {
			candidate.Evidence = append(candidate.Evidence, c.Program)
		}
	}
	candidate.Conflicts = append(candidate.Conflicts, "未发现 jmctl 安装清单，目标仅提供只读诊断")
	return candidate, true
}

func discoverJmctlComponents(root string) []jmctlDiscoveredComponent {
	var out []jmctlDiscoveredComponent
	add := func(role, node, rel string) {
		path := filepath.Join(root, rel)
		if !fileExists(path) {
			return
		}
		out = append(out, jmctlDiscoveredComponent{Role: role, NodeName: node, Config: filepath.ToSlash(rel)})
	}
	for _, rel := range []string{"etc/control-plane.yml", "cp/control-plane.yml", "control-plane.yml", "data/etc/control-plane.yml"} {
		add("control-plane", "", rel)
	}
	for _, rel := range []string{"etc/worker.yml", "worker.yml", "data/etc/worker.yml", "worker/worker.yml"} {
		add("worker", "", rel)
	}
	workers := filepath.Join(root, "workers")
	entries, err := os.ReadDir(workers)
	if err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			for _, cfg := range []string{"worker.yml", "etc/worker.yml"} {
				rel := filepath.Join("workers", entry.Name(), cfg)
				before := len(out)
				add("worker", entry.Name(), rel)
				if len(out) > before {
					break
				}
			}
		}
	}
	for _, role := range []string{"control-plane", "worker"} {
		folder := "cp"
		if role == "worker" {
			folder = "worker"
		}
		for _, rel := range []string{"bin/" + role + ".exe", "bin/" + role, folder + "/" + role + ".exe", folder + "/" + role, role + ".exe", role} {
			if !fileExists(filepath.Join(root, rel)) {
				continue
			}
			matched := false
			for i := range out {
				if out[i].Role == role && out[i].NodeName == "" {
					out[i].Program = filepath.ToSlash(rel)
					matched = true
					break
				}
			}
			if !matched {
				out = append(out, jmctlDiscoveredComponent{Role: role, Program: filepath.ToSlash(rel)})
			}
			break
		}
	}
	return out
}

func (c jmctlDeploymentCandidate) CanManage() bool {
	return c.Managed && c.Kind == "managed" && len(c.Conflicts) == 0
}

func selectJmctlCandidate(result jmctlDiscoveryResult, root string) (jmctlDeploymentCandidate, error) {
	if strings.TrimSpace(root) != "" {
		abs, err := filepath.Abs(root)
		if err != nil {
			return jmctlDeploymentCandidate{}, err
		}
		for _, c := range result.Candidates {
			if sameJmctlPath(c.Root, abs) {
				return c, nil
			}
		}
		return jmctlDeploymentCandidate{}, fmt.Errorf("未发现目标目录 %s", abs)
	}
	if len(result.Candidates) == 0 {
		return jmctlDeploymentCandidate{}, errors.New("未发现本机部署")
	}
	if len(result.Candidates) > 1 {
		var roots []string
		for _, c := range result.Candidates {
			roots = append(roots, c.Root)
		}
		return jmctlDeploymentCandidate{}, fmt.Errorf("发现多个部署，请指定 --dir：\n  %s", strings.Join(roots, "\n  "))
	}
	return result.Candidates[0], nil
}
