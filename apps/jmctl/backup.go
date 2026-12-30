package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"
)

const backupWarning = "快照含敏感数据，仅限本机私有存放，禁止共享或上传。不含游戏存档、外部数据库、外部 TLS 文件和一次性注册凭据。"

type backupRecord struct {
	Directory string    `json:"directory"`
	CreatedAt time.Time `json:"createdAt"`
	Kind      string    `json:"kind"`
	Version   string    `json:"version"`
	Count     int       `json:"fileCount"`
}

type backupManifest struct {
	backupRecord
	SchemaVersion int               `json:"schemaVersion"`
	DeploymentID  string            `json:"deploymentId"`
	Components    string            `json:"componentsSHA256"`
	Files         map[string]string `json:"files"`
}

type backupTarget struct {
	root, index, version, components string
	manifest                         *jmctlManifest
	services                         []componentTarget
	restoreFiles                     map[string]string
	restoreDirectory                 string
}

func runBackup(action string, args []string) error {
	if action == "backup" && len(args) > 0 && args[0] == "list" {
		action, args = "backup list", args[1:]
	}
	fs := newFlagSet(action)
	var selection targetSelection
	var from, output string
	var yes bool
	bindTargetValue(fs, "dir", "安装根", &selection.root)
	bindTargetValue(fs, "deployment", "已登记的部署标识", &selection.deployment)
	asJSON := fs.Bool("json", false, "以 JSON 输出结果")
	switch action {
	case "backup":
		bindTargetValue(fs, "output", "新建的本机私有快照目录", &output)
	case "restore":
		bindTargetValue(fs, "from", "本机快照目录", &from)
		fs.BoolVar(&yes, "yes", false, "保留原文件后恢复，默认仅预览")
	case "backup list":
	default:
		return errUsage
	}
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w: %w", errUsage, err)
	}
	if fs.NArg() != 0 || (action == "restore" && from == "") {
		return fmt.Errorf("%w: 请核对 %s 参数，恢复必须指定 --from", errUsage, action)
	}
	root, manifest, err := selection.manifest()
	if err != nil {
		return err
	}
	b := backupTarget{root: root, index: filepath.Join(root, ".jmctl", "backups"), manifest: manifest}
	var records []backupRecord
	var changes []string
	result := "ok"
	if action == "backup list" {
		records, err = b.list()
	} else {
		// 单部署非阻塞操作锁。持有至本次文件复制、复核或回退结束，不等待其他操作。
		acquire := lockDeployment
		if action == "restore" {
			acquire = lockDeploymentForRestore
		}
		unlock, e := acquire(root)
		if e != nil {
			return e
		}
		defer unlock()
		switch action {
		case "backup":
			if err = b.prepare(); err == nil {
				var m backupManifest
				m, err = b.capture(output, "backup")
				records = []backupRecord{m.backupRecord}
			}
		case "restore":
			if err = b.prepareComponents(); err == nil {
				if !yes {
					result = "preview"
				}
				records, changes, err = b.restore(from, yes)
			}
		}
	}
	if err != nil {
		if errors.Is(err, errPartial) {
			return err
		}
		return fmt.Errorf("%w: %w", errRefused, err)
	}
	if *asJSON {
		return printJSONValue(map[string]any{"schemaVersion": 1, "operation": action, "result": result, "target": root, "snapshots": records, "changes": changes, "warnings": []string{backupWarning}, "error": nil})
	}
	fmt.Println(backupWarning)
	if len(records) == 0 {
		fmt.Println("当前部署尚无本机快照")
	}
	for _, r := range records {
		fmt.Printf("%s  %s  %s  %d 个文件  %s\n", r.CreatedAt.Local().Format(time.RFC3339), r.Kind, r.Version, r.Count, r.Directory)
	}
	if action == "restore" {
		for _, change := range changes {
			fmt.Println(change)
		}
		switch {
		case len(changes) == 0:
			fmt.Println("快照校验通过，无需变更")
		case !yes:
			fmt.Println("仅预览，未写入。确认后追加 --yes，恢复前会保留当前文件。")
		default:
			fmt.Println("已恢复并复核文件，服务保持停止。恢复前快照见 before-restore。")
		}
	}
	return nil
}

