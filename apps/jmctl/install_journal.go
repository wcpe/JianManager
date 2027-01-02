package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// 续办保留非秘密选项，不保存凭据、私钥内容或临时解包目录。所有发布目标仍由组件重新计算。
type pendingInstall struct {
	Added int                 `json:"added"`
	Plan  string              `json:"plan"`
	Files map[string]string   `json:"files,omitempty"`
	Input *installResumeInput `json:"input,omitempty"`
}

type installResumeInput struct {
	Mode        InstallMode    `json:"mode"`
	Worker      string         `json:"worker,omitempty"`
	LocalSource string         `json:"localSource,omitempty"`
	Options     InstallOptions `json:"options"`
}

type installFile struct {
	source, digest string
	data           []byte
	mode           os.FileMode
	secret         bool
}

func installContent(data []byte, mode os.FileMode) installFile {
	return installFile{data: data, mode: mode, digest: fmt.Sprintf("%x", sha256.Sum256(data))}
}

// 重新按新增组件计算计划和端口，避免把尚未发布的文件当作已安装的组件读取。
func resetPendingPlan(m *jmctlManifest) error {
	pending, op := m.PendingInstall, m.LastOperation
	if op == nil || op.Kind != "install" || (op.Phase != "staging" && op.Phase != "publishing") ||
		m.Revision < 1 || pending.Added < 1 || pending.Added > len(m.Components) {
		return errors.New("安装续办记录无效，请核对清单")
	}
	if id, err := uuid.Parse(op.ID); err != nil || id.String() != op.ID {
		return errJmctlManifestUnsafe
	}
	m.Components = m.Components[:len(m.Components)-pending.Added]
	m.Revision--
	m.LastOperation, m.PendingInstall = nil, nil
	return nil
}

