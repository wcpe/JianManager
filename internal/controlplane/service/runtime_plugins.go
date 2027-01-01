package service

import (
	"context"
	"math"
	"regexp"
	"strings"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// RuntimePluginList 只包含运行中探针确认的数据。PID 对应 JM 受管根进程。
type RuntimePluginList struct {
	InstanceID uint            `json:"instanceId"`
	PID        int             `json:"pid"`
	Available  bool            `json:"available"`
	Plugins    []RuntimePlugin `json:"plugins"`
}

type RuntimePlugin struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Enabled bool   `json:"enabled"`
}

// 守护进程可持续运行，子 JVM 却已经替换。两代进程及绑定必须一起比较。
type runtimePluginBinding struct {
	nodeID                  uint
	node, instance, workDir string
	revision                uint64
	pid, probePort          int
	startedAt               int64
}

type runtimePluginProcess struct {
	javaPID              int32
	rootStart, javaStart int64
}

func (s *BusinessService) runtimePluginBinding(ctx context.Context, id uint) (runtimePluginBinding, bool, error) {
	var empty runtimePluginBinding
	inst, node, result, err := s.resolveTarget(ctx, id, probeRPCDomain, probeRPCAction, true)
	if err != nil || result.Error != "" || node.Status != model.NodeStatusOnline ||
		inst.UUID == "" || node.UUID == "" || inst.NodeID == 0 || inst.PID <= 0 || inst.PID > math.MaxInt32 {
		return empty, false, err
	}
	binding := runtimePluginBinding{nodeID: node.ID, node: node.UUID, instance: inst.UUID, workDir: inst.WorkDir,
		revision: inst.LifecycleRevision, pid: inst.PID, probePort: inst.ProbePort}
	if inst.StartedAt != nil {
		binding.startedAt = inst.StartedAt.UnixNano()
	}
	return binding, true, nil
}

func (s *BusinessService) runtimePluginProcess(ctx context.Context, binding runtimePluginBinding) (runtimePluginProcess, bool) {
	var empty runtimePluginProcess
	client, ok := s.pool.Get(binding.node)
	if !ok {
		return empty, false
	}
	resp, err := client.Worker.InspectManagedProcess(ctx, &workerpb.ManagedProcessInspectRequest{
		InstanceUuid: binding.instance, Pid: int32(binding.pid),
	})
	if err != nil || !resp.GetSuccess() || resp.RootPid != int64(binding.pid) ||
		!resp.Target.GetIsRoot() || int(resp.Target.Pid) != binding.pid || resp.Target.StartedAtUnixMs <= 0 {
		return empty, false
	}
	identity := runtimePluginProcess{rootStart: resp.Target.StartedAtUnixMs}
	for _, p := range append(resp.Children, resp.Target) {
		switch strings.ToLower(p.GetName()) {
		case "java", "java.exe", "javaw", "javaw.exe":
			if identity.javaPID != 0 || p.Pid <= 0 || p.StartedAtUnixMs <= 0 {
				return empty, false
			}
			identity.javaPID, identity.javaStart = p.Pid, p.StartedAtUnixMs
		}
	}
	return identity, identity.javaPID > 0
}

// RuntimePlugins 固定请求 plugin_list，调用方不能指定其他探针能力或参数。
func (s *BusinessService) RuntimePlugins(ctx context.Context, id uint) (RuntimePluginList, error) {
	empty := RuntimePluginList{InstanceID: id, Plugins: []RuntimePlugin{}}
	ctx, cancel := context.WithTimeout(ctx, businessDispatchTimeout)
	defer cancel()
	before, ok, err := s.runtimePluginBinding(ctx, id)
	if err != nil || !ok || ctx.Err() != nil {
		return empty, err
	}
	process, ok := s.runtimePluginProcess(ctx, before)
	if !ok || ctx.Err() != nil {
		return empty, nil
	}
	reply, err := s.ProbeDiagnose(id, "plugin_list", map[string]any{})
	if err != nil || ctx.Err() != nil {
		return empty, err
	}
	plugins, ok := runtimePluginProjection(reply)
	if !ok {
		return empty, nil
	}
	confirmed, ok := s.runtimePluginProcess(ctx, before)
	if !ok || confirmed != process || ctx.Err() != nil {
		return empty, nil
	}
	after, ok, err := s.runtimePluginBinding(ctx, id)
	if err != nil || !ok || before != after || ctx.Err() != nil {
		return empty, err
	}
	return RuntimePluginList{InstanceID: id, PID: after.pid, Available: true, Plugins: plugins}, nil
}

// 不允许路径、命令、任意错误正文或凭据样式的字段进入清单。
var runtimePluginField = regexp.MustCompile(`^[\pL\pN_.+()#~-]{1,128}$`)

func safeRuntimePluginField(value string) bool {
	return len(value) <= 128 && runtimePluginField.MatchString(value) && !assistantContextFilterValueLooksSecret(value) &&
		!strings.HasPrefix(value, UserTokenPrefix) && !strings.HasPrefix(value, agentTokenPlaintextPrefix)
}

func runtimePluginProjection(reply *BusinessResult) ([]RuntimePlugin, bool) {
	var data struct {
		Available, PlatformUnsupported bool
		Plugins                        []struct {
			Name, Version string
			Enabled       *bool
		}
	}
	if reply == nil || decodeDiagnosticReply(reply, "plugin_list", &data) != "" || !data.Available ||
		data.PlatformUnsupported || data.Plugins == nil || len(data.Plugins) > 512 {
		return nil, false
	}
	seen := make(map[string]bool)
	plugins := make([]RuntimePlugin, 0, len(data.Plugins))
	for _, p := range data.Plugins {
		key := strings.ToLower(p.Name)
		if p.Enabled == nil || seen[key] || !safeRuntimePluginField(p.Name) || !safeRuntimePluginField(p.Version) {
			return nil, false
		}
		seen[key] = true
		plugins = append(plugins, RuntimePlugin{Name: p.Name, Version: p.Version, Enabled: *p.Enabled})
	}
	return plugins, true
}