func (b *backupTarget) prepare() error {
	if err := b.prepareComponents(); err != nil {
		return err
	}
	return b.checkStopped()
}

func (b *backupTarget) prepareComponents() error {
	b.restoreFiles = nil
	b.restoreDirectory = ""
	services, tool, err := repairTargets(b.root, b.manifest, "", "")
	if err != nil {
		return err
	}
	b.services, b.version = services, tool.Version
	if b.manifest.hasPendingOperation() {
		return errors.New("部署存在未完成的操作，请先核对")
	}
	// 只锁定组件、制品和面板绑定，不因调整开机策略或正常启停而使快照失效。
	stable := slices.Clone(b.manifest.Components)
	stable = slices.DeleteFunc(stable, func(c jmctlManifestComponent) bool {
		return !c.Managed || c.InstallPhase == "detached"
	})
	for i, c := range stable {
		if err := verifyExistingBinary(filepath.Join(b.root, c.ProgramPath), c.SHA256); err != nil {
			return err
		}
		stable[i].AutoStart, stable[i].DisableAutostart, stable[i].InstallPhase = false, false, ""
		stable[i].PreviousVersion = nil
		stable[i].SourceType = ""
		stable[i].Running = false
	}
	data, err := json.Marshal(stable)
	if err != nil {
		return err
	}
	b.components = fmt.Sprintf("%x", sha256.Sum256(data))
	return nil
}

func (b backupTarget) checkStopped() error {
	current, err := loadJmctlManifest(b.root)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(current, b.manifest) {
		return errors.New("安装清单已变化，请重新核对部署")
	}
	for _, t := range b.services {
		if err := b.checkComponentStopped(t); err != nil {
			return fmt.Errorf("无法确认组件停机，请先安全停止服务: %w", err)
		}
		if t.Role == "worker" {
			for _, name := range []string{"jmctl-enroll.token", "jmctl-enroll.token.inflight"} {
				if _, err := os.Lstat(filepath.Join(componentDataRoot(t), "etc", name)); !errors.Is(err, os.ErrNotExist) {
					return fmt.Errorf("Worker %s 注册结果尚待核对", t.Worker)
				}
			}
		}
	}
	return nil
}

// 仅文件缺失或现有 Worker 配置损坏时，按已登记的恢复源重试。权限、运行状态、注册冲突均不可放宽。
func (b backupTarget) checkComponentStopped(t componentTarget) error {
	err := checkRepairStopped(t)
	if len(b.restoreFiles) == 0 || (!errors.Is(err, os.ErrNotExist) && !errors.Is(err, errServiceWorkerConfig)) {
		return err
	}
	state, err := inspectRestoreService(context.Background(), t.Root, t.Component, b.restoreFiles, b.restoreDirectory)
	if err != nil {
		return err
	}
	if !state.Stopped {
		return fmt.Errorf("服务 %s 尚未停止，拒绝恢复", componentServiceUnit(t))
	}
	return checkUpgradeWorkerStopped(t)
}

