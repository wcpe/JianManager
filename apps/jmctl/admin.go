package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/term"
)

type panelAdminOptions struct {
	targetSelection
	user        string
	stdin, json bool
}

func parsePanelAdmin(action string, args []string) (panelAdminOptions, error) {
	var o panelAdminOptions
	fs := flag.NewFlagSet(action, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	o.bind(fs)
	fs.BoolVar(&o.json, "json", false, "输出 JSON")
	switch action {
	case "info", "users":
	case "reset-password":
		// 面板按原文保存用户名，去掉首尾空白可能命中另一个账号。
		setUser := func(value string) error {
			if strings.TrimSpace(value) == "" || strings.HasPrefix(value, "--") || (o.user != "" && o.user != value) {
				return errUsage
			}
			o.user = value
			return nil
		}
		fs.Func("user", "面板用户名", setUser)
		fs.Func("u", "面板用户名", setUser)
		fs.BoolVar(&o.stdin, "password-stdin", false, "从管道读取单行新密码")
	default:
		return o, errUsage
	}
	// 连解析错误也不能回显用户误传给 --password、-p 或位置参数的值。
	if fs.Parse(args) != nil || fs.NArg() != 0 || o.worker != "" {
		return o, fmt.Errorf("%w: 请核对 cp %s 选项，不接受命令行密码", errUsage, action)
	}
	if action == "reset-password" {
		if o.user == "" || !utf8.ValidString(o.user) || utf8.RuneCountInString(o.user) > 64 || strings.IndexFunc(o.user, unicode.IsControl) >= 0 {
			return o, fmt.Errorf("%w: 请用 --user 指定面板用户名", errUsage)
		}
		if !o.stdin && (o.json || !isInteractiveTerminal(os.Stdin) || !isInteractiveTerminal(os.Stdout)) {
			return o, fmt.Errorf("%w: 非交互模式请用 --password-stdin", errUsage)
		}
		if o.stdin && isInteractiveTerminal(os.Stdin) {
			return o, fmt.Errorf("%w: --password-stdin 仅接受管道或重定向输入", errUsage)
		}
	}
	return o, nil
}

func runPanelAdmin(action string, args []string) error {
	o, err := parsePanelAdmin(action, args)
	if err != nil {
		return err
	}
	t, err := o.resolve("control-plane")
	if err != nil {
		return err
	}
	if err := validateUpgradeLayout(t.Root, t.Manifest); err != nil {
		return fmt.Errorf("%w: 无法确认面板安装布局，请核对安装清单", errRefused)
	}
	if action == "info" {
		return showPanelInfo(t, o.json)
	}
	if t.Manifest.PendingUpgrade != nil {
		return fmt.Errorf("%w: 面板升级未完成，请先核对版本与数据", errRefused)
	}
	if err := verifyPanelPermission(t); err != nil {
		return err
	}
	var password []byte
	if action == "reset-password" {
		if o.stdin {
			// 子进程只读取这段受限输入，不能继承调用者的终端或管道。
			password, err = io.ReadAll(io.LimitReader(os.Stdin, 75))
		} else {
			fmt.Fprintf(os.Stderr, "将重置 %q 的密码、解锁账号并使原会话失效。\n", o.user)
			password, err = confirmPanelPassword(term.ReadPassword)
		}
		defer clear(password)
		if err != nil {
			return fmt.Errorf("未能读取新密码: %w", err)
		}
	}
	users, err := executePanelAccount(t, o.user, password)
	if err != nil {
		return err
	}
	if o.json {
		result := map[string]any{"users": users}
		if action == "reset-password" {
			result = map[string]any{"username": o.user, "reset": true, "unlocked": true}
		}
		return printJSONValue(map[string]any{"schemaVersion": 1, "target": t.Component.ServiceName, "operation": action, "result": result})
	}
	if action == "users" {
		fmt.Printf("共 %d 个用户: %s\n", len(users), formatPanelUserNames(users))
	} else {
		fmt.Printf("已重置 %q 的密码并解锁账号，原会话已失效。\n", o.user)
	}
	return nil
}

// 保留账号原文供 JSON 使用，仅在终端逐个转义，防止控制字符、分隔符或空白混淆目标。
func formatPanelUserNames(names []string) string {
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = strconv.Quote(name)
	}
	return strings.Join(quoted, ", ")
}

