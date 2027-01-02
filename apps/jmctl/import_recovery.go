package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const importPendingDir = ".jmctl-import-pending"

// 先固定本次导入的来源、目标和制品，再记录完整暂存的内容。清单永远最后移动。
type pendingImport struct {
	Root, Destination, Version, Phase string
	ID, Artifacts                     string
	Apply                             bool
	Plan, Original                    string
	Digests                           map[string]string
}

func readPendingImport(root, dst string, apply bool) (*pendingImport, error) {
	dir := filepath.Join(dst, importPendingDir)
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if rejectInstallLinks(dir) != nil || checkBackupPrivate(dir) != nil {
		return nil, errJmctlManifestUnsafe
	}
	data, err := legacyRead(filepath.Join(dir, "plan.json"))
	phase := "publishing"
	if errors.Is(err, os.ErrNotExist) {
		phase = "preparing"
		data, err = legacyRead(filepath.Join(dir, "preparing.json"))
		if errors.Is(err, os.ErrNotExist) {
			// 首条记录原子落盘之前无法开始复制。仅允许空目录及未发布的写入临时文件，
			// 不把这些文件解释为计划，也不覆盖或清理。
			entries, err := os.ReadDir(dir)
			if err != nil {
				return nil, err
			}
			for _, e := range entries {
				n, ok := strings.CutPrefix(e.Name(), ".jmctl-state-")
				_, parseErr := strconv.ParseUint(n, 10, 32)
				info, statErr := e.Info()
				if !ok || parseErr != nil || statErr != nil || !info.Mode().IsRegular() || isInstallLink(info) {
					return nil, errJmctlManifestUnsafe
				}
			}
			return &pendingImport{Phase: "initializing"}, nil
		}
	}
	var rec pendingImport
	if err != nil || json.Unmarshal(data, &rec) != nil || rec.Root != root || rec.Destination != dst ||
		rec.Apply != apply || rec.Phase != phase || !validInstallVersion(rec.Version) {
		return nil, errors.New("未完成的导入记录与原目录、目标或服务注册选项不符")
	}
	if id, err := uuid.Parse(rec.ID); err != nil || id.String() != rec.ID {
		return nil, errJmctlManifestUnsafe
	}
	return &rec, nil
}

func (p *legacyPlan) beginImport(private string, install *InstallPlan) error {
	artifacts, err := json.Marshal(install.Manifest)
	if err != nil {
		return err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(artifacts))
	if p.pending == nil {
		if p.request.importStage == "" {
			if err := makeInstallPrivateDir(private); err != nil {
				return err
			}
		} else if current, err := readPendingImport(p.Root, p.Destination, p.Apply); err != nil || current == nil || current.Phase != "initializing" {
			return errJmctlManifestUnsafe
		}
		r := &pendingImport{Root: p.Root, Destination: p.Destination, Version: p.TargetVersion, ID: uuid.NewString(),
			Phase: "preparing", Apply: p.Apply, Plan: p.importFingerprint(), Artifacts: digest}
		data, err := json.Marshal(r)
		if err != nil {
			return err
		}
		if err := atomicWrite(filepath.Join(private, "preparing.json"), data, 0600); err != nil {
			return err
		}
		p.pending = r
		if err := syncRestoreDir(p.Destination); err != nil {
			return err
		}
		return syncRestoreDir(private)
	}
	if p.pending.Phase != "preparing" || p.pending.Artifacts != digest {
		return errors.New("原导入制品或阶段不符，拒绝续办")
	}
	ready := filepath.Join(private, "ready")
	if err := rejectInstallLinks(ready); err != nil {
		return err
	}
	if _, err := os.Lstat(ready); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	// 上次复制可能只完成了一部分，无法证明每个文件的归属。隔离后重建，不删除或覆盖。
	return publishInstallPath(ready, filepath.Join(private, "unfinished-"+uuid.NewString()), false)
}

