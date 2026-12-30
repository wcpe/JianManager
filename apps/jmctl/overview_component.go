package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/localipc"
)

// nil 表示未能观测。清单中的 Running 和 AutoStart 不能代替本次服务查询。
type overviewComponent struct {
	overviewTarget
	Managed        bool              `json:"managed"`
	InstallPhase   string            `json:"installPhase,omitempty"`
	Version        string            `json:"version,omitempty"`
	RuntimeVersion string            `json:"runtimeVersion,omitempty"`
	ProgramPath    string            `json:"programPath,omitempty"`
	ConfigPath     string            `json:"configPath,omitempty"`
	DataPath       string            `json:"dataPath,omitempty"`
	LogPath        string            `json:"logPath,omitempty"`
	DiskUsageMB    *int64            `json:"diskUsageMb,omitempty"`
	ServiceName    string            `json:"serviceName,omitempty"`
	ServiceState   string            `json:"serviceState"`
	AutoStart      *bool             `json:"autoStart"`
	Running        *bool             `json:"running"`
	PID            int               `json:"pid,omitempty"`
	Generation     uint64            `json:"generation,omitempty"`
	Ready          *bool             `json:"ready"`
	SetupRequired  *bool             `json:"setupRequired"`
	IdentitySaved  *bool             `json:"identitySaved"`
	NodeUUID       string            `json:"nodeUuid,omitempty"`
	TunnelOnline   *bool             `json:"tunnelOnline"`
	Reconnecting   *bool             `json:"reconnecting,omitempty"`
	Takeover       *overviewTakeover `json:"takeover,omitempty"`
	Bot            *jmctlBotReport   `json:"bot,omitempty"`
	Source         string            `json:"source"`
	ObservedAt     time.Time         `json:"observedAt"`
	Issues         []string          `json:"issues,omitempty"`
}

type overviewStatus struct {
	Role          string            `json:"role"`
	Version       string            `json:"version"`
	Ready         *bool             `json:"ready"`
	SetupRequired *bool             `json:"setupRequired"`
	IdentitySaved *bool             `json:"identitySaved"`
	NodeUUID      string            `json:"nodeUuid"`
	TunnelOnline  *bool             `json:"tunnelOnline"`
	Reconnecting  *bool             `json:"reconnecting,omitempty"`
	Takeover      *overviewTakeover `json:"takeover,omitempty"`
	Bot           *jmctlBotReport   `json:"bot,omitempty"`
}

type overviewTakeover struct {
	Pending   []string         `json:"pending"`
	Failed    []string         `json:"failed"`
	Recovered []string         `json:"recovered"`
	Unknown   bool             `json:"unknown"`
	Daemons   []daemonIdentity `json:"daemons"`
}

type overviewProbe struct {
	registration func(context.Context, string, jmctlManifestComponent) (registrationState, error)
	service      func(context.Context, serviceTarget) (serviceStatus, error)
	ipc          func(context.Context, componentTarget, int, uint64, string, any, any) (uint64, error)
}

func inspectOverviewComponent(target componentTarget, disk bool) overviewComponent {
	probe := overviewProbe{registration: registeredServiceState, service: queryManagedService, ipc: callComponentIPC}
	return probe.inspect(target, disk)
}

func (probe overviewProbe) inspect(target componentTarget, disk bool) overviewComponent {
	c := target.Component
	out := overviewComponent{
		overviewTarget: overviewTarget{Root: target.Root, Deployment: target.Manifest.DeploymentID, Role: c.Role, NodeName: c.NodeName},
		Managed:        c.Managed && c.InstallPhase != "detached", InstallPhase: c.InstallPhase, Version: c.Version,
		ServiceName: c.ServiceName, ServiceState: "unknown", Source: "manifest", ObservedAt: time.Now().UTC(),
		ProgramPath: filepath.Join(target.Root, filepath.FromSlash(c.ProgramPath)),
	}
	if (c.Role == "worker" && !validWorkerName(c.NodeName)) || (c.Role == "control-plane" && c.NodeName != "") {
		out.ServiceState = "conflict"
		out.Issues = []string{"清单组件标识无效，请核对安装记录"}
		return out
	}
	out.ConfigPath = componentConfigPath(target)
	out.DataPath = componentDataRoot(target)
	out.LogPath = componentLogPath(target)
	if !out.Managed {
		out.ServiceState = "detached"
		out.Issues = []string{"已解除托管，数据保留，请核对原安装记录后恢复"}
		return out
	}
	if c.InstallPhase == "pending-enrollment" {
		out.Issues = append(out.Issues, "安装记录显示节点接入尚未完成，请核对上次注册结果")
	}
	out.checkPaths(disk)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	registration, err := probe.registration(ctx, target.Root, c)
	if err != nil {
		out.serviceError(err)
		return out
	}
	out.AutoStart = &registration.AutoStart
	service, err := probe.service(ctx, serviceTarget{Name: c.Role, Unit: c.ServiceName, Scope: c.ServiceScope, Managed: true})
	if err != nil {
		out.serviceError(err)
		return out
	}
	out.Source = service.Source
	out.Running = &service.Running
	if !service.Running {
		out.ServiceState = "stopped"
		out.Issues = append(out.Issues, "服务已停止，请核对安装进度和服务日志")
		return out
	}
	out.ServiceState = "running"
	if service.PID <= 0 {
		out.Issues = append(out.Issues, "服务进程标识未知，未连接本机通道")
		return out
	}
	out.PID = service.PID
	var status overviewStatus
	generation, err := probe.ipc(ctx, target, service.PID, 0, "status", nil, &status)
	if err != nil {
		out.Issues = append(out.Issues, overviewIPCError(err))
		return out
	}
	if generation == 0 || status.Role != c.Role {
		out.Issues = append(out.Issues, "本机通道返回的角色或运行代次不符，请核对服务")
		return out
	}
	out.Source += "+ipc"
	out.Generation = generation
	out.applyStatus(status)
	return out
}

