package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/wcpe/JianManager/internal/version"
	"github.com/wcpe/JianManager/internal/worker/register"
)

// 预览只暴露定位与身份状态。配置正文、JWT 和节点凭据不能进入操作回执。
type legacyPart struct {
	Role            string `json:"role"`
	Program         string `json:"program"`
	SHA256          string `json:"sha256"`
	Version         string `json:"version,omitempty"`
	Config          string `json:"config"`
	Data            string `json:"data"`
	Database        string `json:"database,omitempty"`
	KeySource       string `json:"keySource,omitempty"`
	Worker          string `json:"worker,omitempty"`
	ControlPlane    string `json:"controlPlane,omitempty"`
	ExistingBinding bool   `json:"existingBinding,omitempty"`
	work            string
	current         string
	config          []byte
	secret          []byte
	clientKey       []byte
	wsSecret        []byte
	binding         register.Binding
	assets          map[string]string
	identityHash    string
}

type legacyPlan struct {
	SchemaVersion  int          `json:"schemaVersion"`
	Operation      string       `json:"operation"`
	Root           string       `json:"root"`
	Destination    string       `json:"destination"`
	Parts          []legacyPart `json:"components"`
	TargetVersion  string       `json:"targetVersion"`
	Scope          string       `json:"scope"`
	Apply          bool         `json:"apply"`
	Result         string       `json:"result"`
	Backup         string       `json:"backup,omitempty"`
	Next           string       `json:"nextAction"`
	Recovery       string       `json:"recovery"`
	Warnings       []string     `json:"warnings"`
	request        InstallRequest
	pending        *pendingImport
	dockerEngineID string
}

func defaultImportDestination(legacyDir string) string {
	return filepath.Clean(legacyDir) + "-managed"
}

func runImport(args []string) error {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var dir, dest, source, engineID string
	bindTargetValue(fs, "docker-engine-id", "核实旧节点的 Docker 守护进程 ID", &engineID)
	bindTargetValue(fs, "dir", "旧目录", &dir)
	bindTargetValue(fs, "destination", "新目录", &dest)
	bindTargetValue(fs, "source", "本机制品目录", &source)
	yes := fs.Bool("yes", false, "已停用旧启动方式，确认导入")
	preview := fs.Bool("dry-run", false, "只读预览")
	jsonOut := fs.Bool("json", false, "JSON 回执")
	apply := fs.Bool("apply", false, "注册服务，保持手动启动")
	if err := fs.Parse(args); err != nil || dir == "" || fs.NArg() != 0 {
		return fmt.Errorf("%w: import --dir 旧目录 [--destination 新目录] [--source 制品目录] [--docker-engine-id ID] [--yes] [--dry-run] [--apply] [--json]", errUsage)
	}
	if source != "" && hasEmbeddedSource() {
		return fmt.Errorf("%w: full 仅支持内嵌制品", errUsage)
	}
	p, err := planLegacyImportWithEngine(dir, dest, source, *apply, engineID)
	if err != nil {
		return fmt.Errorf("%w: %w", errRefused, err)
	}
	if *yes && !*preview {
		if err := p.execute(); err != nil {
			return err
		}
	}
	return p.print(*jsonOut)
}

func (p *legacyPlan) print(jsonOut bool) error {
	var blocked error
	if p.Result == "preview" {
		if err := p.offline(); err != nil {
			p.Result = "blocked"
			p.Warnings = append(p.Warnings, err.Error())
			blocked = errors.Join(errReported, errRefused)
		}
	}
	if jsonOut {
		return errors.Join(blocked, printJSONValue(p))
	}
	fmt.Printf("旧目录 %s\n新目录 %s\n目标版本 %s · %s · %s\n", p.Root, p.Destination, p.TargetVersion, p.Scope, p.Result)
	for _, c := range p.Parts {
		fmt.Printf("%s %s\n原程序 %s %s (SHA-256 %s)\n配置 %s\n数据 %s\n", c.Role, c.Worker, c.Program, c.Version, c.SHA256, c.Config, c.Data)
		if c.Database != "" {
			fmt.Printf("SQLite 及附属文件 %s，保留原密钥 (%s)\n", c.Database, c.KeySource)
		} else {
			fmt.Printf("保留节点身份和原面板 %s，已有绑定 %t\n", c.ControlPlane, c.ExistingBinding)
		}
	}
	for _, msg := range p.Warnings {
		fmt.Println(msg)
	}
	if p.Backup != "" {
		fmt.Println("私有备份", p.Backup)
	}
	fmt.Println(p.Recovery)
	fmt.Println(p.Next)
	return blocked
}

