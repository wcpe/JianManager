package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/wcpe/JianManager/internal/worker/register"
	"gopkg.in/yaml.v3"
)

// fix-tls 仅纠正尚未接入过的本机节点。不能改面板地址、关闭 TLS 或替换已有身份。
func runFixWorkerTLS(args []string) error {
	var scope targetSelection
	var ca, name string
	var yes, preview, jsonOut bool
	fs := flag.NewFlagSet("fix-tls", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	scope.bind(fs)
	bindTargetValue(fs, "grpc-tls-ca-file", "受信 CA 文件", &ca)
	bindTargetValue(fs, "grpc-tls-server-name", "面板证书名称", &name)
	fs.BoolVar(&yes, "yes", false, "确认修正")
	fs.BoolVar(&preview, "preview", false, "只读预览")
	fs.BoolVar(&jsonOut, "json", false, "JSON")
	if fs.Parse(args) != nil || fs.NArg() != 0 || ca == "" || (yes && preview) {
		return fmt.Errorf("%w: 请指定 --grpc-tls-ca-file，确认后增加 --yes", errUsage)
	}
	t, err := scope.resolve("worker")
	if err != nil {
		return err
	}
	ca, err = filepath.Abs(ca)
	if err != nil {
		return errUsage
	}
	if yes {
		unlock, err := lockDeployment(t.Root)
		if err != nil {
			return err
		}
		defer unlock()
	}
	next, err := fixWorkerTLS(t, ca, name, yes)
	if err != nil {
		return err
	}
	if jsonOut {
		return printJSONValue(map[string]any{"schemaVersion": 1, "operation": "worker fix-tls", "target": next.ServiceName,
			"preview": !yes, "controlPlane": next.ControlPlaneAddress, "tlsServerName": next.TLSServerName, "caFingerprint": next.TLSMaterialFingerprint})
	}
	fmt.Printf("节点 %s · 面板 %s · TLS 服务名 %s · CA 摘要 %s\n", next.NodeName, next.ControlPlaneAddress, next.TLSServerName, next.TLSMaterialFingerprint)
	if yes {
		fmt.Println("已核对并保存本机面板 TLS 配置，未启动节点或提交注册凭据")
	} else {
		fmt.Println("仅预览，确认后使用原参数并加 --yes")
	}
	return nil
}

func checkUnenrolledWorker(t componentTarget) error {
	if t.Component.InstallPhase != "pending-enrollment" || t.Component.AutoStart || t.Component.Running ||
		(t.Component.TLSMode != "plaintext" && t.Component.TLSMode != "tls") ||
		t.Manifest.hasPendingOperation() || checkPendingRestore(t.Root) != nil ||
		validateStableLayout(t.Root, t.Manifest) != nil || checkUpgradeManifest(t.Root, t.Manifest) != nil {
		return fmt.Errorf("%w: 仅可修正未注册且无待办的受管节点", errRefused)
	}
	if err := checkRepairStopped(t); err != nil {
		return fmt.Errorf("%w: 无法确认节点已停止: %v", errRefused, err)
	}
	etc := filepath.Join(componentDataRoot(t), "etc")
	if rejectInstallLinks(etc) != nil || checkBackupPrivate(etc) != nil {
		return fmt.Errorf("%w: 节点凭据目录不可用", errRefused)
	}
	for _, path := range []string{register.IdentityPath(etc), register.BindingPath(etc), filepath.Join(etc, "jmctl-enroll.token")} {
		for _, suffix := range []string{"", ".tmp", ".inflight"} {
			if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("%w: 已有身份、面板绑定或待核对的注册凭据", errRefused)
			}
		}
	}
	return nil
}

