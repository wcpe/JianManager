package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"
)

type overviewOptions struct {
	targetSelection
	role, dataDir      string
	json, disk, doctor bool
}

func parseOverviewOptions(role string, args []string, doctor bool) (overviewOptions, error) {
	o := overviewOptions{role: role, doctor: doctor}
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	o.bind(fs)
	bindTargetValue(fs, "data-dir", "旧版数据根", &o.dataDir)
	fs.BoolVar(&o.json, "json", false, "结构化输出")
	fs.BoolVar(&o.disk, "disk", false, "统计数据目录占用")
	if err := fs.Parse(args); err != nil {
		return o, fmt.Errorf("%w: %w", errUsage, err)
	}
	if fs.NArg() != 0 {
		return o, fmt.Errorf("%w: 未知参数 %q", errUsage, fs.Arg(0))
	}
	if o.dataDir != "" && (o.root != "" || o.deployment != "" || o.worker != "" || o.role != "") {
		return o, fmt.Errorf("%w: --data-dir 仅用于独立的数据目录查询，不能同时选择组件或部署", errUsage)
	}
	if o.worker != "" {
		if role == "control-plane" || !validWorkerName(o.worker) {
			return o, fmt.Errorf("%w: Worker 目标无效", errUsage)
		}
		o.role = "worker"
	}
	return o, nil
}

type overviewTarget struct {
	Root       string `json:"root,omitempty"`
	Deployment string `json:"deploymentId,omitempty"`
	Role       string `json:"role,omitempty"`
	NodeName   string `json:"nodeName,omitempty"`
}

type overviewResult struct {
	SchemaVersion int                        `json:"schemaVersion"`
	Operation     string                     `json:"operation"`
	Target        overviewTarget             `json:"target"`
	Result        string                     `json:"result"`
	Passed        *bool                      `json:"passed,omitempty"`
	Candidates    []jmctlDeploymentCandidate `json:"candidates"`
	Components    []overviewComponent        `json:"components"`
	Warnings      []string                   `json:"warnings"`
	NextAction    string                     `json:"nextAction"`
	Error         *string                    `json:"error"`
}

func runOverview(role string, args []string, doctor bool) error {
	opts, err := parseOverviewOptions(role, args, doctor)
	if err != nil {
		return err
	}
	if opts.dataDir != "" {
		return runDataOverview(opts)
	}
	report := collectOverview(opts, discoverSelectedDeployments(opts.root, opts.deployment))
	if opts.json {
		if err := printJSONValue(report); err != nil {
			return err
		}
	} else {
		printOverview(report)
	}
	if report.Error != nil {
		if !doctor {
			return errors.Join(errUsage, errReported)
		}
		return errReported
	}
	return nil
}

// --data-dir 沿用 server status 的旧 JSON，不将按进程名探测的结果用作受管服务的依据。
func runDataOverview(o overviewOptions) error {
	st := collectServerStatus(o.dataDir, o.disk, detectServices)
	passed := st.DataRootOK && len(st.Warnings) == 0
	if o.json {
		if !o.doctor {
			return printJSONValue(st)
		}
		if err := printJSONValue(map[string]any{"status": st, "passed": passed, "checks": st.Warnings}); err != nil {
			return err
		}
	} else {
		printServerStatus(st)
	}
	if o.doctor && !passed {
		return errReported
	}
	return nil
}

func collectOverview(o overviewOptions, discovered jmctlDiscoveryResult) overviewResult {
	report := overviewResult{
		SchemaVersion: 1, Operation: "status", Result: "ok",
		Target:     overviewTarget{Root: o.root, Deployment: o.deployment, Role: o.role, NodeName: o.worker},
		Candidates: []jmctlDeploymentCandidate{}, Components: []overviewComponent{},
		Warnings: append([]string{}, discovered.Warnings...),
	}
	healthy := len(report.Warnings) == 0
	for _, candidate := range discovered.Candidates {
		var selected []jmctlDiscoveredComponent
		for _, c := range candidate.Components {
			if (o.role != "" && c.Role != o.role) || (o.worker != "" && c.NodeName != o.worker) {
				continue
			}
			selected = append(selected, c)
			component := overviewForCandidate(candidate, c, o.disk)
			if o.doctor && component.PID > 0 && component.Generation > 0 {
				component.checkListeningPorts()
			}
			if len(component.Issues) > 0 {
				healthy = false
			}
			report.Components = append(report.Components, component)
		}
		if o.role != "" && len(selected) == 0 && candidate.Kind != "conflict" {
			continue
		}
		candidate.Components = selected
		if len(selected) == 0 || len(candidate.Conflicts) > 0 {
			healthy = false
		}
		if m := candidate.Manifest; m != nil && m.hasPendingOperation() {
			healthy = false
			msg := "上次操作未完成，请核对安装进度"
			if m.PendingUpgrade != nil {
				msg = "版本切换未完成，请核对服务后重新预览升级或回退"
			} else if m.PendingInstall != nil {
				msg = "安装未完成，请用相同参数和同版制品重试安装"
			}
			report.Warnings = append(report.Warnings, candidate.Root+" "+msg)
		}
		if candidate.Manifest != nil {
			if last := candidate.Manifest.LastOperation; last != nil && last.Phase == "partial" {
				healthy = false
				report.Warnings = append(report.Warnings, candidate.Root+" 上次操作部分完成。"+upgradeGapNotice(last.ID, last.AffectedWorker, last.DaemonGaps))
			}
			if err := checkPendingRestore(candidate.Root); err != nil {
				healthy = false
				report.Warnings = append(report.Warnings, candidate.Root+" "+err.Error())
			}
		}
		report.Candidates = append(report.Candidates, candidate)
	}
	if len(report.Components) == 0 {
		healthy = false
		issue := "未发现匹配的本机组件，请核对 --dir、--deployment 和节点名称"
		report.Warnings = append(report.Warnings, issue)
		if !o.doctor && (o.worker != "" || o.deployment != "" || o.root != "" && len(discovered.Candidates) == 0) {
			report.Result, report.Error = "error", &issue
		}
	}
	if !healthy {
		report.NextAction = "请按各组件的提示核对目录、服务和运行状态"
	}
	if o.doctor {
		report.Operation = "doctor"
		report.Passed = &healthy
		if !healthy {
			reason := "诊断未通过"
			report.Result, report.Error = "failed", &reason
		}
	}
	return report
}