func (c *installChange) fingerprint(p *InstallPlan) (string, error) {
	// 在线取件与 full 每次使用不同的解包目录，只锁定制品摘要、来源类型及实际安装选项。
	req := p.Request
	req.Source, req.Destination = "", p.Root
	req.Options.Scope = c.manifest.ServiceScope
	data, err := json.Marshal([]any{req, c.manifest.Components, c.settings.cp, c.settings.worker, c.settings.botDigest})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

// 早期指纹保留用户输入的相对路径。仅恢复原参数拼写，绑定、配置和制品仍取本次实测值。
func (c *installChange) legacyFingerprint(p *InstallPlan) (string, error) {
	legacy := *p
	legacy.Request.Options = p.rawOptions
	return c.fingerprint(&legacy)
}

func (c *installChange) planFiles(p *InstallPlan) error {
	if p.snapshot == nil {
		if err := c.checkInitialRoot(p); err != nil {
			return err
		}
	}
	c.files = map[string]installFile{}
	for _, component := range c.add {
		for _, a := range p.Artifacts {
			if a.Entry.Role == component.Role {
				c.files[filepath.FromSlash(component.ProgramPath)] = installFile{source: a.SourcePath, digest: component.SHA256}
			}
		}
		if component.Role == "jmctl" {
			c.publish = append(c.publish, component.ProgramPath)
			continue
		}
		if component.Role == "worker" {
			path := filepath.Join(filepath.Dir(component.ProgramPath), "bin", installBinaryName("jmctl"))
			c.files[path] = installFile{source: p.Artifacts[0].SourcePath, digest: component.EmergencySHA256}
		}
		if err := c.settings.planConfig(c.files, component); err != nil {
			return err
		}
		c.publish = append(c.publish, filepath.Dir(component.ConfigPath))
		plan, err := BuildServiceRegistrationPlan(p.Root, component)
		if err != nil {
			return err
		}
		data, err := json.MarshalIndent(plan, "", "  ")
		if err != nil {
			return err
		}
		addService := func(name string, file installFile) {
			rel := filepath.Join("services", name)
			c.files[rel] = file
			c.publish = append(c.publish, rel)
			c.result.ServicePlans = append(c.result.ServicePlans, filepath.Join(p.Root, rel))
		}
		addService(plan.ServiceName+".json", installContent(append(data, '\n'), 0600))
		if plan.SystemdUnit != "" {
			addService(plan.ServiceName+".service", installContent([]byte(plan.SystemdUnit), 0644))
		}
	}
	if old := p.snapshot; old != nil && old.PendingInstall != nil {
		digest, err := c.fingerprint(p)
		if err != nil {
			return err
		}
		if old.PendingInstall.Input == nil && old.PendingInstall.Plan != digest {
			digest, err = c.legacyFingerprint(p)
			if err != nil {
				return err
			}
		}
		if len(c.add) != old.PendingInstall.Added || old.PendingInstall.Plan != digest ||
			!reflect.DeepEqual(c.manifest.Components, old.Components) ||
			old.LastOperation.Version != p.Manifest.Version || old.LastOperation.SourceType != p.Request.SourceType {
			return fmt.Errorf("%w: 安装参数、版本、来源或制品与未完成的计划不符", errRefused)
		}
		if old.LastOperation.Phase == "publishing" {
			return nil
		}
	}
	for _, rel := range c.publish {
		if err := requireInstallAbsent(filepath.Join(p.Root, rel)); err != nil {
			return err
		}
	}
	return nil
}

func initialInstallPrefix(plan string) string {
	return ".install-init-" + plan + "-"
}

// 首次清单自身也可能在写入途中断电。只容许同一安装计划的普通临时文件，
// 不读取为安装事实、不接管、不删除。无清单的旧目录及其他计划一律拒绝。
func (c *installChange) checkInitialRoot(p *InstallPlan) error {
	entries, err := os.ReadDir(p.Root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	digest, err := c.fingerprint(p)
	if err != nil {
		return err
	}
	prefix := initialInstallPrefix(digest)
	var legacyPrefix string
	if len(entries) > 0 && !reflect.DeepEqual(p.rawOptions, p.Request.Options) {
		sum, err := c.legacyFingerprint(p)
		if err != nil {
			return err
		}
		legacyPrefix = initialInstallPrefix(sum)
	}
	for _, entry := range entries {
		// 导入器已核对旧部署和该次导入的暂存记录。普通安装没有这项许可。
		if p.Request.importStage == ".jmctl-import-pending" && entry.Name() == p.Request.importStage && entry.IsDir() {
			dir := filepath.Join(p.Root, entry.Name())
			if rejectInstallLinks(dir) == nil && checkBackupPrivate(dir) == nil {
				continue
			}
		}
		suffix, match := strings.CutPrefix(entry.Name(), prefix)
		if !match && legacyPrefix != "" {
			suffix, match = strings.CutPrefix(entry.Name(), legacyPrefix)
		}
		_, parseErr := strconv.ParseUint(suffix, 10, 32)
		info, statErr := entry.Info()
		if !match || parseErr != nil || statErr != nil || !info.Mode().IsRegular() || isInstallLink(info) {
			return errors.New("安装目录非空且没有受管清单，禁止覆盖已有部署")
		}
	}
	return nil
}

func (c *installChange) checkpoint(p *InstallPlan, phase string, files map[string]string) error {
	if _, err := p.readSnapshot(); err != nil {
		return err
	}
	if p.snapshot == nil {
		if err := c.checkInitialRoot(p); err != nil {
			return err
		}
	}
	now := time.Now().UTC()
	manifest := *c.manifest
	manifest.Revision++
	op := jmctlManifestOperation{ID: uuid.NewString(), Kind: "install", Version: p.Manifest.Version, SourceType: p.Request.SourceType, StartedAt: now}
	if p.snapshot != nil && p.snapshot.PendingInstall != nil {
		op = *p.snapshot.LastOperation
	}
	op.Phase, op.UpdatedAt = phase, now
	manifest.LastOperation = &op
	if phase != "complete" {
		digest, err := c.fingerprint(p)
		if err != nil {
			return err
		}
		input := &installResumeInput{Mode: p.Request.Mode, Worker: p.Request.WorkerName, Options: p.Request.Options}
		input.Options.Scope = manifest.ServiceScope
		if p.Request.SourceType == "local" {
			input.LocalSource = p.Request.Source
		}
		manifest.PendingInstall = &pendingInstall{Added: len(c.add), Plan: digest, Files: files, Input: input}
	}
	if phase == "staging" && c.settings.bootstrap != nil {
		if err := storeGuidedMaterial(p.Root, manifest.PendingInstall.Plan, c.settings.bootstrap); err != nil {
			return err
		}
	}
	if err := writeManifestFile(p.Root, &manifest, p.snapshot == nil); err != nil {
		return err
	}
	if phase == "complete" && c.settings.bootstrap != nil && p.snapshot != nil && p.snapshot.PendingInstall != nil {
		if err := removeGuidedMaterial(p.Root, p.snapshot.PendingInstall.Plan); err != nil {
			return err
		}
	}
	p.snapshot = &manifest
	if phase == "staging" && p.Request.lease != nil {
		// 自选根在首次暂存前即可从其他工作目录发现。索引只提供线索，不授予操作权限。
		rememberDeployment(p.Root)
	}
	return nil
}

func (c *installChange) execute(p *InstallPlan) error {
	if len(c.add) == 0 {
		return c.checkpoint(p, "complete", nil)
	}
	if p.snapshot == nil || p.snapshot.PendingInstall == nil {
		// 已在预览后变化的原始制品不能留下待办。复制期间仍会逐件核对写入摘要。
		for _, a := range p.Artifacts {
			if err := verifyExistingBinary(a.SourcePath, a.Entry.SHA256); err != nil {
				return err
			}
		}
		if err := c.checkpoint(p, "staging", nil); err != nil {
			return err
		}
	}
	stage := filepath.Join(p.Root, ".jmctl-staging-"+p.snapshot.LastOperation.ID)
	if err := rejectInstallLinks(stage); err != nil {
		return err
	}
	if p.snapshot.LastOperation.Phase == "staging" {
		if err := c.stageFiles(p, stage); err != nil {
			return err
		}
	}
	if err := c.publishFiles(p, stage); err != nil {
		return err
	}
	return c.checkpoint(p, "complete", nil)
}

// 完成一次暂存后才允许发布。重进 staging 时复用已原子落盘的文件，尤其不能换掉已生成的密钥。
func (c *installChange) stageFiles(p *InstallPlan, stage string) error {
	if err := ensureInstallDir(stage); err != nil {
		return err
	}
	for _, a := range c.add {
		if a.DataPath == "" {
			continue
		}
		etc := filepath.Join(stage, a.DataPath, "etc")
		if err := rejectInstallLinks(etc); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(etc), 0700); err != nil {
			return err
		}
		if err := ensureInstallDir(etc); err != nil {
			return err
		}
	}
	hashes := make(map[string]string, len(c.files))
	for _, rel := range slices.Sorted(maps.Keys(c.files)) {
		f := c.files[rel]
		path, err := jmctlSafePath(stage, rel)
		if err != nil {
			return err
		}
		if _, err = os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			if err = f.write(path); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		key, err := f.check(path, "")
		if err != nil {
			return err
		}
		hashes[rel] = key
	}
	if err := syncInstallTree(stage); err != nil {
		return err
	}
	return c.checkpoint(p, "publishing", hashes)
}

func ensureInstallDir(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return makeInstallPrivateDir(path)
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || isInstallLink(info) || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return errJmctlManifestUnsafe
	}
	return nil
}