func confirmPanelPassword(read func(int) ([]byte, error)) ([]byte, error) {
	readHidden := func(prompt string) ([]byte, error) {
		fmt.Fprint(os.Stderr, prompt)
		data, err := read(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		return data, err
	}
	first, err := readHidden("新密码（隐藏输入）: ")
	if err != nil {
		clear(first)
		return nil, errors.New("读取已取消")
	}
	second, err := readHidden("再次输入新密码: ")
	defer clear(second)
	if err != nil || !bytes.Equal(first, second) {
		clear(first)
		return nil, errors.New("两次密码不一致或输入已取消")
	}
	return first, nil
}

func showPanelInfo(t componentTarget, jsonOut bool) error {
	var cfg installCPConfig
	if err := readInstallConfig(t.Root, t.Component, &cfg); err != nil {
		return err
	}
	url, err := panelURL(cfg)
	if err != nil {
		return err
	}
	if cfg.GRPC.Port < 1 || cfg.GRPC.Port > 65535 {
		return errors.New("请核对面板 gRPC 端口")
	}
	c := t.Component
	if jsonOut {
		return printJSONValue(map[string]any{"schemaVersion": 1, "operation": "info", "target": c.ServiceName,
			"result": map[string]any{"url": url, "version": c.Version, "httpPort": cfg.Server.Port, "grpcPort": cfg.GRPC.Port,
				"dataDir": componentDataRoot(t), "configPath": componentConfigPath(t), "logPath": componentLogPath(t)}})
	}
	fmt.Printf("本机面板  %s\n面板版本  %s\nHTTP 端口  %d\ngRPC 端口  %d\n数据目录  %s\n配置文件  %s\n日志文件  %s\n",
		url, c.Version, cfg.Server.Port, cfg.GRPC.Port, componentDataRoot(t), componentConfigPath(t), componentLogPath(t))
	return nil
}

// 不在等待人机交互时持锁。执行前重新核对清单、访问权限、注册记录和程序摘要。
func executePanelAccount(t componentTarget, user string, password []byte) ([]string, error) {
	unlock, err := lockDeployment(t.Root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := checkUpgradeManifest(t.Root, t.Manifest); err != nil {
		return nil, err
	}
	if err := verifyPanelPermission(t); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := verifyRegisteredTarget(ctx, t.Root, t.Component); err != nil {
		return nil, fmt.Errorf("%w: 请核对本机面板的服务注册与安装路径", errRefused)
	}
	cmd, err := panelAccountCommand(ctx, t, user, password)
	if err != nil {
		return nil, err
	}
	raw, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil && user != "" {
			return nil, fmt.Errorf("%w: 重置超时，请核实结果后再操作", errPartial)
		}
		return nil, errors.New("面板账号操作失败，请核对 CP 版本、初始化状态、用户名及密码长度（至少 8 个字符，最多 72 字节）")
	}
	return decodePanelAccount(raw, user)
}

func panelAccountCommand(ctx context.Context, t componentTarget, user string, password []byte) (*exec.Cmd, error) {
	plan, err := managedRegistrationPlan(t.Root, t.Component)
	if err != nil {
		return nil, err
	}
	if err := verifyExistingBinary(plan.ProgramPath, t.Component.SHA256); err != nil {
		return nil, fmt.Errorf("%w: %v", errRefused, err)
	}
	data := componentDataRoot(t)
	if err := rejectInstallLinks(filepath.Join(data, "etc", "jmctl-jwt.key")); err != nil {
		return nil, err
	}
	var cfg installCPConfig
	if err := readInstallConfig(t.Root, t.Component, &cfg); err != nil {
		return nil, err
	}
	if cfg.DataDir != data || cfg.Database.Driver != "sqlite" || cfg.Database.DSN != filepath.Join(data, "jianmanager.db") {
		return nil, fmt.Errorf("%w: 面板配置与受管数据根不一致", errRefused)
	}
	args := []string{"reset-password", "-c", plan.Arguments[0], "--json"}
	if user == "" {
		args = append(args, "-list")
	} else {
		args = append(args, "-u", user, "--password-stdin")
	}
	cmd := exec.CommandContext(ctx, plan.ProgramPath, args...)
	// 白名单环境与系统服务一致，禁止继承调用者的数据库、密钥或其他覆盖项。
	cmd.Dir, cmd.Env, cmd.Stderr = plan.WorkingDirectory, plan.Environment, io.Discard
	if user != "" {
		cmd.Stdin = bytes.NewReader(password)
	}
	return cmd, nil
}

// 仅消费结构化回执，旧版本的明文结果和子进程日志不得透传到终端或 JSON。
func decodePanelAccount(raw []byte, user string) ([]string, error) {
	var result struct {
		Users []string
		Reset bool
	}
	if json.Unmarshal(raw, &result) != nil || (user == "" && (result.Users == nil || result.Reset)) || (user != "" && (!result.Reset || result.Users != nil)) {
		if user != "" {
			return nil, fmt.Errorf("%w: 未收到有效的重置回执，请核实结果", errPartial)
		}
		return nil, errors.New("未收到有效的面板用户列表")
	}
	return result.Users, nil
}
