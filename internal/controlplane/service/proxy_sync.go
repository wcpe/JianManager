package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

const (
	bungeeConfigPath   = "config.yml"
	velocityConfigPath = "velocity.toml"
)

type proxyForwarding int

const (
	forwardingExternal proxyForwarding = iota
	forwardingBungee
	forwardingModern
)

// proxyConfigHint 让注册同步和机器人链路检查采用同一组显式平台信息。
// 转发密钥可以证明平台托管了 Velocity，但缺少密钥不能证明使用 BungeeCord。
func proxyConfigHint(proxy *model.Instance, provisioning string) (string, error) {
	spec, err := parseLaunchSpec(proxy.LaunchSpec)
	if err != nil {
		return "", errors.New("代理启动规格无效，未写入配置")
	}
	hints := []string{provisioning, proxy.ImportedProxyKind}
	if spec != nil {
		hints = append(hints, spec.CoreKind)
	}
	if proxy.ForwardingSecret != "" {
		hints = append(hints, "velocity")
	}
	for _, tag := range model.ParseTags(proxy.Tags) {
		if value, ok := strings.CutPrefix(tag, "platform:"); ok {
			hints = append(hints, value)
		}
	}
	path := ""
	for _, hint := range hints {
		var file string
		switch strings.ToLower(strings.TrimSpace(hint)) {
		case "velocity":
			file = velocityConfigPath
		case "bc", "bungee", "bungeecord", "waterfall":
			file = bungeeConfigPath
		default:
			continue
		}
		if path != "" && path != file {
			return "", errors.New("代理平台信息冲突，未写入配置")
		}
		path = file
	}
	return path, nil
}

// 没有平台标记时只接受唯一的配置文件。仅搭建流程有权在空目录生成默认监听器。
func proxyConfigPath(proxy *model.Instance, files []*workerpb.ConfigFileInfo, provisioning string) (string, bool, error) {
	path, err := proxyConfigHint(proxy, provisioning)
	if err != nil {
		return "", false, err
	}
	var bc, vel bool
	for _, file := range files {
		switch file.GetPath() {
		case bungeeConfigPath:
			bc = true
		case velocityConfigPath:
			vel = true
		}
	}
	if path == "" {
		switch {
		case bc && vel:
			return "", false, errors.New("同时发现两种代理配置，请先核对平台并设置 platform 标签")
		case vel:
			path = velocityConfigPath
		case bc:
			path = bungeeConfigPath
		}
	}
	if (path == velocityConfigPath && vel) || (path == bungeeConfigPath && bc) {
		return path, true, nil
	}
	if !bc && !vel && IsProxyCore(provisioning) {
		return path, false, nil
	}
	return "", false, errors.New("缺少与代理平台匹配的配置，请先核对配置和监听地址")
}

func syncProxyConfig(client *cpgrpc.Client, proxy *model.Instance, entries []proxyServerEntry, provisioning string) (proxyForwarding, error) {
	if proxy.ServerPort <= 0 || proxy.ServerPort > 65535 {
		return forwardingExternal, fmt.Errorf("代理监听端口非法（server_port=%d），未写入配置", proxy.ServerPort)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	list, err := client.Worker.ListConfigFiles(ctx, &workerpb.ListConfigFilesRequest{InstanceUuid: proxy.UUID})
	if err != nil || list == nil {
		return forwardingExternal, errors.New("无法确认代理配置文件，已中止同步")
	}
	path, exists, err := proxyConfigPath(proxy, list.Files, provisioning)
	if err != nil {
		return forwardingExternal, err
	}
	var content, base string
	var forward proxyForwarding
	if exists {
		resp, e := client.Worker.ReadConfig(ctx, &workerpb.ReadConfigRequest{InstanceUuid: proxy.UUID, Path: path})
		if e != nil || resp == nil || resp.Path != path || strings.TrimSpace(resp.Content) == "" {
			return forwardingExternal, fmt.Errorf("读取 %s 失败或内容为空，未写入代理配置", path)
		}
		base = fmt.Sprintf("%x", sha256.Sum256([]byte(resp.Content)))
		if path == velocityConfigPath {
			content, forward, err = mergeVelocityRoutes(resp.Content, proxy.ServerPort, entries, proxy.ForwardingSecret != "")
		} else {
			content, forward, err = mergeBungeeRoutes(resp.Content, proxy.ServerPort, entries)
		}
		if err == nil && content == resp.Content {
			return forward, nil
		}
	} else if path == velocityConfigPath {
		if proxy.ForwardingSecret == "" {
			return forwardingExternal, errors.New("新建 Velocity 缺少转发密钥")
		}
		content, err = buildVelocityToml(proxy.ServerPort, proxyMotd, proxy.ProxyOnlineMode, entries)
		forward = forwardingModern
	} else {
		content, err = buildBungeeConfig(proxy.ServerPort, proxyMotd, proxy.ProxyOnlineMode, entries)
		forward = forwardingBungee
	}
	if err != nil {
		return forwardingExternal, fmt.Errorf("同步 %s 失败: %w", path, err)
	}
	writeCtx, stop := context.WithTimeout(context.Background(), 15*time.Second)
	defer stop()
	out, err := client.Worker.WriteConfig(writeCtx, &workerpb.WriteConfigRequest{
		InstanceUuid: proxy.UUID, Path: path, Content: content, ExpectedBaseSha256: &base,
	})
	if err != nil || out == nil {
		return forwardingExternal, fmt.Errorf("节点未确认写入 %s，请核对后重新同步", path)
	}
	if !out.Success {
		return forwardingExternal, fmt.Errorf("写入 %s 失败: %s", path, out.Error)
	}
	return forward, nil
}

func listenerPort(address string) (int, error) {
	host, service, err := net.SplitHostPort(address)
	port, e := strconv.Atoi(service)
	if err != nil || e != nil || host == "" || strings.ContainsAny(host, " \t\r\n") || strings.HasPrefix(service, "+") || port < 1 || port > 65535 {
		return 0, errors.New("监听地址无效，请核对主机和端口")
	}
	return port, nil
}