// 部署 ID 是路径派生值。另在本次部署中保存私有摘要登记，快照自带的摘要不能作为信任依据。
func (b backupTarget) capture(output, kind string) (backupManifest, error) {
	m := backupManifest{SchemaVersion: 1, DeploymentID: b.manifest.DeploymentID, Components: b.components,
		backupRecord: backupRecord{CreatedAt: time.Now().UTC(), Kind: kind, Version: b.version}}
	if err := ensureBackupIndex(b.index); err != nil {
		return m, err
	}
	if output == "" {
		output = filepath.Join(b.index, kind+"-"+m.CreatedAt.Format("20060102T150405Z")+"-"+rand.Text()[:8])
	}
	dir, err := localSnapshotPath(output)
	if err != nil {
		return m, err
	}
	if pathWithinJmctlRoot(b.root, dir) && !sameJmctlPath(filepath.Dir(dir), b.index) {
		return m, errors.New("安装根内只允许在 .jmctl/backups 下创建独立快照")
	}
	if err := makeInstallPrivateDir(dir); err != nil {
		return m, fmt.Errorf("快照目录须为新目录，且父目录须存在: %w", err)
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.RemoveAll(dir)
		}
	}()
	if _, err := localSnapshotPath(dir); err != nil {
		return m, err
	}
	if err := checkBackupPrivate(dir); err != nil {
		return m, err
	}
	m.Directory = dir
	m.Files, err = b.collect(b.root, dir)
	if err != nil {
		return m, err
	}
	m.Count = len(m.Files)
	if kind == "backup" {
		if err := b.validateContents(dir); err != nil {
			return m, err
		}
	}
	if err := b.verifyFiles(b.root, m); err != nil {
		return m, err
	}
	if err := b.checkStopped(); err != nil {
		return m, err
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return m, err
	}
	if err := atomicWrite(filepath.Join(dir, "manifest.json"), raw, 0600); err != nil {
		return m, err
	}
	// 先确保持久化快照的所有层级，再登记摘要，避免中断只留下登记而没有原件。
	dirs := map[string]bool{dir: true, filepath.Dir(dir): true}
	for rel := range m.Files {
		for p := filepath.Dir(filepath.Join(dir, rel)); !dirs[p]; p = filepath.Dir(p) {
			dirs[p] = true
		}
	}
	for _, path := range slices.Backward(slices.Sorted(maps.Keys(dirs))) {
		if err := syncRestoreDir(path); err != nil {
			return m, err
		}
	}
	rec, err := json.Marshal(m.backupRecord)
	if err != nil {
		return m, err
	}
	if err := atomicWrite(b.receipt(raw), rec, 0600); err != nil {
		return m, err
	}
	for _, path := range []string{b.index, filepath.Dir(b.index), b.root} {
		if err := syncRestoreDir(path); err != nil {
			_ = os.Remove(b.receipt(raw))
			return m, err
		}
	}
	complete = true
	return m, nil
}

func (b backupTarget) receipt(raw []byte) string {
	return filepath.Join(b.index, fmt.Sprintf("%x.json", sha256.Sum256(raw)))
}

func (b backupTarget) list() ([]backupRecord, error) {
	records := []backupRecord{}
	if err := rejectInstallLinks(b.index); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(b.index)
	if errors.Is(err, os.ErrNotExist) {
		return records, nil
	}
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		digest, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || len(digest) != 64 || !isLowerHex(digest) {
			continue
		}
		raw, err := readBackupMetadata(filepath.Join(b.index, e.Name()))
		if err != nil {
			return nil, err
		}
		var r backupRecord
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, errors.New("本机快照登记损坏")
		}
		records = append(records, r)
	}
	slices.SortFunc(records, func(a, b backupRecord) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return records, nil
}

func (b backupTarget) loadSnapshot(from string) (backupManifest, error) {
	m, err := b.readSnapshot(from)
	if err != nil {
		return m, err
	}
	if m.Count == 0 {
		return m, errors.New("空快照不能作为恢复来源")
	}
	return m, b.validateContents(m.Directory)
}

// 恢复前可能已经存在损坏配置。核验原件时验证登记和全部文件，不能要求其内容本身已经修好。
func (b backupTarget) readSnapshot(from string) (backupManifest, error) {
	var m backupManifest
	dir, err := localSnapshotPath(from)
	if err != nil {
		return m, err
	}
	raw, err := readBackupMetadata(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(raw, &m); err != nil || m.SchemaVersion != 1 || m.Files == nil || m.Count != len(m.Files) || (m.Count == 0 && m.Kind != "before-restore") {
		return m, errors.New("快照清单损坏或格式不支持")
	}
	if m.DeploymentID != b.manifest.DeploymentID || m.Version != b.version || m.Components != b.components {
		return m, errors.New("快照与当前部署、版本或组件不符")
	}
	rec, err := readBackupMetadata(b.receipt(raw))
	expected, _ := json.Marshal(m.backupRecord)
	if err != nil || !bytes.Equal(rec, expected) || !sameJmctlPath(dir, m.Directory) {
		return m, errors.New("未找到匹配的本机快照登记，目录或摘要不符")
	}
	if err := b.verifyFiles(dir, m); err != nil {
		return m, err
	}
	return m, nil
}

func (b backupTarget) verifyFiles(dir string, m backupManifest) error {
	files, err := b.collect(dir, "")
	if err != nil {
		return err
	}
	if !maps.Equal(files, m.Files) {
		return errors.New("文件集合或 SHA-256 摘要变化，已取消操作")
	}
	return nil
}