func overviewForCandidate(c jmctlDeploymentCandidate, item jmctlDiscoveredComponent, disk bool) overviewComponent {
	if c.CanManage() && c.Manifest != nil && item.record != nil {
		return inspectOverviewComponent(componentTarget{Root: c.Root, Manifest: c.Manifest, Component: *item.record, Role: item.Role, Worker: item.NodeName}, disk)
	}
	out := overviewComponent{
		overviewTarget: overviewTarget{Root: c.Root, Deployment: c.Deployment, Role: item.Role, NodeName: item.NodeName},
		ServiceState:   "unknown", Source: "discovery", ObservedAt: time.Now().UTC(),
		Issues: []string{"未受管 · 只读，无法确认运行状态"},
	}
	if c.Kind == "conflict" {
		out.ServiceState = "conflict"
		out.Issues = []string{"组件归属待核对，未连接本机通道"}
	}
	if item.Config != "" {
		out.ConfigPath = filepath.Join(c.Root, filepath.FromSlash(item.Config))
	}
	if item.Program != "" {
		out.ProgramPath = filepath.Join(c.Root, filepath.FromSlash(item.Program))
	}
	return out
}

func overviewBool(v *bool, yes, no string) string {
	if v == nil {
		return "未知"
	}
	if *v {
		return yes
	}
	return no
}

func printOverview(r overviewResult) {
	for _, candidate := range r.Candidates {
		label := "受管"
		if candidate.Kind == "legacy" {
			label = "未受管 · 只读"
		} else if !candidate.CanManage() {
			label = "归属待核对"
		}
		fmt.Printf("%s  %s  %s\n", label, candidate.Root, candidate.Deployment)
		if len(candidate.Evidence) > 0 {
			fmt.Println("  依据", strings.Join(candidate.Evidence, "，"))
		}
		for _, reason := range candidate.Conflicts {
			fmt.Println("  ·", reason)
		}
		for _, c := range r.Components {
			if c.Root != candidate.Root {
				continue
			}
			state := map[string]string{"running": "运行中", "stopped": "已停止", "unregistered": "未注册", "conflict": "归属冲突", "unknown": "未知", "detached": "已解除托管"}[c.ServiceState]
			version := c.Version
			if version == "" {
				version = "未知"
			}
			if c.RuntimeVersion != "" && c.RuntimeVersion != c.Version {
				version += "（运行版本 " + c.RuntimeVersion + "）"
			}
			fmt.Printf("  %s %s  版本 %s  服务 %s %s  自启 %s  就绪 %s\n", c.Role, c.NodeName, version, c.ServiceName, state,
				overviewBool(c.AutoStart, "是", "否"), overviewBool(c.Ready, "是", "否"))
			if c.Role == "control-plane" {
				setup := overviewBool(c.SetupRequired, "等待管理员初始化", "初始化完成")
				if c.SetupRequired == nil {
					setup = "初始化未知"
				}
				fmt.Println("   ", setup)
			} else {
				nodeID := c.NodeUUID
				if nodeID == "" {
					nodeID = "未知"
				}
				fmt.Printf("    节点 UUID %s  身份保存 %s  隧道 %s\n", nodeID, overviewBool(c.IdentitySaved, "是", "否"), overviewBool(c.TunnelOnline, "在线", "离线"))
				if t := c.Takeover; t != nil {
					fmt.Printf("    守护实例  已接管 %d  接管中 %d  未接管 %d\n", len(t.Recovered), len(t.Pending), len(t.Failed))
					if len(t.Pending) != 0 {
						fmt.Printf("    接管中 %q\n", t.Pending)
					}
					if len(t.Failed) != 0 {
						fmt.Printf("    未接管 %q\n", t.Failed)
					}
				}
				if c.Bot != nil {
					fmt.Printf("    机器人 %s  就绪分片 %d/%d\n", c.Bot.State, c.Bot.ReadyShards, c.Bot.Shards)
				}
			}
			if c.DataPath != "" {
				fmt.Println("    数据", c.DataPath)
			}
			if c.ConfigPath != "" {
				fmt.Println("    配置", c.ConfigPath)
			}
			if c.LogPath != "" {
				fmt.Println("    日志", c.LogPath)
			}
			if c.DiskUsageMB != nil {
				fmt.Printf("    数据占用 %d MB\n", *c.DiskUsageMB)
			}
			for _, issue := range c.Issues {
				fmt.Println("    ·", issue)
			}
		}
	}
	for _, warning := range r.Warnings {
		fmt.Println("·", warning)
	}
	if r.Passed != nil {
		fmt.Println(overviewBool(r.Passed, "诊断通过", "诊断未通过"))
	}
	if r.NextAction != "" {
		fmt.Println(r.NextAction)
	}
}
