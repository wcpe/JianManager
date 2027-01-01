package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// ApprovalConfirmation 是授权后解析出的真实审批目标，不包含可由服务端代填的确认参数。
type ApprovalConfirmation struct {
	TargetType string
	TargetID   string
	Evidence   map[string]any

	target confirmationTarget
	path   string
	force  bool
}

// 归档行和整机快照均不能仅靠实例配置指纹识别；另存可逐项比较的最小归属证据。
type confirmationTarget struct {
	Action       string `json:"action"`
	ID           uint   `json:"id"`
	UUID         string `json:"uuid"`
	NodeID       uint   `json:"nodeId,omitempty"`
	ArchivedAt   string `json:"archivedAt,omitempty"`
	SnapshotID   uint   `json:"snapshotId,omitempty"`
	SnapshotUUID string `json:"snapshotUuid,omitempty"`
	SnapshotName string `json:"snapshotName,omitempty"`
	BackupID     uint   `json:"backupId,omitempty"`
	// 路径/制品名/密钥引用进入确认证据，批准执行时若目标字段漂移必须失败关闭。
	Path      string `json:"path,omitempty"`
	Name      string `json:"name,omitempty"`
	SecretRef string `json:"secretRef,omitempty"`
}

// CheckApprovalConfirmation 供出票和批准执行共用。其它动作返回空目标，沿用各自的授权路径。
func (d ApprovalAdapterDeps) CheckApprovalConfirmation(p *AgentPrincipal, action string, args map[string]any) (*ApprovalConfirmation, error) {
	key := "id"
	switch action {
	case AgentActionInstanceSnapshotRollback:
		key = "snapshotId"
	case AgentActionProxyProbeEnroll, AgentActionInstanceKill, AgentActionInstanceDelete, AgentActionFileDelete, AgentActionNodePurgeArchived,
		AgentActionFileRollback, AgentActionConfigRollback, AgentActionPluginDelete, AgentActionSecretReveal:
	default:
		return nil, nil
	}
	if d.Agent == nil || p == nil {
		return nil, ErrAgentForbidden
	}
	id, err := confirmationID(args, key)
	if err != nil {
		return nil, err
	}
	if action == AgentActionNodePurgeArchived {
		return d.confirmArchivedNode(p, id, args)
	}

	var snap *model.InstanceSnapshot
	if action == AgentActionInstanceSnapshotRollback {
		if d.Snapshot == nil {
			return nil, fmt.Errorf("快照服务不可用")
		}
		snap, err = d.Snapshot.GetByID(id)
		if err != nil || snap.InstanceID == 0 {
			return nil, ErrAgentForbidden
		}
		id = snap.InstanceID
	}
	_, inst, err := d.Agent.AuthorizeInstanceAction(p, action, id)
	if err != nil || inst.NodeID == 0 {
		return nil, ErrAgentForbidden
	}
	c := &ApprovalConfirmation{
		TargetType: AgentResourceInstance, TargetID: fmt.Sprint(inst.ID),
		target: confirmationTarget{Action: action, ID: inst.ID, UUID: inst.UUID, NodeID: inst.NodeID},
	}
	switch action {
	case AgentActionProxyProbeEnroll:
		if _, err = ParseProxyProbeOperation(args, true); err != nil {
			return nil, err
		}
		err = exactApprovalConfirmation(args, "confirmInstanceName", inst.Name)
		c.target.Name = inst.Name
	case AgentActionInstanceKill, AgentActionInstanceDelete:
		if d.Instance == nil {
			return nil, fmt.Errorf("实例服务不可用")
		}
		err = exactApprovalConfirmation(args, "confirmInstanceName", inst.Name)
	case AgentActionFileDelete:
		if d.File == nil {
			return nil, fmt.Errorf("文件服务不可用")
		}
		c.path, err = payloadString(args, "path")
		if err == nil {
			err = ValidateNonRootInstancePath(c.path)
		}
		if err == nil {
			err = exactApprovalConfirmation(args, "confirmPath", c.path)
		}
		c.target.Path = c.path
	case AgentActionFileRollback:
		c.path, err = payloadString(args, "path")
		if err == nil {
			err = ValidateNonRootInstancePath(c.path)
		}
		if err == nil {
			err = exactApprovalConfirmation(args, "confirmPath", c.path)
		}
		c.target.Path = c.path
	case AgentActionConfigRollback:
		c.path, err = payloadString(args, "path")
		if err == nil {
			err = ValidateConfigInstancePath(c.path)
		}
		if err == nil {
			err = exactApprovalConfirmation(args, "confirmPath", c.path)
		}
		c.target.Path = c.path
	case AgentActionPluginDelete:
		name, nerr := payloadString(args, "name")
		if nerr != nil {
			err = nerr
		} else {
			dir, _ := payloadString(args, "dir")
			switch dir {
			case "", "plugins", "mods", "resourcepacks", "datapacks":
			default:
				err = fmt.Errorf("非法插件目录 %q", dir)
			}
			if err == nil {
				err = validatePluginFileName(normalizeDir(dir), name)
			}
			if err == nil {
				err = exactApprovalConfirmation(args, "confirmName", name)
			}
			c.target.Name = name
		}
	case AgentActionSecretReveal:
		ref, rerr := payloadString(args, "secretRef")
		if rerr != nil {
			err = rerr
		} else if _, _, ok := ParseSecretRef(ref); !ok {
			err = ErrSecretRefInvalid
		} else {
			err = exactApprovalConfirmation(args, "confirmSecretRef", ref)
			c.target.SecretRef = ref
		}
	case AgentActionInstanceSnapshotRollback:
		err = ConfirmSnapshotRollback(args, snap)
		if err == nil {
			err = d.Snapshot.checkApprovalBacking(snap)
		}
		c.target.SnapshotID, c.target.SnapshotUUID = snap.ID, snap.UUID
		c.target.SnapshotName, c.target.BackupID = snap.Name, snap.RootBackupID
	}
	if err != nil {
		return nil, err
	}
	c.Evidence = captureInstanceTargetSnapshot(d.Agent.db, inst, time.Now().UTC().Format(time.RFC3339))
	c.Evidence["confirmation"] = c.target
	return c, nil
}

