package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	workerprocess "github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/internal/worker/register"
)

var publishLegacyPart = publishInstallPath

// 从备份构造新部署。只在两次核对源数据、一致性与停机状态后发布，最后一步由安装器提交清单。
func (p *legacyPlan) publish(install *InstallPlan) (err error) {
	change, err := install.prepare()
	if err != nil {
		return err
	}
	change.manifest.ImportedFrom = p.Root
	if change.manifest.Revision != 0 || len(change.add) != len(p.Parts)+1 {
		return errors.New("新目录已被占用")
	}
	if err = os.MkdirAll(p.Destination, 0700); err != nil {
		return err
	}
	if err := install.Request.lease.materialized(p.Destination); err != nil {
		return err
	}
	// 目标可能是独立挂载点。保留同卷暂存，先登记原计划，再复制文件。
	pending := filepath.Join(p.Destination, importPendingDir)
	if err := p.beginImport(pending, install); err != nil {
		return err
	}
	stage := filepath.Join(pending, "ready")
	if err = os.Mkdir(stage, 0700); err != nil {
		return err
	}
	const backupDir = "legacy-backup"
	backup := filepath.Join(stage, backupDir)
	if err = makeInstallPrivateDir(backup); err != nil {
		return err
	}
	allowed := p.importLinks(p.Root)
	fingerprint, err := copyLegacyTree(p.Root, backup, allowed, nil)
	if err != nil {
		return fmt.Errorf("备份中止，旧文件未改动: %w", err)
	}
	for i, a := range install.Artifacts {
		c := &change.add[i]
		program := filepath.Join(stage, c.ProgramPath)
		if err = stageInstallBinary(a.SourcePath, program, c.SHA256); err != nil {
			return err
		}
		if c.Role == "jmctl" {
			continue
		}
		part := p.Parts[i-1]
		if c.Role != part.Role || part.relativeData() != filepath.FromSlash(c.DataPath) {
			return errors.New("导入组件与安装计划不一致")
		}
		if c.Role == "worker" {
			tool := filepath.Join(filepath.Dir(program), "bin", installBinaryName("jmctl"))
			if err = stageInstallBinary(install.Artifacts[0].SourcePath, tool, c.EmergencySHA256); err != nil {
				return err
			}
			settings := installSettings{binding: part.binding}
			settings.configure(c)
			c.InstallPhase = "enrolled"
			change.manifest.Components[i] = *c
		}
		if err = part.stage(p, backup, stage, *c); err != nil {
			return err
		}
	}
	if again, err := copyLegacyTree(p.Root, "", allowed, nil); err != nil || again != fingerprint {
		return fmt.Errorf("%w: 备份期间原文件发生变化，请重新预览", errRefused)
	}
	if err = p.offline(); err != nil {
		return fmt.Errorf("%w: %w", errRefused, err)
	}
	if err := p.stageImportPlan(install, change, pending, fingerprint); err != nil {
		return err
	}
	return p.finishImport(install.Request.lease)
}

