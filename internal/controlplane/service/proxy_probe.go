package service

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

const (
	AgentActionProxyProbeStatus = "agent.probe_proxy_status"
	AgentActionProxyProbeEnroll = "agent.probe_proxy_enroll"
)

// ProxyProbeState 中只保留用于复核的摘要和状态。磁盘身份与当前运行会话可能暂时不同。
type ProxyProbeState struct {
	InstanceID      uint   `json:"instanceId"`
	Platform        string `json:"platform"`
	JarSHA256       string `json:"jarSha256"`
	Revision        string `json:"revision"`
	IdentityState   string `json:"identityState"`
	Connected       bool   `json:"connected"`
	Changed         bool   `json:"changed"`
	RestartRequired bool   `json:"restartRequired"`
}

// ProxyProbeOperation 要求明确的平台与目标版本，调用者不能指定连接地址、文件路径和身份原文。
type ProxyProbeOperation struct {
	Platform, Mode, Revision string
}

func ParseProxyProbeOperation(args map[string]any, write bool) (ProxyProbeOperation, error) {
	var op ProxyProbeOperation
	op.Platform, _ = args["platform"].(string)
	if op.Platform != "bungeecord" && op.Platform != "velocity" {
		return op, errors.New("platform 必须是 bungeecord 或 velocity")
	}
	op.Mode = "inspect"
	if write {
		op.Mode, _ = args["mode"].(string)
		op.Revision, _ = args["expectedRevision"].(string)
		if (op.Mode != "attach" && op.Mode != "reissue") || !validProxyDigest(op.Revision) {
			return op, errors.New("请使用 attach 或 reissue，并提供检查返回的 expectedRevision")
		}
	}
	return op, nil
}

// ManageProxyProbe 在授权后再次校验实例绑定，旧节点或身份签发失败时不得退回文件上传。
func (s *ProbeUpdateService) ManageProxyProbe(ctx context.Context, id, nodeID uint, uuid, name string, op ProxyProbeOperation) (*ProxyProbeState, error) {
	var inst model.Instance
	if err := s.db.WithContext(ctx).Preload("Node").Where("id = ? AND node_id = ? AND uuid = ?", id, nodeID, uuid).First(&inst).Error; err != nil || inst.Name != name || uuid == "" {
		return nil, ErrApprovalTargetDrift
	}
	if inst.Type != model.InstanceTypeMinecraftJava || inst.Role != model.InstanceRoleProxy || (op.Platform != "velocity" && op.Platform != "bungeecord") {
		return nil, errors.New("需要明确平台的 Minecraft Java 代理实例")
	}
	for _, tag := range model.ParseTags(inst.Tags) {
		if strings.HasPrefix(tag, "platform:") && tag != "platform:"+op.Platform && !(op.Platform == "bungeecord" && tag == "platform:bc") {
			return nil, errors.New("实例平台标签与目标平台不一致")
		}
	}
	if inst.Node.WSPort <= 0 || inst.Node.WSPort > 65535 {
		return nil, errors.New("插件桥端口无效")
	}
	client, err := s.workerForDeployment(&inst)
	if err != nil {
		return nil, err
	}
	req := &workerpb.ManageProxyProbeRequest{InstanceUuid: uuid, Platform: op.Platform, Operation: op.Mode, ExpectedRevision: op.Revision, BridgePort: uint32(inst.Node.WSPort)}
	if op.Mode != "inspect" {
		if op.Mode != "attach" && op.Mode != "reissue" || !validProxyDigest(op.Revision) {
			return nil, errors.New("代理托管操作无效")
		}
		req.IdentityJson = s.buildManagedIdentity(uuid, inst.Node.WSPort)
		if req.IdentityJson == "" {
			return nil, errors.New("未能签发托管身份，未执行写入")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, probeDeployTimeout)
	defer cancel()
	res, err := client.Worker.ManageProxyProbe(ctx, req)
	if err != nil {
		switch status.Code(err) {
		case codes.Unimplemented:
			return nil, errors.New("当前 Worker 不支持代理身份管理，请先更新节点")
		case codes.Aborted:
			return nil, errors.New("代理身份或插件已变化，请重新检查")
		case codes.FailedPrecondition:
			return nil, errors.New("请检查平台配置、ServerProbe 插件、数据目录及桥身份；已有无效身份需明确补发")
		default:
			return nil, ErrProbeDeploymentUnconfirmed
		}
	}
	if res == nil || !validProxyDigest(res.JarSha256) || !validProxyDigest(res.Revision) ||
		(res.IdentityState != "missing" && res.IdentityState != "present" && res.IdentityState != "invalid") ||
		(op.Mode == "inspect" && res.Changed) || (op.Mode != "inspect" && res.IdentityState != "present") {
		return nil, ErrProbeDeploymentUnconfirmed
	}
	return &ProxyProbeState{InstanceID: id, Platform: op.Platform, JarSHA256: res.JarSha256, Revision: res.Revision,
		IdentityState: res.IdentityState, Connected: res.Connected, Changed: res.Changed, RestartRequired: res.Changed || (!res.Connected && res.IdentityState == "present")}, nil
}

func validProxyDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