func (f installFile) write(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
		return err
	}
	tmp := path + ".partial"
	if err := rejectInstallLinks(tmp); err != nil {
		return err
	}
	if info, err := os.Lstat(tmp); err == nil {
		if !info.Mode().IsRegular() {
			return errJmctlManifestUnsafe
		}
		if err := os.Remove(tmp); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if f.source != "" {
		if err := stageInstallBinary(f.source, tmp, f.digest); err != nil {
			return err
		}
	} else {
		if f.secret {
			secret := make([]byte, 32)
			if _, err := rand.Read(secret); err != nil {
				return err
			}
			f.data = []byte(hex.EncodeToString(secret))
			defer clear(f.data)
		}
		if err := writeNewServiceFile(tmp, f.data, f.mode); err != nil {
			return err
		}
	}
	if err := requireInstallAbsent(path); err != nil {
		return err
	}
	return publishInstallPath(tmp, path, false)
}

func (f installFile) check(path, expected string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || isInstallLink(info) {
		return "", fmt.Errorf("%w: 暂存文件缺失或类型错误 %s", errRefused, path)
	}
	if f.secret {
		if info.Size() != 64 || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
			return "", errors.New("面板密钥格式或权限异常")
		}
		key, err := os.ReadFile(path)
		defer clear(key)
		if err != nil || !isLowerHex(string(key)) {
			return "", errors.New("面板密钥格式无效")
		}
	}
	got, _, err := sha256File(path)
	if err != nil {
		return "", err
	}
	if expected != "" && got != expected || !f.secret && got != f.digest {
		return "", fmt.Errorf("%w: 安装文件摘要已改变 %s", errRefused, path)
	}
	return got, nil
}

