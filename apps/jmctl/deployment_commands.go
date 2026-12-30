package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

func printInstallPath(args []string) error {
	if len(args) > 1 || len(args) == 1 && args[0] != "--json" {
		return errUsage
	}
	root, err := defaultInstallRoot()
	if err != nil {
		return err
	}
	if len(args) == 1 {
		return printJSONValue(map[string]string{"defaultRoot": root, "scope": defaultServiceScope()})
	}
	fmt.Println(root)
	return nil
}

type deploymentOperation struct {
	Role     string         `json:"role"`
	Node     string         `json:"node,omitempty"`
	State    string         `json:"state"`
	Impact   *impactPreview `json:"impact,omitempty"`
	target   componentTarget
	accept   string
	observed fleetObservation
}

func orderedServices(root string, m *jmctlManifest, action string) ([]deploymentOperation, error) {
	var items []deploymentOperation
	for _, c := range m.Components {
		if c.Role == "jmctl" || !c.Managed || c.InstallPhase == "detached" {
			continue
		}
		t, err := selectManifestComponent(root, m, c.Role, c.NodeName)
		if err != nil {
			return nil, err
		}
		items = append(items, deploymentOperation{Role: c.Role, Node: c.NodeName, target: t})
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("%w: 没有受管组件", errRefused)
	}
	slices.SortFunc(items, func(a, b deploymentOperation) int {
		if a.Role == b.Role {
			return strings.Compare(a.Node, b.Node)
		}
		if action == "stop" {
			return strings.Compare(b.Role, a.Role)
		}
		return strings.Compare(a.Role, b.Role)
	})
	return items, nil
}

// 先核对整个部署，发现阻断项时不动其中任何服务。真正提交仍逐个核对运行代次。
func planServiceChanges(ctx context.Context, items []deploymentOperation, action string, accepted []string) error {
	used := make(map[string]bool)
	for i := range items {
		item := &items[i]
		t := item.target
		c := t.Component
		if c.InstallPhase == "pending-enrollment" && (action == "start" || action == "restart" || action == "enable") {
			item.State = "待注册，跳过"
			continue
		}
		if err := verifyServiceAction(ctx, t.Root, c, serviceAction(action)); err != nil {
			return fmt.Errorf("%s: %w", c.ServiceName, err)
		}
		st, err := queryManagedService(ctx, serviceTarget{Name: t.Role, Unit: c.ServiceName, Scope: c.ServiceScope, Managed: true})
		if err != nil {
			return err
		}
		item.observed, err = observeFleetService(ctx, t, st)
		if err != nil {
			return err
		}
		item.State = "计划执行"
		if st.Running && action == "start" || !st.Running && (action == "stop" || action == "restart") {
			item.State = "保持原状"
			continue
		}
		if t.Role == "worker" && st.Running && (action == "stop" || action == "restart") {
			impact, e := submitWorkerStop(ctx, t, st.PID, serviceAction(action), controlFlags{preview: true}, callComponentIPC)
			if e != nil {
				return e
			}
			item.Impact = &impact
			if len(impact.Blocked) > 0 {
				item.State = "禁止停机"
			} else if len(impact.Interruptions) > 0 {
				if slices.Contains(accepted, impact.Fingerprint) {
					item.accept = impact.Fingerprint
					used[item.accept] = true
				} else {
					item.State = "等待中断确认"
				}
			} else {
				item.accept = impact.Fingerprint
			}
		}
	}
	for _, key := range accepted {
		if !used[key] {
			return fmt.Errorf("%w: 确认已过期或目标不符", errRefused)
		}
	}
	return nil
}

func runFleetCommand(action string, args []string) error {
	return fleetCommand(action, args, nil)
}

