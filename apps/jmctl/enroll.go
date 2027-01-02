package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"golang.org/x/term"
	"io"
	"os"
	"path/filepath"
	"time"
)

type liveComponent struct {
	Ready         bool
	SetupRequired *bool
	IdentitySaved bool
	NodeUUID      string
	TunnelOnline  bool
	Takeover      *overviewTakeover
	generation    uint64
}

func waitReady(ctx context.Context, t componentTarget, u serviceTarget) (liveComponent, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var last liveComponent
	for {
		st, e := queryManagedService(ctx, u)
		if e == nil && !st.Running {
			return last, errors.New("服务启动后已停止，请查看日志并核对配置或注册结果")
		}
		if e == nil && st.PID > 0 {
			var current liveComponent
			gen, err := callComponentIPC(ctx, t, st.PID, 0, "status", nil, &current)
			if err == nil && current.Ready {
				current.generation = gen
				last = current
				if t.Role == "control-plane" && current.SetupRequired != nil || t.Role == "worker" && current.IdentitySaved && current.NodeUUID != "" && current.TunnelOnline {
					return current, nil
				}
			}
		}
		select {
		case <-ctx.Done():
			if t.Role == "worker" && last.Ready && last.IdentitySaved && last.NodeUUID != "" {
				return last, nil
			}
			return last, fmt.Errorf("%w: 服务就绪状态待核对，请查看 status 和 logs", errContinue)
		case <-time.After(350 * time.Millisecond):
		}
	}
}

func enrollmentToken(o controlFlags) ([]byte, error) {
	var data []byte
	var err error
	if o.stdin {
		data, err = bufio.NewReaderSize(os.Stdin, 4097).ReadSlice('\n')
		if errors.Is(err, io.EOF) {
			err = nil
		}
	} else {
		if o.json || !isInteractiveTerminal(os.Stdin) || !isInteractiveTerminal(os.Stdout) {
			return nil, fmt.Errorf("%w: 请使用 --token-stdin", errUsage)
		}
		fmt.Fprint(os.Stderr, "一次性节点注册凭据（隐藏输入）: ")
		data, err = term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
	}
	value := bytes.TrimSpace(data)
	if err != nil || len(value) == 0 || len(value) > 4096 || bytes.ContainsAny(value, " \r\t\n\x00") {
		clear(data)
		return nil, errors.New("请只提供一次性注册凭据")
	}
	return value, nil
}

func enrollWorker(ctx context.Context, t componentTarget, o controlFlags) (any, error) {
	if err := checkImportedOrigin(t.Root, t.Manifest); err != nil {
		return nil, err
	}
	if err := verifyActivationTarget(ctx, t.Root, t.Component); err != nil {
		return nil, err
	}
	u := serviceTarget{Name: t.Role, Unit: t.Component.ServiceName, Scope: t.Component.ServiceScope, Managed: true}
	st, err := queryManagedService(ctx, u)
	if err != nil {
		return nil, err
	}
	etc := filepath.Join(componentDataRoot(t), "etc")
	if err := rejectInstallLinks(etc); err != nil {
		return nil, err
	}
	token := filepath.Join(etc, "jmctl-enroll.token")
	_, idErr := os.Lstat(filepath.Join(etc, "node-identity.json"))
	if idErr != nil && !errors.Is(idErr, os.ErrNotExist) {
		return nil, idErr
	}
	if !st.Running && idErr != nil {
		if t.Component.InstallPhase != "pending-enrollment" {
			return nil, fmt.Errorf("%w: 原身份缺失，请先核对面板记录", errRefused)
		}
		for _, file := range []string{token + ".inflight", token} {
			if _, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("%w: 上次注册结果未核实，禁止重复发起注册", errRefused)
			}
		}

		var cfg installWorkerConfig
		if err := readInstallConfig(t.Root, t.Component, &cfg); err != nil {
			return nil, err
		}
		if !sameJmctlPath(cfg.EnrollTokenFile, token) || cfg.ControlPlane != t.Component.ControlPlaneAddress {
			return nil, fmt.Errorf("%w: 注册配置已变更", errRefused)
		}
		if err := validateInstallWorkerBinding(t.Component, cfg); err != nil {
			return nil, fmt.Errorf("%w: %v", errRefused, err)
		}
		var data []byte
		if o.local {
			data, err = localWebToken(t, cfg)
		} else {
			data, err = enrollmentToken(o)
		}
		if err != nil {
			return nil, err
		}
		defer clear(data)
		f, err := os.OpenFile(token, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return nil, err
		}
		defer os.Remove(token)
		_, err = f.Write(data)
		if closeErr := f.Close(); err != nil || closeErr != nil {
			return nil, errors.New("无法交付一次性凭据")
		}
	}
	if !st.Running {
		if _, err := manageService(ctx, u, serviceStart, 40*time.Second); err != nil {
			return nil, err
		}
	}
	state, err := waitReady(ctx, t, u)
	if err != nil {
		return nil, err
	}
	if !state.IdentitySaved || state.NodeUUID == "" {
		return nil, fmt.Errorf("%w: 节点身份尚未保存", errContinue)
	}
	if err = updateComponentPhase(t, "enrolled", true); err != nil {
		return nil, err
	}
	if !t.Component.DisableAutostart && !t.Component.AutoStart {
		_, err = ApplyManagedService(ctx, ServiceApplyRequest{Root: t.Root, Role: t.Role, Worker: t.Worker, Action: ServiceApplyActionEnable})
		if err != nil {
			return nil, fmt.Errorf("%w: 身份已保存，启用自启失败: %w", errPartial, err)
		}
	}
	if !state.TunnelOnline {
		return nil, fmt.Errorf("%w: 身份已保存，等待反向隧道连接", errContinue)
	}
	return state, nil
}