func (d ApprovalAdapterDeps) confirmArchivedNode(p *AgentPrincipal, id uint, args map[string]any) (*ApprovalConfirmation, error) {
	if _, err := d.Agent.AuthorizeNodeAction(p, AgentActionNodePurgeArchived, id); err != nil {
		return nil, ErrAgentForbidden
	}
	if d.Node == nil {
		return nil, fmt.Errorf("节点服务不可用")
	}
	node, err := d.Node.GetArchived(id)
	if err != nil {
		return nil, ErrAgentForbidden
	}
	if err := exactApprovalConfirmation(args, "confirmNodeName", node.Name); err != nil {
		return nil, err
	}
	force, ok := args["force"].(bool)
	if _, supplied := args["force"]; supplied && !ok {
		return nil, fmt.Errorf("参数 force 须为布尔值")
	}
	target := confirmationTarget{
		Action: AgentActionNodePurgeArchived, ID: id, UUID: node.UUID,
		ArchivedAt: node.DeletedAt.UTC().Format(time.RFC3339Nano),
	}
	return &ApprovalConfirmation{
		TargetType: AgentResourceNode, TargetID: fmt.Sprint(id), target: target, force: force,
		Evidence: map[string]any{"kind": "archived_node", "id": id, "name": node.Name, "confirmation": target},
	}, nil
}

func confirmationID(args map[string]any, key string) (uint, error) {
	// 请求解码可能保留原始数字，冻结参数回读时则为浮点数。两次都必须是同一正整数。
	const largestExactID = 1<<53 - 1
	var id uint64
	switch n := args[key].(type) {
	case float64:
		if n > 0 && n <= largestExactID && n == float64(uint64(n)) {
			id = uint64(n)
		}
	case json.Number, int, int64, string:
		if parsed, err := strconv.ParseUint(fmt.Sprint(n), 10, strconv.IntSize); err == nil {
			id = parsed
		}
	}
	if id == 0 || id > largestExactID || id > uint64(^uint(0)) {
		return 0, fmt.Errorf("参数 %s 须为有效正整数", key)
	}
	return uint(id), nil
}

func exactApprovalConfirmation(args map[string]any, key, expected string) error {
	got, err := payloadString(args, key)
	if err != nil || strings.TrimSpace(got) == "" {
		return fmt.Errorf("缺少有效的确认参数 %s", key)
	}
	if got != expected {
		return fmt.Errorf("%s 与目标不一致，已拒绝执行", key)
	}
	return nil
}

// ConfirmSnapshotRollback 校验调用者提供的每个确认要素；不能用一个正确字段掩盖另一个错值。
func ConfirmSnapshotRollback(args map[string]any, snap *model.InstanceSnapshot) error {
	_, byID := args["confirmSnapshotId"]
	_, byName := args["confirmName"]
	if !byID && !byName {
		return fmt.Errorf("回滚须显式提供 confirmSnapshotId 或 confirmName")
	}
	if byID {
		id, err := confirmationID(args, "confirmSnapshotId")
		if err != nil || id != snap.ID {
			return fmt.Errorf("confirmSnapshotId 与目标快照不一致")
		}
	}
	if byName {
		return exactApprovalConfirmation(args, "confirmName", snap.Name)
	}
	return nil
}