func planLegacyImport(dir, dest, source string, apply bool) (*legacyPlan, error) {
	return planLegacyImportWithEngine(dir, dest, source, apply, "")
}

func planLegacyImportWithEngine(dir, dest, source string, apply bool, engineID string) (*legacyPlan, error) {
	root, err := filepath.Abs(dir)
	if err != nil || filepath.Dir(root) == root || strings.ContainsAny(root, "\r\n\x00") {
		return nil, errors.New("旧目录无效")
	}
	if dest == "" {
		dest = defaultImportDestination(root)
	}
	dst, err := filepath.Abs(dest)
	if err != nil || filepath.Dir(dst) == dst || strings.ContainsAny(dst, "\r\n\x00") || pathWithinJmctlRoot(root, dst) || pathWithinJmctlRoot(dst, root) {
		return nil, errors.New("新旧目录必须独立，不能互相包含")
	}
	for _, path := range []string{root, dst} {
		if err := rejectInstallLinks(path); err != nil {
			return nil, err
		}
		for dir := path; filepath.Dir(dir) != dir; dir = filepath.Dir(dir) {
			if _, err := os.Lstat(jmctlManifestPath(dir)); !errors.Is(err, os.ErrNotExist) {
				return nil, errors.New("目录已有受管清单或归属无法确认，禁止重复导入")
			}
		}
	}
	pending, err := readPendingImport(root, dst, apply)
	if err != nil {
		return nil, err
	}
	initializing := pending != nil && pending.Phase == "initializing"
	if entries, err := os.ReadDir(dst); pending == nil && len(entries) != 0 || initializing && len(entries) != 1 || (err != nil && !errors.Is(err, os.ErrNotExist)) {
		return nil, errors.New("新目录不为空或不可读，不能覆盖")
	}
	p := &legacyPlan{SchemaVersion: 1, Operation: "import", Root: root, Destination: dst, Result: "preview", Apply: apply, Scope: defaultServiceScope(),
		TargetVersion: version.Version,
		Recovery:      "恢复前先停用并注销新服务，核对首次启动后的数据变化。旧程序与配置保留在原目录，不能同时启用两套部署。",
		Next:          "停服并禁用旧服务、启动脚本与计划任务后，用相同参数加 --yes 确认。",
		Warnings:      []string{"完整备份原目录，再复制数据、存档与日志到新目录。面板首次启动可能迁移数据库。外部绝对路径仍指向原位置，请另行备份。"},
	}
	if apply {
		p.Warnings = append(p.Warnings, "注册手动启动服务，不会启动进程或启用开机启动。")
	}
	r := InstallRequest{Source: source, Destination: dst, WorkerName: "default", SourceType: "local", Options: InstallOptions{NoAutostart: true, Scope: p.Scope}}
	if initializing {
		r.importStage = importPendingDir
		pending = nil
	}
	if source == "" {
		r.SourceType = "online"
		if hasEmbeddedSource() {
			r.SourceType = "offline"
		}
	}
	for _, role := range []string{"control-plane", "worker"} {
		c, err := findLegacyPart(root, role, pending)
		if err != nil {
			return nil, err
		}
		if c == nil {
			continue
		}
		if err := c.prepare(root, dst, &r); err != nil {
			return nil, err
		}
		p.Parts = append(p.Parts, *c)
	}
	if len(p.Parts) == 0 {
		return nil, errors.New("未识别旧面板或节点的配置与程序")
	}
	if len(p.Parts) == 2 {
		a, b := p.Parts[0].Data, p.Parts[1].Data
		if pathWithinJmctlRoot(a, b) || pathWithinJmctlRoot(b, a) {
			return nil, errors.New("面板与节点数据根重叠，无法安全分离密钥和身份")
		}
		if err := checkImportDatabaseSeparation(p.Parts[0].Database, &p.Parts[1]); err != nil {
			return nil, err
		}
		r.Mode = InstallAll
	} else if p.Parts[0].Role == "worker" {
		r.Mode = InstallWorker
	} else {
		r.Mode = InstallCP
	}
	if engineID != "" && r.Mode == InstallCP {
		return nil, errors.New("--docker-engine-id 只适用于含 Worker 的旧部署")
	}
	p.dockerEngineID = engineID
	p.request = r
	if pending != nil {
		p.pending = pending
		p.TargetVersion = pending.Version
		if err := p.checkImport(); err != nil {
			return nil, err
		}
		if pending.Phase == "preparing" {
			p.request.importStage = importPendingDir
			p.Warnings = append(p.Warnings, "上次暂存未完成，确认后重新复制原目录，保留未核实的临时文件。")
		} else {
			p.Warnings = append(p.Warnings, "检测到未完成的导入，已复核原目录、标记和已发布内容，确认后仅补齐剩余步骤。")
		}
	} else if source != "" {
		plan, err := PlanLocalInstall(r)
		if err != nil {
			return nil, err
		}
		p.TargetVersion = plan.Manifest.Version
	}
	return p, nil
}