func fixWorkerTLS(t componentTarget, ca, name string, apply bool) (jmctlManifestComponent, error) {
	var zero jmctlManifestComponent
	if err := checkUnenrolledWorker(t); err != nil {
		return zero, err
	}
	panel, err := selectManifestComponent(t.Root, t.Manifest, "control-plane", "")
	var cp installCPConfig
	if err != nil || readInstallConfig(t.Root, panel.Component, &cp) != nil || !cp.GRPC.TLS.Enabled {
		return zero, fmt.Errorf("%w: 缺少同一部署下可核验的 TLS 面板", errRefused)
	}
	for _, c := range []jmctlManifestComponent{t.Component, panel.Component} {
		if verifyExistingBinary(filepath.Join(t.Root, c.ProgramPath), c.SHA256) != nil {
			return zero, fmt.Errorf("%w: 受管组件程序与安装记录不一致", errRefused)
		}
	}
	host, err := localPanelHost(t.Component.ControlPlaneAddress, panel.Component.GRPCBind, cp.GRPC.Port)
	if err != nil || host == "" {
		return zero, fmt.Errorf("%w: 目标与本机面板监听地址不符", errRefused)
	}
	path := componentConfigPath(t)
	raw, err := readConfigAdminFile(path)
	if err != nil {
		return zero, err
	}
	d, err := parseConfigDocument("worker", raw)
	if err != nil || d.worker.Name != t.Worker || d.worker.ControlPlane != t.Component.ControlPlaneAddress {
		return zero, fmt.Errorf("%w: 节点或面板地址已改变", errRefused)
	}
	if name == "" {
		name = d.worker.GRPC.TLS.ServerName
	}
	group := configChild(d.root, "grpc")
	if group.Kind != yaml.MappingNode {
		return zero, errRefused
	}
	tlsNode := configChild(group, "tls")
	if tlsNode.Kind != yaml.MappingNode || configChild(tlsNode, "enabled").Encode(true) != nil ||
		configChild(tlsNode, "ca_file").Encode(ca) != nil || configChild(tlsNode, "server_name").Encode(name) != nil {
		return zero, fmt.Errorf("%w: TLS 配置格式无法核对", errRefused)
	}
	body, err := yaml.Marshal(d.root)
	if err != nil {
		return zero, errRefused
	}
	after, err := parseConfigDocument("worker", body)
	if err != nil {
		return zero, errRefused
	}
	if err = checkLocalPanelTLS(t.Root, host, cp, after.worker); err != nil {
		return zero, fmt.Errorf("%w: %v", errRefused, err)
	}
	binding, err := register.NewBinding(after.worker.ControlPlane, after.worker.GRPC.TLS)
	if err != nil {
		return zero, fmt.Errorf("%w: 无法核对 TLS 绑定", errRefused)
	}
	next := t
	next.Component.TLSMode = "tls"
	next.Component.TLSServerName = binding.ServerName
	next.Component.TLSMaterialFingerprint = binding.CAFingerprint
	etc := filepath.Join(componentDataRoot(t), "etc")
	if checkWorkerConfig(next, after.worker, etc) != nil {
		return zero, fmt.Errorf("%w: 节点配置与受管记录不符", errRefused)
	}
	if !apply {
		return next.Component, nil
	}
	if err := checkUnenrolledWorker(t); err != nil {
		return zero, err
	}
	// 配置先原子替换。中断后旧清单会阻止注册，重跑同一命令可仅补齐清单。
	if !bytes.Equal(raw, body) {
		backup := filepath.Join(etc, "jmctl-fix-tls.previous.yml")
		if err := writeConfigWithBackup(path, backup, raw, body, configPortOwner{}, atomicWrite); err != nil {
			return zero, err
		}
	}
	if t.Component != next.Component {
		if err := checkUnenrolledWorker(t); err != nil {
			return zero, err
		}
		if saved, err := readConfigAdminFile(path); err != nil || !bytes.Equal(saved, body) ||
			validateInstallWorkerBinding(next.Component, after.worker) != nil {
			return zero, fmt.Errorf("%w: TLS 配置或 CA 已变化，请核对后重试", errPartial)
		}
		for i, c := range t.Manifest.Components {
			if c.Role == "worker" && c.NodeName == t.Worker {
				t.Manifest.Components[i] = next.Component
			}
		}
		t.Manifest.Revision++
		if err := writeJmctlManifest(t.Root, t.Manifest); err != nil {
			return zero, fmt.Errorf("%w: TLS 配置已写入，请用原参数继续更新清单: %v", errPartial, err)
		}
	}
	return next.Component, nil
}