// 恢复实际按底层备份的实例派发，因此必须在创建回滚前快照之前核实底链归属。
func (s *SnapshotService) checkApprovalBacking(snap *model.InstanceSnapshot) error {
	if s.backups == nil || s.instances == nil || !snap.Rollable() || snap.RootBackupID == 0 {
		return ErrSnapshotNotRollable
	}
	chain, err := s.backups.ResolveRestoreChain(snap.RootBackupID)
	if err != nil || len(chain) == 0 {
		return ErrSnapshotNotRollable
	}
	for _, backup := range chain {
		if backup.InstanceID != snap.InstanceID {
			return ErrAgentForbidden
		}
	}
	return nil
}

func (d ApprovalAdapterDeps) confirmationPrincipal(t *model.ApprovalTicket) (*AgentPrincipal, error) {
	if d.Agent == nil {
		return nil, ErrAgentForbidden
	}
	if t.TokenID != "" {
		p, err := d.loadTicketPrincipal(t)
		if err != nil || strconv.FormatUint(uint64(p.TokenID), 10) != t.TokenID || p.ActAsUserID != t.ApplicantUserID {
			return nil, ErrAgentForbidden
		}
		return p, nil
	}
	// 无持久令牌的委托仍须按原用户的当前权限执行，不能拿批准人的身份代办。
	if _, err := d.Agent.PrincipalForUser(t.ApplicantUserID); err != nil {
		return nil, ErrAgentForbidden
	}
	p, err := AssistantPrincipalForOwner(NewAuthzService(d.Agent.db), t.ApplicantUserID)
	if err != nil || p == nil {
		return nil, ErrAgentForbidden
	}
	return p, nil
}

// verifyConfirmedTicket 在批准回放时重建原主体、重算精确确认并比对冻结目标证据。
func (d ApprovalAdapterDeps) verifyConfirmedTicket(action string, t *model.ApprovalTicket, args map[string]any) (*AgentPrincipal, *ApprovalConfirmation, error) {
	p, err := d.confirmationPrincipal(t)
	if err != nil {
		return nil, nil, err
	}
	c, err := d.CheckApprovalConfirmation(p, action, args)
	if err != nil {
		return nil, nil, err
	}
	// 执行器的通用校验发生在异步任务入队前，派发时必须再核对当前指纹与归属。
	var frozen struct {
		Target  confirmationTarget `json:"confirmation"`
		Version string             `json:"version"`
	}
	if c == nil || c.TargetType != t.TargetType || c.TargetID != t.TargetID ||
		json.Unmarshal([]byte(t.Evidence), &frozen) != nil || frozen.Target != c.target {
		return nil, nil, ErrApprovalTargetDrift
	}
	if c.TargetType == AgentResourceInstance && c.Evidence["version"] != frozen.Version {
		return nil, nil, ErrApprovalTargetDrift
	}
	return p, c, nil
}

func (d ApprovalAdapterDeps) confirmedAdapter(action string) ApprovalAdapter {
	return func(ctx context.Context, t *model.ApprovalTicket, args map[string]any) error {
		_, c, err := d.verifyConfirmedTicket(action, t, args)
		if err != nil {
			return err
		}
		switch action {
		case AgentActionProxyProbeEnroll:
			op, e := ParseProxyProbeOperation(args, true)
			if e != nil {
				return e
			}
			_, err = d.ProbeUpdate.ManageProxyProbe(ctx, c.target.ID, c.target.NodeID, c.target.UUID, c.target.Name, op)
		case AgentActionInstanceKill:
			return d.Instance.KillForExpectedNode(c.target.ID, c.target.NodeID)
		case AgentActionInstanceDelete:
			return d.Instance.DeleteForExpectedNode(c.target.ID, c.target.NodeID)
		case AgentActionNodePurgeArchived:
			_, err = d.Node.Purge(c.target.ID, c.force)
		case AgentActionFileDelete:
			return d.File.DeleteFile(c.target.ID, c.path)
		case AgentActionInstanceSnapshotRollback:
			_, err = d.Snapshot.Rollback(ctx, c.target.SnapshotID, t.ApplicantUserID)
		default:
			return ErrApprovalNotRegistered
		}
		return err
	}
}