// 每个目标必须恰有一份，或在暂存目录，或已原子发布。先检查全批，再移动余项。
func (c *installChange) publishFiles(p *InstallPlan, stage string) error {
	hashes := p.snapshot.PendingInstall.Files
	if len(hashes) != len(c.files) {
		return errors.New("安装文件清单不完整")
	}
	var todo []string
	for _, rel := range c.publish {
		base := stage
		src, err := jmctlSafePath(stage, rel)
		if err != nil {
			return err
		}
		dst, err := jmctlSafePath(p.Root, rel)
		if err != nil {
			return err
		}
		if _, err := os.Lstat(src); errors.Is(err, os.ErrNotExist) {
			base = p.Root
		} else if err != nil {
			return err
		} else {
			if err := requireInstallAbsent(dst); err != nil {
				return err
			}
			todo = append(todo, rel)
		}
		if err := c.checkPublication(base, rel, hashes); err != nil {
			return err
		}
	}
	if _, err := p.readSnapshot(); err != nil {
		return err
	}
	for _, rel := range todo {
		dst := filepath.Join(p.Root, rel)
		if err := requireInstallAbsent(dst); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0750); err != nil {
			return err
		}
		if err := publishInstallPath(filepath.Join(stage, rel), dst, false); err != nil {
			return fmt.Errorf("发布 %s 失败: %w", rel, err)
		}
	}
	// 不递归删除，意外出现的文件一律保留。
	for _, rel := range []string{"workers", "services", ""} {
		dir := filepath.Join(stage, rel)
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.IsDir() || isInstallLink(info) {
			return errJmctlManifestUnsafe
		}
		err = os.Remove(dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (c *installChange) checkPublication(base, rel string, hashes map[string]string) error {
	want := map[string]bool{}
	for path := range c.files {
		if path == rel || pathWithinJmctlRoot(filepath.Join(base, rel), filepath.Join(base, path)) {
			if len(hashes[path]) != 64 {
				return errors.New("安装文件缺少摘要")
			}
			want[path] = true
		}
	}
	for _, a := range c.add {
		if a.DataPath != "" && filepath.Dir(a.ConfigPath) == rel {
			etc := filepath.Join(base, a.DataPath, "etc")
			if err := rejectInstallLinks(etc); err != nil {
				return err
			}
			info, err := os.Stat(etc)
			if err != nil || !info.IsDir() {
				return errors.New("安装凭据目录缺失")
			}
		}
	}
	err := filepath.WalkDir(filepath.Join(base, rel), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if isInstallLink(info) {
			return errJmctlManifestUnsafe
		}
		if info.IsDir() {
			return nil
		}
		name, err := filepath.Rel(base, path)
		if err != nil || !want[name] {
			return fmt.Errorf("%w: 未登记的安装文件 %s", errRefused, path)
		}
		delete(want, name)
		_, err = c.files[name].check(path, hashes[name])
		return err
	})
	if err != nil {
		return err
	}
	if len(want) != 0 {
		return errors.New("安装文件缺失，无法核实续办目标")
	}
	return nil
}