func fleetCommand(action string, args []string, previewPlan *string) error {
	var scope targetSelection
	var yes, preview, jsonOut bool
	var expected string
	var accepted []string
	fs := flag.NewFlagSet(action, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	scope.bind(fs)
	bindTargetValue(fs, "expected-plan", "批量预览指纹", &expected)
	fs.BoolVar(&yes, "yes", false, "执行")
	fs.BoolVar(&yes, "apply", false, "执行")
	fs.BoolVar(&preview, "preview", false, "预览")
	fs.BoolVar(&preview, "dry-run", false, "预览")
	fs.BoolVar(&jsonOut, "json", false, "JSON")
	fs.Func("accept-impact", "指定节点中断确认", func(v string) error { accepted = append(accepted, v); return nil })
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || scope.worker != "" || yes && preview || expected != "" && !yes {
		return fmt.Errorf("%w: 批量命令只允许指定一个部署；单独操作用 cp 或 worker 子命令", errUsage)
	}
	root, m, err := scope.manifest()
	if err != nil {
		return err
	}
	if yes {
		unlock, err := lockDeployment(root)
		if err != nil {
			return err
		}
		defer unlock()
		current, err := loadJmctlManifest(root)
		if err != nil {
			return err
		}
		if current.DeploymentID != m.DeploymentID || current.Revision != m.Revision {
			return fmt.Errorf("%w: 清单已变更", errRefused)
		}
		m = current
	}
	if err := validateStableLayout(root, m); err != nil {
		return fmt.Errorf("%w: %v", errRefused, err)
	}
	items, err := orderedServices(root, m, action)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(len(items))*5*time.Minute)
	defer cancel()
	if err = planServiceChanges(ctx, items, action, accepted); err != nil {
		return err
	}
	fingerprint := fleetFingerprint(action, m, items)
	if expected != "" && expected != fingerprint {
		return fmt.Errorf("%w: 部署、服务状态或停机影响已变化，请重新预览", errRefused)
	}
	if previewPlan != nil {
		*previewPlan = fingerprint
	}
	if yes {
		if err = applyServiceChanges(ctx, items, action); err != nil {
			return err
		}
	}
	if jsonOut {
		return printJSONValue(map[string]any{"schemaVersion": 1, "operation": action, "target": root, "preview": !yes, "components": items, "fingerprint": fingerprint})
	}
	fmt.Printf("部署 %s · %s\n", root, action)
	for _, item := range items {
		fmt.Printf("  %s  %s\n", item.target.Component.ServiceName, item.State)
		if impact := item.Impact; impact != nil {
			for _, line := range impact.Blocked {
				fmt.Println("    ", line)
			}
			for _, line := range impact.Interruptions {
				fmt.Println("    ", line)
			}
			if len(impact.Interruptions) > 0 && !yes {
				fmt.Println("    --accept-impact", impact.Fingerprint)
			}
		}
	}
	if !yes {
		fmt.Printf("仅预览。确认后追加 --yes --expected-plan %s，涉及中断时同时传入各节点的 --accept-impact。\n", fingerprint)
	}
	return nil
}

func applyServiceChanges(ctx context.Context, items []deploymentOperation, action string) error {
	for _, item := range items {
		if item.State == "禁止停机" || item.State == "等待中断确认" {
			return fmt.Errorf("%w: %s %s，请重新预览并逐项核对", errRefused, item.target.Component.ServiceName, item.State)
		}
	}
	var completed []string
	for i := range items {
		item := &items[i]
		if item.State != "计划执行" {
			continue
		}
		t := item.target
		var err error
		if action == "enable" || action == "disable" {
			_, err = ApplyManagedService(ctx, ServiceApplyRequest{Root: t.Root, Role: t.Role, Worker: t.Worker, Action: ServiceApplyAction(action)})
		} else {
			_, err = executeLifecycle(ctx, t, serviceAction(action), controlFlags{json: true, accept: item.accept, expected: &item.observed})
		}
		if err != nil {
			if len(completed) > 0 {
				return fmt.Errorf("%w: %s 执行失败，已完成 %s: %w", errPartial, t.Component.ServiceName, strings.Join(completed, ", "), err)
			}
			return err
		}
		completed = append(completed, t.Component.ServiceName)
		item.State = "已完成"
	}
	return nil
}