func (c *overviewComponent) serviceError(err error) {
	var issue string
	switch {
	case errors.Is(err, ErrServiceTargetUnknown):
		c.ServiceState = "unregistered"
		issue = "服务尚未注册，请核对安装进度"
	case errors.Is(err, ErrServiceNotManaged):
		c.ServiceState = "conflict"
		issue = "系统服务与清单归属不符，请核对程序、参数和工作目录"
	case errors.Is(err, ErrServicePermission), errors.Is(err, os.ErrPermission):
		issue = "没有查询服务的权限，请核对服务访问权限"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, ErrServiceTimeout):
		issue = "查询服务超时，请稍后重试"
	default:
		issue = "无法核验服务，请检查系统服务管理器"
	}
	c.Issues = append(c.Issues, issue)
}

func overviewIPCError(err error) string {
	// 仅显示已知类别，避免带出底层错误中的命令行、数据库或业务配置。
	switch {
	case localipc.IsCode(err, localipc.ErrorPermissionDenied), errors.Is(err, os.ErrPermission):
		return "本机通道权限不足，请核对服务访问权限"
	case localipc.IsCode(err, localipc.ErrorUnsupportedVersion):
		return "本机通道版本不兼容，请核对工具与组件版本"
	case localipc.IsCode(err, localipc.ErrorGenerationMismatch):
		return "组件已重启，请重新查询"
	case localipc.IsCode(err, localipc.ErrorTargetMismatch):
		return "本机通道身份不符，请核对服务归属"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded):
		return "本机通道查询超时，请稍后重试"
	default:
		return "本机通道查询失败，业务状态未知，请检查组件日志"
	}
}

func (c *overviewComponent) applyStatus(s overviewStatus) {
	c.RuntimeVersion = s.Version
	c.Ready = s.Ready
	if c.Version == "" || s.Version == "" {
		c.Issues = append(c.Issues, "组件版本未知，请核对安装清单和运行版本")
	} else if strings.TrimPrefix(s.Version, "v") != strings.TrimPrefix(c.Version, "v") {
		c.Issues = append(c.Issues, "运行版本与清单不符，请核对服务程序")
	}
	if s.Ready == nil || !*s.Ready {
		c.Issues = append(c.Issues, "组件未就绪或状态未知，请检查组件日志")
	}
	if c.Role == "control-plane" {
		c.SetupRequired = s.SetupRequired
		if s.SetupRequired == nil {
			c.Issues = append(c.Issues, "管理员初始化状态未知，请检查面板日志")
		} else if *s.SetupRequired {
			c.Issues = append(c.Issues, "等待管理员初始化，请在浏览器中打开面板继续")
		}
		return
	}
	c.NodeUUID, c.TunnelOnline, c.IdentitySaved = s.NodeUUID, s.TunnelOnline, s.IdentitySaved
	c.Reconnecting, c.Takeover, c.Bot = s.Reconnecting, s.Takeover, s.Bot
	if s.IdentitySaved == nil || !*s.IdentitySaved || s.NodeUUID == "" {
		c.Issues = append(c.Issues, "无法确认已保存的节点身份，请核对注册进度")
	}
	if s.Reconnecting != nil && *s.Reconnecting {
		c.Issues = append(c.Issues, "节点正在使用原身份重连面板，仍可预检本机停机影响")
	} else if s.TunnelOnline == nil || !*s.TunnelOnline {
		c.Issues = append(c.Issues, "隧道未连接或状态未知，请检查面板连接和节点日志")
	}
	if t := s.Takeover; t != nil {
		if t.Unknown {
			c.Issues = append(c.Issues, "无法核实守护实例的接管状态，请检查节点日志")
		}
		if len(t.Pending) != 0 {
			c.Issues = append(c.Issues, "守护实例接管中，请等待接管完成")
		}
		if len(t.Failed) != 0 {
			c.Issues = append(c.Issues, "存在未接管的守护实例，请核对实例和节点日志")
		}
	}
}