func (p *legacyPlan) importFingerprint() string {
	data, _ := json.Marshal(struct {
		Parts               []legacyPart
		Source, Kind, Scope string
		Engine              string `json:"engine,omitempty"`
	}{p.Parts, p.request.Source, p.request.SourceType, p.Scope, p.dockerEngineID})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (r *pendingImport) marker() string {
	data, _ := json.Marshal(r)
	return fmt.Sprintf("%s\n%s\n%x\n", r.Destination, deploymentID(r.Destination), sha256.Sum256(data))
}

func (r *pendingImport) checkMarker(work string) (bool, error) {
	return r.markerExists(filepath.Join(work, legacyMarker))
}

func (r *pendingImport) markerExists(path string) (bool, error) {
	data, err := legacyRead(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || string(data) != r.marker() {
		return false, errors.New("旧部署导入标记不属于本次操作")
	}
	return true, nil
}

func (r *pendingImport) partialMarker(work string) string {
	return filepath.Join(work, legacyMarker+"."+r.ID+".partial")
}

func (r *pendingImport) markerPrefix(work string) ([]byte, error) {
	data, err := legacyRead(r.partialMarker(work))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !strings.HasPrefix(r.marker(), string(data)) {
		return nil, errors.New("原目录存在内容不符的导入临时标记")
	}
	return data, nil
}

func (r *pendingImport) publishMarker(work string) error {
	path := r.partialMarker(work)
	expected := r.marker()
	prefix, err := r.markerPrefix(work)
	if err != nil {
		return err
	}
	if prefix == nil {
		if err := writeNewServiceFile(path, []byte(expected), 0600); err != nil {
			return err
		}
	} else if len(prefix) < len(expected) {
		file, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0600)
		if err != nil {
			return err
		}
		info, err := file.Stat()
		if err != nil || info.Size() != int64(len(prefix)) || checkBackupHandle(file, info) != nil {
			_ = file.Close()
			return errJmctlManifestUnsafe
		}
		contents := make([]byte, len(prefix))
		if _, err := file.ReadAt(contents, 0); err != nil || !bytes.Equal(contents, prefix) {
			_ = file.Close()
			return errJmctlManifestUnsafe
		}
		if _, err = file.WriteString(expected[len(prefix):]); err == nil {
			err = file.Sync()
		}
		if err := errors.Join(err, file.Close()); err != nil {
			return err
		}
	}
	if ok, err := r.markerExists(path); err != nil || !ok {
		return errJmctlManifestUnsafe
	}
	return publishLegacyPart(path, filepath.Join(work, legacyMarker), false)
}

func (p *legacyPlan) importItems() []string {
	items := []string{"legacy-backup", installBinaryName("jmctl")}
	for _, part := range p.Parts {
		if part.Role == "worker" {
			items = append(items, "workers")
		} else {
			items = append(items, "cp")
		}
	}
	return append(items, "services", jmctlManifestFile)
}

func (p *legacyPlan) importLinks(base string) map[string]string {
	allowed := map[string]string{}
	for _, c := range p.Parts {
		if c.current != "" {
			work, _ := filepath.Rel(p.Root, c.work)
			version, _ := filepath.Rel(p.Root, c.current)
			allowed[filepath.Join(base, work, "current")] = filepath.Join(base, version)
		}
	}
	return allowed
}

func (p *legacyPlan) importDigest(base, item string) (string, error) {
	path := filepath.Join(base, item)
	var allowed map[string]string
	if item == "legacy-backup" {
		allowed = p.importLinks(path)
	}
	return copyLegacyTree(path, "", allowed, nil)
}

func (p *legacyPlan) stageImportPlan(install *InstallPlan, change *installChange, private, original string) error {
	stage := filepath.Join(private, "ready")
	for rel, file := range change.files {
		if filepath.Dir(rel) == "services" {
			if err := file.write(filepath.Join(stage, rel)); err != nil {
				return err
			}
		}
	}
	m := change.manifest
	now := time.Now().UTC()
	m.Revision = 1
	m.LastOperation = &jmctlManifestOperation{ID: m.DeploymentID + "-1", Kind: "import", Phase: "complete",
		Version: p.TargetVersion, SourceType: p.request.SourceType, StartedAt: now, UpdatedAt: now}
	if err := validateJmctlManifest(p.Destination, m); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := writeNewServiceFile(jmctlManifestPath(stage), append(data, '\n'), 0600); err != nil {
		return err
	}
	r := p.pending
	r.Phase, r.Original, r.Digests = "publishing", original, map[string]string{}
	for _, item := range p.importItems() {
		r.Digests[item], err = p.importDigest(stage, item)
		if err != nil {
			return err
		}
	}
	data, err = json.Marshal(r)
	if err != nil {
		return err
	}
	if err := syncInstallTree(private); err != nil {
		return err
	}
	if err := install.Request.lease.materialized(p.Destination); err != nil {
		return err
	}
	if entries, err := os.ReadDir(p.Destination); err != nil || len(entries) != 1 || entries[0].Name() != importPendingDir {
		return errors.New("新目录已发生变化，禁止发布")
	}
	if err := requireInstallAbsent(filepath.Join(private, "plan.json")); err != nil {
		return err
	}
	if err := atomicWrite(filepath.Join(private, "plan.json"), data, 0600); err != nil {
		return err
	}
	return syncRestoreDir(private)
}

// 确认旧树和已完成的每个目标都没有变化。禁止用日志中的自由路径指定文件。
func (p *legacyPlan) checkImport() error {
	r := p.pending
	items := p.importItems()
	if r.Plan != p.importFingerprint() || r.Phase == "publishing" && len(r.Digests) != len(items) {
		return errors.New("导入选项、原组件或制品来源已变化")
	}
	private := filepath.Join(p.Destination, importPendingDir)
	ready := filepath.Join(private, "ready")
	visible, err := os.ReadDir(p.Destination)
	if err != nil {
		return err
	}
	if rejectInstallLinks(ready) != nil {
		return errJmctlManifestUnsafe
	}
	if r.Phase == "preparing" {
		if len(visible) != 1 || visible[0].Name() != importPendingDir {
			return errors.New("导入暂存期间目标出现未登记内容")
		}
		for _, c := range p.Parts {
			if marked, err := r.checkMarker(c.work); err != nil || marked {
				return errors.New("暂存阶段禁止接管既有导入标记")
			}
		}
		return nil
	}
	staged, err := os.ReadDir(ready)
	if err != nil || len(visible)+len(staged) != len(items)+1 {
		return errors.New("暂存或目标目录出现未知内容")
	}
	reserved := map[string]bool{}
	for _, c := range p.Parts {
		marked, err := r.checkMarker(c.work)
		if err != nil || (!marked && len(visible) > 1) {
			return errors.New("原部署导入标记缺失或不符")
		}
		path, _ := filepath.Rel(p.Root, filepath.Join(c.work, legacyMarker))
		if marked {
			reserved[discoveryPathKey(path)] = true
		} else if partial, err := r.markerPrefix(c.work); err != nil {
			return err
		} else if partial != nil {
			temp, _ := filepath.Rel(p.Root, r.partialMarker(c.work))
			reserved[discoveryPathKey(temp)] = true
		}
	}
	if got, err := copyLegacyTree(p.Root, "", p.importLinks(p.Root), reserved); err != nil || got != r.Original {
		return errors.New("原部署文件已变化，拒绝续办")
	}
	for i, item := range items {
		from, to := filepath.Join(ready, item), filepath.Join(p.Destination, item)
		_, a := os.Lstat(from)
		_, b := os.Lstat(to)
		base := ready
		if i < len(visible)-1 && errors.Is(a, os.ErrNotExist) && b == nil {
			base = p.Destination
		} else if i < len(visible)-1 || a != nil || !errors.Is(b, os.ErrNotExist) {
			return errors.New("原子发布目标缺失或重复")
		}
		if got, err := p.importDigest(base, item); err != nil || got != r.Digests[item] {
			return fmt.Errorf("%s 导入内容已变化", item)
		}
	}
	return nil
}

func (p *legacyPlan) finishImport(lease *deploymentLease) error {
	if err := lease.materialized(p.Destination); err != nil {
		return err
	}
	for _, c := range p.Parts {
		marked, err := p.pending.checkMarker(c.work)
		if err != nil {
			return err
		}
		if !marked {
			if err := p.pending.publishMarker(c.work); err != nil {
				return err
			}
		}
	}
	private := filepath.Join(p.Destination, importPendingDir)
	ready := filepath.Join(private, "ready")
	for _, item := range p.importItems() {
		if err := lease.materialized(p.Destination); err != nil {
			return err
		}
		if item == jmctlManifestFile {
			// 清单生效之前再次核实新旧目录、全部标记和服务。发现漂移时保留待办。
			if err := p.checkImport(); err != nil {
				return fmt.Errorf("%w: %v", errRefused, err)
			}
			if err := p.offline(); err != nil {
				return fmt.Errorf("%w: %w", errRefused, err)
			}
		}
		src := filepath.Join(ready, item)
		if _, err := os.Lstat(src); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := publishLegacyPart(src, filepath.Join(p.Destination, item), false); err != nil {
			return fmt.Errorf("%w: 导入尚未完成，请用相同参数重试: %w", errPartial, err)
		}
	}
	p.Backup = filepath.Join(p.Destination, "legacy-backup")
	for _, path := range []string{ready, filepath.Join(private, "plan.json"), filepath.Join(private, "preparing.json")} {
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("%w: 清单已生效，导入记录清理失败: %w", errPartial, err)
		}
	}
	if entries, err := os.ReadDir(private); err == nil && len(entries) == 0 {
		return os.Remove(private)
	}
	archive := filepath.Join(p.Destination, ".jmctl-import-unfinished-"+p.pending.ID)
	p.Warnings = append(p.Warnings, "未核实的旧暂存文件已单独保留，请核对 "+archive)
	return publishInstallPath(private, archive, false)
}