func (p *legacyPlan) offline() error {
	if err := checkLegacyOffline(p.Root); err != nil {
		return err
	}
	for _, c := range p.Parts {
		if c.Role == "worker" {
			if _, err := p.checkWorkerImport(c); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *legacyPlan) execute() error {
	// 先旧后新，均为非阻塞部署操作锁，持有至文件发布及可选注册结束。不同安装根互不等待。
	releaseOld, err := lockDeployment(p.Root)
	if err != nil {
		return err
	}
	defer releaseOld()
	lease, err := acquireDeploymentLease(p.Destination, "")
	if err != nil {
		return err
	}
	defer lease.release()
	if err := p.offline(); err != nil {
		return fmt.Errorf("%w: %w", errRefused, err)
	}
	if p.pending != nil && p.pending.Phase == "publishing" {
		current, err := planLegacyImportWithEngine(p.Root, p.Destination, p.request.Source, p.Apply, p.dockerEngineID)
		if err != nil || !reflect.DeepEqual(current, p) {
			return fmt.Errorf("%w: 续办计划已变化，请重新核对", errRefused)
		}
		if err := p.finishImport(lease); err != nil {
			return err
		}
		rememberDeployment(p.Destination)
		p.Result = "ok"
		return p.registration()
	}
	req := p.request
	req.lease = lease
	source, cleanup, err := prepareUpgradeSource(context.Background(), req.Source, p.TargetVersion, req.Mode)
	if err != nil {
		return err
	}
	defer cleanup()
	req.Source = source
	install, err := PlanLocalInstall(req)
	if err != nil {
		return fmt.Errorf("%w: %w", errRefused, err)
	}
	if install.Manifest.Version != p.TargetVersion {
		return fmt.Errorf("%w: 目标版本已变化，需重新确认", errRefused)
	}
	current, err := planLegacyImportWithEngine(p.Root, p.Destination, p.request.Source, p.Apply, p.dockerEngineID)
	if err != nil || !reflect.DeepEqual(current, p) {
		return fmt.Errorf("%w: 导入计划已变化，请重新核对", errRefused)
	}
	if err := p.publish(install); err != nil {
		return err
	}
	rememberDeployment(p.Destination)
	p.Result = "ok"
	return p.registration()
}

// 只注册手动服务。多组件注册失败时只撤回本次新建并确认停止的服务，保留文件用于续办。
var applyImportService = ApplyManagedService

func (p *legacyPlan) registration() error {
	var created []ServiceApplyRequest
	var next []string
	for _, c := range p.Parts {
		role, worker := "cp", ""
		if c.Role == "worker" {
			role = "worker"
			worker = " --name " + c.Worker
		}
		if !p.Apply {
			next = append(next, fmt.Sprintf("jmctl %s apply --dir %q%s", role, p.Destination, worker))
			continue
		}
		err := p.offline()
		req := ServiceApplyRequest{Root: p.Destination, Role: c.Role, Worker: c.Worker, Action: ServiceApplyActionApply}
		if err == nil {
			var res ServiceApplyResult
			res, err = applyImportService(context.Background(), req)
			if err == nil && res.Changed {
				created = append(created, req)
			}
		}
		if err != nil {
			for i := len(created) - 1; i >= 0; i-- {
				undo := created[i]
				undo.Action = ServiceApplyActionRemove
				_, rollbackErr := applyImportService(context.Background(), undo)
				err = errors.Join(err, rollbackErr)
			}
			return fmt.Errorf("%w: 导入已完成，原服务须保持禁用。核对 %s 后按组件执行 apply 续办，私有备份 %s。%w", errPartial, p.Destination, p.Backup, err)
		}
		next = append(next, fmt.Sprintf("jmctl %s start --dir %q%s", role, p.Destination, worker))
	}
	p.Next = strings.Join(next, "\n")
	return nil
}
