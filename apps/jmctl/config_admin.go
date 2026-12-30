package main

import (
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

type configAdminOptions struct {
	targetSelection
	action       string
	json, dryRun bool
	changes      map[string]any
}

// 只展示经过校验的枚举和数值。不能直接输出 YAML、面板地址、证书路径或解析错误。
type configAdminValues struct {
	HTTPPort  int    `json:"httpPort,omitempty"`
	GRPCPort  int    `json:"grpcPort,omitempty"`
	WSPort    int    `json:"wsPort,omitempty"`
	GRPCTLS   bool   `json:"grpcTLS"`
	LogLevel  string `json:"logLevel"`
	LogFormat string `json:"logFormat"`
}

func validConfigLog(level, format string) bool {
	return slices.Contains([]string{"debug", "info", "warn", "error"}, level) && (format == "text" || format == "json")
}

func parseConfigAdmin(role string, args []string) (configAdminOptions, error) {
	o := configAdminOptions{action: "show", changes: make(map[string]any)}
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		o.action, args = args[0], args[1:]
	}
	if !slices.Contains([]string{"show", "check", "set", "restore"}, o.action) || (role != "worker" && role != "control-plane") {
		return o, fmt.Errorf("%w: config 支持 show、check、set、restore", errUsage)
	}
	fs := flag.NewFlagSet("config", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	o.bind(fs)
	fs.BoolVar(&o.json, "json", false, "结构化输出")
	if o.action == "set" || o.action == "restore" {
		fs.BoolVar(&o.dryRun, "dry-run", false, "仅预览变更")
	}
	if o.action == "set" {
		fields := map[string]string{"log-level": "log.level", "log-format": "log.format"}
		if role == "worker" {
			fields["ws-port"] = "ws.port"
		} else {
			fields["http-port"], fields["grpc-port"] = "server.port", "grpc.port"
		}
		for name, field := range fields {
			fs.Func(name, field, func(value string) error {
				if _, exists := o.changes[field]; exists {
					return errUsage
				}
				switch field {
				case "log.level":
					if !validConfigLog(value, "text") {
						return errUsage
					}
					o.changes[field] = value
				case "log.format":
					if !validConfigLog("info", value) {
						return errUsage
					}
					o.changes[field] = value
				default:
					port, err := strconv.ParseUint(value, 10, 16)
					if err != nil || port == 0 {
						return errUsage
					}
					o.changes[field] = int(port)
				}
				return nil
			})
		}
	}
	if fs.Parse(args) != nil || fs.NArg() != 0 || (o.action == "set" && len(o.changes) == 0) {
		return o, fmt.Errorf("%w: 请核对 config 参数。端口 1–65535，日志级别 debug/info/warn/error，格式 json/text", errUsage)
	}
	return o, nil
}

func runConfigAdmin(role string, args []string) error {
	if role == "cp" {
		role = "control-plane"
	}
	o, err := parseConfigAdmin(role, args)
	if err != nil {
		return err
	}
	t, err := o.resolve(role)
	if err != nil {
		return err
	}
	if !o.dryRun && (o.action == "set" || o.action == "restore") {
		// 仅持有部署锁，覆盖一次目标复核、磁盘检查和写入，无交互等待或服务操作。
		unlock, err := lockDeployment(t.Root)
		if err != nil {
			return err
		}
		defer unlock()
		locked, err := (targetSelection{root: t.Root, worker: t.Worker, deployment: t.Manifest.DeploymentID}).resolve(role)
		if err != nil || !reflect.DeepEqual(locked.Manifest, t.Manifest) {
			return fmt.Errorf("%w: 部署记录已改变，请重新核对", errRefused)
		}
		t = locked
	}
	before, after, err := manageConfigFile(t, o)
	if err != nil {
		return err
	}
	changed := before != after
	msg := "磁盘启动配置，环境变量或面板设置可能覆盖"
	switch {
	case o.action == "check":
		msg = "本机配置与 TLS 材料检查通过。未连接远端，运行状态及端口归属请用 doctor 核对"
	case changed:
		msg = "已备份并写入配置，重启该组件后生效。未重启服务或停止游戏实例"
		if o.dryRun {
			msg = "仅预览，未写入配置。实际修改后需重启该组件"
		}
		if before.WSPort != after.WSPort {
			msg += "。请核对现有 ServerProbe 的回连端口"
		}
		if before.GRPCPort != after.GRPCPort {
			msg += "。远端 Worker 仍可能连接旧地址，请核对其面板绑定"
		}
	case o.action != "show":
		msg = "配置无变化，未写入文件"
	}
	if o.json {
		result := map[string]any{
			"schemaVersion": 1, "operation": "config " + o.action, "target": componentServiceUnit(t),
			"result": "ok", "config": after, "dryRun": o.dryRun,
			"changed": changed && !o.dryRun, "restartRequired": changed && !o.dryRun, "nextAction": msg,
		}
		if changed {
			result["previous"] = before
		}
		return printJSONValue(result)
	}
	fmt.Println(componentServiceUnit(t))
	if changed {
		fmt.Print("原配置  ")
		before.print()
		fmt.Print("新配置  ")
	}
	after.print()
	fmt.Println(msg)
	return nil
}

func (v configAdminValues) print() {
	if v.WSPort != 0 {
		fmt.Printf("WS %d", v.WSPort)
	} else {
		fmt.Printf("HTTP %d  gRPC %d", v.HTTPPort, v.GRPCPort)
	}
	fmt.Printf("  gRPC TLS %t  日志 %s/%s\n", v.GRPCTLS, v.LogLevel, v.LogFormat)
}

func manageConfigFile(t componentTarget, o configAdminOptions) (configAdminValues, configAdminValues, error) {
	var zero configAdminValues
	if validateUpgradeLayout(t.Root, t.Manifest) != nil {
		return zero, zero, fmt.Errorf("%w: 无法核对组件配置归属", errRefused)
	}
	if (o.action == "set" || o.action == "restore") && t.Manifest.hasPendingOperation() {
		return zero, zero, fmt.Errorf("%w: 请先核对未完成的部署操作", errRefused)
	}
	path := componentConfigPath(t)
	backup := filepath.Join(componentDataRoot(t), "etc", "jmctl-config.previous.yml")
	raw, err := readConfigAdminFile(path)
	if err != nil {
		return zero, zero, fmt.Errorf("%w: 无法读取受管配置", errRefused)
	}
	before, err := parseConfigDocument(t.Role, raw)
	if err != nil {
		return zero, zero, fmt.Errorf("%w: %w", errRefused, err)
	}
	if o.action == "show" {
		return before.values, before.values, nil
	}
	next := raw
	var previousOwner configPortOwner
	switch o.action {
	case "restore":
		next, previousOwner, err = previousConfig(backup, raw)
	case "set":
		next, err = before.update(o.changes)
	}
	if err != nil {
		return zero, zero, fmt.Errorf("%w: %w", errRefused, err)
	}
	after, err := parseConfigDocument(t.Role, next)
	if err != nil {
		return zero, zero, fmt.Errorf("%w: %w", errRefused, err)
	}
	if !reflect.DeepEqual(before.protected, after.protected) {
		return zero, zero, fmt.Errorf("%w: 存在端口和日志选项以外的变更，拒绝覆盖", errRefused)
	}
	if err := after.check(t, before.values); err != nil {
		return zero, zero, fmt.Errorf("%w: %w", errRefused, err)
	}
	owner, err := checkConfigPortChanges(t, before.values, after.values, previousOwner)
	if err != nil {
		return zero, zero, fmt.Errorf("%w: %w", errRefused, err)
	}
	if before.values != after.values && !o.dryRun {
		if err := writeConfigWithBackup(path, backup, raw, next, owner, atomicWrite); err != nil {
			return zero, zero, err
		}
	}
	return before.values, after.values, nil
}