func (c *legacyPart) stage(plan *legacyPlan, backup, stage string, component jmctlManifestComponent) error {
	fromBackup := func(path string) string {
		rel, _ := filepath.Rel(plan.Root, path)
		return filepath.Join(backup, rel)
	}
	if err := verifyExistingBinary(fromBackup(c.Program), c.SHA256); err != nil {
		return err
	}
	data := filepath.Join(stage, c.relativeData())
	// 旧数据根中可能另存着同名历史库。备份完整保留，发布时主库和附属文件只取实际 DSN。
	reserved := make(map[string]bool)
	if c.Role == "worker" {
		reserved[discoveryPathKey(filepath.Join("var", "servers", workerprocess.DockerBindingFile))] = true
	} else {
		for _, suffix := range importDatabaseSuffixes {
			reserved[discoveryPathKey("jianmanager.db"+suffix)] = true
		}
	}
	if _, err := copyLegacyTree(fromBackup(c.Data), data, nil, reserved); err != nil {
		return err
	}
	if c.Role == "worker" {
		proof, err := plan.checkWorkerImport(*c)
		if err != nil {
			return err
		}
		dir := filepath.Join(data, "var", "servers")
		if err := normalizeImportedIndex(dir); err != nil {
			return err
		}
		if proof != "" {
			if err := atomicWrite(filepath.Join(dir, workerprocess.DockerBindingFile), []byte(proof), 0600); err != nil {
				return err
			}
		}
	}
	etc := filepath.Join(data, "etc")
	if err := os.MkdirAll(etc, 0700); err != nil {
		return err
	}
	if c.Role == "control-plane" {
		for _, suffix := range importDatabaseSuffixes {
			src := fromBackup(c.Database + suffix)
			if _, err := os.Stat(src); suffix != "" && errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err := copyLegacyFile(src, filepath.Join(data, "jianmanager.db"+suffix), nil); err != nil {
				return err
			}
		}
		for name, secret := range map[string][]byte{"jmctl-jwt.key": c.secret, "client-key-enc.key": c.clientKey, "ws-token-secret.key": c.wsSecret} {
			if len(secret) != 0 {
				if err := atomicWrite(filepath.Join(etc, name), secret, 0600); err != nil {
					return err
				}
			}
		}
	} else {
		if err := verifyExistingBinary(register.IdentityPath(etc), c.identityHash); err != nil {
			return err
		}
		if !c.ExistingBinding {
			binding := c.binding
			binding.BoundAt = time.Now().UTC()
			if err := register.SaveBinding(etc, binding); err != nil {
				return err
			}
		}
	}
	logs := filepath.Join(c.work, "logs")
	if info, err := os.Stat(fromBackup(logs)); err == nil && info.IsDir() && !sameJmctlPath(logs, c.Data) {
		if _, err = copyLegacyTree(fromBackup(logs), filepath.Join(filepath.Dir(data), "logs"), nil, nil); err != nil {
			return err
		}
	}
	for rel, path := range c.assets {
		target := filepath.Join(stage, rel)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		if err := copyLegacyFile(fromBackup(path), target, nil); err != nil {
			return err
		}
		if filepath.Base(target) == installBinaryName("mcbot") {
			if err := validateMcbotImage(target); err != nil {
				return err
			}
			if err := os.Chmod(target, 0700); err != nil {
				return err
			}
		}
	}
	return writeNewServiceFile(filepath.Join(stage, component.ConfigPath), c.config, 0600)
}

// 对每个文件流式计算摘要。备份前后按同样的顺序核对文件名、权限及内容，包括 SQLite WAL、SHM 与回滚日志。
func copyLegacyTree(src, dst string, allowed map[string]string, reserved map[string]bool) (string, error) {
	if err := rejectInstallLinks(src); err != nil {
		return "", err
	}
	h := sha256.New()
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil || !filepath.IsLocal(rel) {
			return errors.New("旧数据路径越界")
		}
		if len(reserved) != 0 && reserved[discoveryPathKey(rel)] {
			if !info.Mode().IsRegular() || isInstallLink(info) {
				return errors.New("导入保留位置被非普通文件占用")
			}
			return nil
		}
		target := ""
		if dst != "" {
			target = filepath.Join(dst, rel)
		}
		fmt.Fprintf(h, "%q %d\n", rel, info.Mode())
		if isInstallLink(info) {
			expected, ok := allowed[path]
			link, err := os.Readlink(path)
			if !ok || err != nil || !filepath.IsLocal(link) || !sameJmctlPath(filepath.Join(filepath.Dir(path), link), expected) {
				return fmt.Errorf("拒绝导入链接或重解析点: %s", path)
			}
			fmt.Fprintf(h, "%q\n", link)
			if target != "" {
				return os.Symlink(link, target)
			}
			return nil
		}
		if info.IsDir() {
			if target != "" {
				return os.MkdirAll(target, 0700)
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("拒绝导入特殊文件: %s", path)
		}
		return copyLegacyFile(path, target, h)
	})
	return fmt.Sprintf("%x", h.Sum(nil)), err
}

func copyLegacyFile(src, dst string, digest io.Writer) error {
	if err := rejectInstallLinks(src); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return errors.New("原文件状态异常")
	}
	h := sha256.New()
	var writer io.Writer = h
	var out *os.File
	if dst != "" {
		out, err = os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600|st.Mode().Perm()&0100)
		if err != nil {
			return err
		}
		writer = io.MultiWriter(out, h)
	}
	n, err := io.Copy(writer, in)
	if out != nil {
		if err == nil {
			err = out.Sync()
		}
		err = errors.Join(err, out.Close())
	}
	if err != nil {
		return err
	}
	if n != st.Size() {
		return errors.New("备份中文件长度变化")
	}
	if digest != nil {
		fmt.Fprintf(digest, "%x\n", h.Sum(nil))
	}
	if dst != "" {
		if err := os.Chtimes(dst, st.ModTime(), st.ModTime()); err != nil {
			return err
		}
	}
	return nil
}
