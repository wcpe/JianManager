package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 只记录控制面派发的请求，不启动进程、不读写工作目录。
type confirmationWorker struct {
	workerpb.WorkerServiceClient
	calls           chan string
	hasDeleteTarget bool
}

func (w *confirmationWorker) KillInstance(_ context.Context, r *workerpb.InstanceActionRequest, _ ...grpc.CallOption) (*workerpb.InstanceActionResponse, error) {
	w.calls <- "kill:" + r.InstanceUuid
	return &workerpb.InstanceActionResponse{Success: true}, nil
}

func (w *confirmationWorker) RemoveInstance(_ context.Context, r *workerpb.RemoveInstanceRequest, _ ...grpc.CallOption) (*workerpb.RemoveInstanceResponse, error) {
	w.calls <- "remove:" + r.InstanceUuid
	return &workerpb.RemoveInstanceResponse{Success: true}, nil
}

func (w *confirmationWorker) CheckPathAccess(_ context.Context, r *workerpb.CheckPathAccessRequest, _ ...grpc.CallOption) (*workerpb.CheckPathAccessResponse, error) {
	exists := w.hasDeleteTarget && r.InstanceUuid == "room" && r.Path == "data/test"
	return &workerpb.CheckPathAccessResponse{Success: true, Exists: exists}, nil
}

func (w *confirmationWorker) WriteFile(_ context.Context, r *workerpb.WriteFileRequest, _ ...grpc.CallOption) (*workerpb.WriteFileResponse, error) {
	w.calls <- fmt.Sprintf("write:%s:%s:%d", r.InstanceUuid, r.Path, len(r.Content))
	return &workerpb.WriteFileResponse{Success: true}, nil
}

func (w *confirmationWorker) RenameFile(_ context.Context, r *workerpb.RenameFileRequest, _ ...grpc.CallOption) (*workerpb.RenameFileResponse, error) {
	if !w.hasDeleteTarget {
		return &workerpb.RenameFileResponse{Success: false, Error: "删除目标不存在"}, nil
	}
	w.calls <- "rename:" + r.InstanceUuid + ":" + r.OldPath + ":" + r.NewPath
	return &workerpb.RenameFileResponse{Success: true}, nil
}

func (w *confirmationWorker) DeleteFile(_ context.Context, r *workerpb.DeleteFileRequest, _ ...grpc.CallOption) (*workerpb.DeleteFileResponse, error) {
	w.calls <- "delete:" + r.InstanceUuid + ":" + r.Path
	return &workerpb.DeleteFileResponse{Success: true}, nil
}

func (w *confirmationWorker) CreateBackup(_ context.Context, r *workerpb.CreateBackupRequest, _ ...grpc.CallOption) (*workerpb.CreateBackupResponse, error) {
	w.calls <- "backup:" + r.InstanceUuid
	return &workerpb.CreateBackupResponse{Success: true, RelPath: "backups/before.tar.gz"}, nil
}

func (w *confirmationWorker) RestoreBackup(_ context.Context, r *workerpb.RestoreBackupRequest, _ ...grpc.CallOption) (*workerpb.RestoreBackupResponse, error) {
	w.calls <- fmt.Sprintf("restore:%s:%v", r.InstanceUuid, r.RelPaths)
	return &workerpb.RestoreBackupResponse{Success: true}, nil
}

type confirmationRig struct {
	db   *gorm.DB
	deps ToolDeps
	p    *service.AgentPrincipal
	exec *service.ApprovalExecutor
	work *confirmationWorker
}

func newConfirmationRig(t *testing.T) *confirmationRig {
	t.Helper()
	db := newStatelessTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.Node{}, &model.Instance{}, &model.InstanceBinaryBinding{}, &model.Backup{}, &model.InstanceSnapshot{},
		&model.ApprovalTicket{}, &model.ApprovalReceipt{}, &model.GroupInstance{}, &model.InstanceGroupMember{}, &model.NetworkMember{},
		&model.ServerRegistration{}, &model.InstanceCrashSnapshot{}, &model.PlatformSetting{},
	))
	node := &model.Node{ID: 8, UUID: "active-node", Name: "活动节点", Status: model.NodeStatusOnline}
	archived := &model.Node{ID: 9, UUID: "archived-node", Name: "归档节点"}
	require.NoError(t, db.Create(node).Error)
	require.NoError(t, db.Create(archived).Error)
	require.NoError(t, db.Delete(archived).Error)
	// 快照、归属实例和节点的数字刻意互不相同，授权仅靠节点范围继承。
	require.NoError(t, db.Create(&model.Instance{ID: 11, UUID: "room", NodeID: node.ID, Name: "Room", WorkDir: "instances/room", Type: model.InstanceTypeGeneric, Status: model.InstanceStatusStopped}).Error)
	require.NoError(t, db.Create(&model.Backup{ID: 31, InstanceID: 11, FilePath: "backups/target.tar.gz", Status: model.BackupStatusCompleted}).Error)
	require.NoError(t, db.Create(&model.InstanceSnapshot{ID: 21, InstanceID: 11, Name: "目标快照", State: model.SnapshotStateCompleted, RootBackupID: 31}).Error)
	worker := &confirmationWorker{calls: make(chan string, 16)}
	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest(node.UUID, worker)
	instances := service.NewInstanceService(db, service.NewGroupService(db), pool)
	t.Cleanup(instances.Shutdown)
	d := ToolDeps{
		Agent: service.NewAgentTokenService(db), Approval: service.NewApprovalService(db),
		Instance: instances, Node: service.NewNodeService(db), File: service.NewFileService(db, pool),
		Snapshot: service.NewSnapshotService(db, service.NewBackupService(db, pool), instances),
	}
	tok, _, err := d.Agent.Issue(service.IssueAgentTokenRequest{
		Name: "confirmation", CreatedBy: 1, PolicyVersion: service.AgentPolicyVersionV2,
		ScopedNodeIDs: []uint{node.ID, archived.ID}, CapabilitiesProvided: true,
		Capabilities: []string{service.AgentCapabilityInstanceDestructive, service.AgentCapabilityNodeDestructive,
			service.AgentCapabilityInstanceContent, service.AgentCapabilityInstanceWrite},
	})
	require.NoError(t, err)
	p, err := d.Agent.PrincipalByID(tok.ID)
	require.NoError(t, err)
	ex := service.NewApprovalExecutor(db, d.Approval, nil)
	ex.SetTargetVerifier(service.VerifyTargetDrift(instances, d.Node))
	service.RegisterApprovalAdapters(ex, service.ApprovalAdapterDeps{
		Instance: instances, Node: d.Node, Snapshot: d.Snapshot, File: d.File, Agent: d.Agent,
	})
	return &confirmationRig{db, d, p, ex, worker}
}

func (r *confirmationRig) submit(t *testing.T, name string, args map[string]any) *model.ApprovalTicket {
	t.Helper()
	res := CallTool(t.Context(), r.deps, r.p, name, args)
	require.False(t, res.IsError, firstText(res))
	var result struct {
		Status    string `json:"status"`
		TicketID  uint   `json:"ticketId"`
		RequestID string `json:"requestId"`
	}
	require.NoError(t, json.Unmarshal([]byte(firstText(res)), &result))
	require.Equal(t, "awaiting_approval", result.Status)
	require.NotZero(t, result.TicketID)
	ticket, err := r.deps.Approval.GetApproval(result.TicketID, nil)
	require.NoError(t, err)
	require.Equal(t, ticket.UUID, result.RequestID)
	require.Equal(t, model.ApprovalStatusPending, ticket.Status)
	require.Empty(t, r.work.calls)
	return ticket
}

func (r *confirmationRig) approve(t *testing.T, id uint, success bool) {
	t.Helper()
	_, err := r.deps.Approval.Decide(t.Context(), service.DecideApprovalParams{TicketID: id, ActorUserID: 2, Approve: true})
	require.NoError(t, err)
	err = r.exec.Execute(t.Context(), id)
	want := model.ApprovalStatusSucceeded
	if success {
		require.NoError(t, err)
	} else {
		require.Error(t, err)
		want = model.ApprovalStatusFailed
	}
	ticket, err := r.deps.Approval.GetApproval(id, nil)
	require.NoError(t, err)
	require.Equal(t, want, ticket.Status)
}

func (r *confirmationRig) checkCalls(t *testing.T, want ...string) {
	t.Helper()
	// 强制结束会异步派发；等待委托退场后才能断言次数和没有副作用。
	r.deps.Instance.Shutdown()
	require.Len(t, r.work.calls, len(want))
	for _, call := range want {
		require.Equal(t, call, <-r.work.calls)
	}
}

func (r *confirmationRig) checkNoTicket(t *testing.T) {
	t.Helper()
	var count int64
	require.NoError(t, r.db.Model(&model.ApprovalTicket{}).Count(&count).Error)
	require.Zero(t, count)
}

// TestApprovalConfirmRejectsBeforeTicket 两种模式都不得接受缺失、冲突或被模糊匹配的确认。
func TestApprovalConfirmRejectsBeforeTicket(t *testing.T) {
	for _, dev := range []bool{false, true} {
		t.Run(fmt.Sprintf("开发模式=%v", dev), func(t *testing.T) {
			r := newConfirmationRig(t)
			r.deps.DevMode = dev
			for _, tc := range []struct {
				name string
				args map[string]any
			}{
				{"instance_kill", map[string]any{"id": 0, "confirmInstanceName": "Room"}},
				{"instance_kill", map[string]any{"id": 11.5, "confirmInstanceName": "Room"}},
				{"instance_kill", map[string]any{"id": 11}},
				{"instance_kill", map[string]any{"id": 11, "confirmInstanceName": "room"}},
				{"instance_delete", map[string]any{"id": 11, "confirmInstanceName": "Room "}},
				{"instance_delete", map[string]any{"id": 11, "confirmInstanceName": true}},
				{"node_purge_archived", map[string]any{"id": 8, "confirmNodeName": "活动节点"}},
				{"node_purge_archived", map[string]any{"id": 9, "confirmNodeName": "活动节点"}},
				{"node_purge_archived", map[string]any{"id": 9, "confirmNodeName": "归档节点", "force": "true"}},
				{"file_delete", map[string]any{"id": 11, "path": "file"}},
				{"file_delete", map[string]any{"id": 11, "path": "file", "confirmPath": "file "}},
				{"file_delete", map[string]any{"id": 11, "path": ".", "confirmPath": "."}},
				{"instance_snapshot_rollback", map[string]any{"snapshotId": 21}},
				{"instance_snapshot_rollback", map[string]any{"snapshotId": 21, "confirmName": " 目标快照"}},
				{"instance_snapshot_rollback", map[string]any{"snapshotId": 21, "confirmSnapshotId": 21, "confirmName": "错"}},
				{"instance_snapshot_rollback", map[string]any{"snapshotId": 21, "confirmSnapshotId": 0, "confirmName": "目标快照"}},
				{"instance_snapshot_rollback", map[string]any{"snapshotId": 21, "confirmSnapshotId": 21, "confirmName": true}},
			} {
				res := CallTool(t.Context(), r.deps, r.p, tc.name, tc.args)
				require.True(t, res.IsError, "%s：%v 不得受理", tc.name, tc.args)
			}
			r.checkNoTicket(t)
			r.checkCalls(t)
			_, err := r.deps.Node.GetArchived(9)
			require.NoError(t, err)
		})
	}
}

// TestApprovalConfirmAuthorizationPrecedesComparison 未授权时不能从确认错误推断目标信息。
func TestApprovalConfirmAuthorizationPrecedesComparison(t *testing.T) {
	r := newConfirmationRig(t)
	// 同号实例和调用方额外给出的 id 都不代表快照实际归属。
	r.p.ScopedInstanceIDs = []uint{21, 22}
	r.p.ScopedNodeIDs = nil
	for _, dev := range []bool{false, true} {
		r.deps.DevMode = dev
		for _, tc := range []struct {
			name string
			args map[string]any
		}{
			{"instance_kill", map[string]any{"id": 11}},
			{"instance_delete", map[string]any{"id": 11}},
			{"node_purge_archived", map[string]any{"id": 9}},
			{"file_delete", map[string]any{"id": 11, "path": "."}},
			{"instance_snapshot_rollback", map[string]any{"snapshotId": 21, "id": 22, "confirmSnapshotId": 21}},
			{"instance_snapshot_rollback", map[string]any{"snapshotId": 22}},
		} {
			res := CallTool(t.Context(), r.deps, r.p, tc.name, tc.args)
			require.True(t, res.IsError, tc.name)
			require.Equal(t, firstText(toolForbidden(service.ErrAgentForbidden)), firstText(res), tc.name)
		}
	}
	r.checkNoTicket(t)
	r.checkCalls(t)
}

func (r *confirmationRig) seedDeleteTarget(t *testing.T) {
	t.Helper()
	require.NoError(t, r.db.AutoMigrate(&model.FileVersion{}, &model.FileTrashEntry{}))
	require.NoError(t, r.db.Create(&model.FileVersion{ID: 41, InstanceID: 11, FilePath: "data/test"}).Error)
	r.work.hasDeleteTarget = true
}

func TestApprovalConfirmFileDeleteRechecksTarget(t *testing.T) {
	for _, tc := range []struct {
		name    string
		missing bool
	}{
		{"审批期间文件消失", true},
		{"审批期间版本变化", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newConfirmationRig(t)
			r.seedDeleteTarget(t)
			ticket := r.submit(t, "file_delete", map[string]any{
				"id": 11, "path": "data/test", "confirmPath": "data/test", "expectedRevision": 41,
			})
			if tc.missing {
				r.work.hasDeleteTarget = false
			} else {
				require.NoError(t, r.db.Create(&model.FileVersion{ID: 42, InstanceID: 11, FilePath: "data/test"}).Error)
			}
			r.approve(t, ticket.ID, false)
			r.checkCalls(t)
			var count int64
			require.NoError(t, r.db.Model(&model.FileTrashEntry{}).Count(&count).Error)
			require.Zero(t, count)
		})
	}
}

// TestApprovalConfirmDispatchesOnlyAfterDecision 用真实审批状态机验证待审无副作用、批准后只派发一次。
func TestApprovalConfirmDispatchesOnlyAfterDecision(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  map[string]any
		calls []string
	}{
		{"instance_kill", map[string]any{"id": 11, "confirmInstanceName": "Room"}, []string{"kill:room"}},
		{"instance_delete", map[string]any{"id": 11, "confirmInstanceName": "Room"}, []string{"remove:room"}},
		{"file_delete", map[string]any{"id": 11, "path": "data/test", "confirmPath": "data/test", "expectedRevision": 41}, nil},
		{"instance_snapshot_rollback", map[string]any{"snapshotId": 21, "confirmName": "目标快照"}, []string{"backup:room", "restore:room:[backups/target.tar.gz]"}},
		{"instance_snapshot_rollback", map[string]any{"snapshotId": 21, "confirmSnapshotId": 21}, []string{"backup:room", "restore:room:[backups/target.tar.gz]"}},
	} {
		label := tc.name
		if _, byName := tc.args["confirmName"]; byName {
			label += "按名称"
		}
		t.Run(label, func(t *testing.T) {
			r := newConfirmationRig(t)
			if tc.name == "instance_kill" {
				require.NoError(t, r.db.Model(&model.Instance{}).Where("id = ?", 11).Update("status", model.InstanceStatusRunning).Error)
			}
			if tc.name == "file_delete" {
				r.seedDeleteTarget(t)
			}
			ticket := r.submit(t, tc.name, tc.args)
			require.Equal(t, "instance", ticket.TargetType)
			require.Equal(t, "11", ticket.TargetID)
			frozen, err := json.Marshal(tc.args)
			require.NoError(t, err)
			require.JSONEq(t, string(frozen), ticket.PayloadFrozen)
			inst, err := r.deps.Instance.GetByID(11)
			require.NoError(t, err)
			if tc.name == "instance_kill" {
				require.Equal(t, model.InstanceStatusRunning, inst.Status)
			}
			r.approve(t, ticket.ID, true)
			require.Error(t, r.exec.Execute(t.Context(), ticket.ID), "重复执行不能再次派发")
			if tc.name == "file_delete" {
				// 普通删除通过移动入回收站完成，记录的目标必须与实际派发完全一致。
				var trash []model.FileTrashEntry
				require.NoError(t, r.db.Find(&trash).Error)
				require.Len(t, trash, 1)
				require.Equal(t, uint(11), trash[0].InstanceID)
				require.Equal(t, "data/test", trash[0].OriginalPath)
				trashName, ok := strings.CutPrefix(trash[0].TrashPath, ".jianmanager-trash/")
				require.True(t, ok)
				_, err = uuid.Parse(trashName)
				require.NoError(t, err)
				r.checkCalls(t, "write:room:.jianmanager-trash/.keep:0", "rename:room:data/test:"+trash[0].TrashPath)
			} else {
				r.checkCalls(t, tc.calls...)
			}
		})
	}
}

// TestApprovalConfirmKillDevAndUnavailable 缺审批服务时只有开发模式可经原工具执行。
func TestApprovalConfirmKillDevAndUnavailable(t *testing.T) {
	r := newConfirmationRig(t)
	r.deps.Approval = nil
	args := map[string]any{"id": 11, "confirmInstanceName": "Room"}
	res := CallTool(t.Context(), r.deps, r.p, "instance_kill", args)
	require.True(t, res.IsError)
	require.Contains(t, firstText(res), "审批服务")
	r.deps.DevMode = true
	res = CallTool(t.Context(), r.deps, r.p, "instance_kill", args)
	require.False(t, res.IsError, firstText(res))
	r.checkNoTicket(t)
	r.checkCalls(t, "kill:room")
}

// TestApprovalConfirmSnapshotLog 按快照记录调用，不能用调用方额外提供的编号冒充授权目标。
func TestApprovalConfirmSnapshotLog(t *testing.T) {
	r := newConfirmationRig(t)
	h := NewHandler(NewSSEConnRegistry(), r.deps, service.NewAgentCallLogService(r.db))
	for _, tc := range []struct {
		args, kind, id string
	}{
		{`{"id":22,"snapshotId":21,"confirmSnapshotId":21}`, "snapshot", "21"},
		{`{"id":11,"confirmSnapshotId":21}`, "", ""},
		{`{"snapshotId":22,"confirmSnapshotId":22}`, "", ""},
	} {
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"instance_snapshot_rollback","arguments":%s}}`, tc.args)
		c, w := newMCPContext(http.MethodPost, "/api/v1/mcp", body, "", r.p)
		h.HandleStreamablePOST(c)
		require.Equal(t, http.StatusOK, w.Code)
		var row model.AgentCallLog
		require.NoError(t, r.db.Last(&row).Error)
		require.Equal(t, tc.kind, row.TargetType)
		require.Equal(t, tc.id, row.TargetID)
		require.Equal(t, tc.id != "", row.Success)
	}
	var tickets []model.ApprovalTicket
	require.NoError(t, r.db.Find(&tickets).Error)
	require.Len(t, tickets, 1)
	require.Equal(t, "instance", tickets[0].TargetType)
	require.Equal(t, "11", tickets[0].TargetID)
	r.checkCalls(t)
}

// TestApprovalConfirmPurgePreservesForce 归档清理只能按原申请决定是否级联。
func TestApprovalConfirmPurgePreservesForce(t *testing.T) {
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprintf("级联=%v", force), func(t *testing.T) {
			r := newConfirmationRig(t)
			args := map[string]any{"id": 9, "confirmNodeName": "归档节点", "force": force}
			ticket := r.submit(t, "node_purge_archived", args)
			require.Equal(t, "node", ticket.TargetType)
			require.Equal(t, "9", ticket.TargetID)
			_, err := r.deps.Node.GetArchived(9)
			require.NoError(t, err)
			require.NoError(t, r.db.Create(&model.Instance{NodeID: 9, Name: "残留实例", UUID: "residual"}).Error)
			r.approve(t, ticket.ID, force)
			_, err = r.deps.Node.GetArchived(9)
			if force {
				require.ErrorIs(t, err, service.ErrNodeNotFound)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// TestApprovalConfirmReplayRejectsDrift 批准前主体、归属或已确认对象改变都不得再派发。
func TestApprovalConfirmReplayRejectsDrift(t *testing.T) {
	for _, tc := range []struct {
		name   string
		tool   string
		args   map[string]any
		change func(*confirmationRig) error
	}{
		{"撤销授权", "file_delete", map[string]any{"id": 11, "path": "file", "confirmPath": "file"}, func(r *confirmationRig) error {
			return r.deps.Agent.Revoke(r.p.TokenID)
		}},
		{"票据换目标", "file_delete", map[string]any{"id": 11, "path": "file", "confirmPath": "file"}, func(r *confirmationRig) error {
			return r.db.Model(&model.ApprovalTicket{}).Where("action = ?", "file_delete").Update("target_id", "12").Error
		}},
		{"同目标动作改变", "instance_kill", map[string]any{"id": 11, "confirmInstanceName": "Room"}, func(r *confirmationRig) error {
			return r.db.Model(&model.ApprovalTicket{}).Where("action = ?", "instance_kill").Update("action", "instance_delete").Error
		}},
		{"旧票无证据", "instance_delete", map[string]any{"id": 11, "confirmInstanceName": "Room"}, func(r *confirmationRig) error {
			return r.db.Model(&model.ApprovalTicket{}).Where("action = ?", "instance_delete").Update("evidence", "{}").Error
		}},
		{"底链换属", "instance_snapshot_rollback", map[string]any{"snapshotId": 21, "confirmSnapshotId": 21}, func(r *confirmationRig) error {
			return r.db.Model(&model.Backup{}).Where("id = ?", 31).Update("instance_id", 12).Error
		}},
		{"实例迁移", "instance_kill", map[string]any{"id": 11, "confirmInstanceName": "Room"}, func(r *confirmationRig) error {
			return r.db.Model(&model.Instance{}).Where("id = ?", 11).Update("node_id", 9).Error
		}},
		{"归档节点改名", "node_purge_archived", map[string]any{"id": 9, "confirmNodeName": "归档节点"}, func(r *confirmationRig) error {
			return r.db.Unscoped().Model(&model.Node{}).Where("id = ?", 9).Update("name", "新名称").Error
		}},
		{"快照改名", "instance_snapshot_rollback", map[string]any{"snapshotId": 21, "confirmName": "目标快照"}, func(r *confirmationRig) error {
			return r.db.Model(&model.InstanceSnapshot{}).Where("id = ?", 21).Update("name", "新名称").Error
		}},
		{"快照换属", "instance_snapshot_rollback", map[string]any{"snapshotId": 21, "confirmSnapshotId": 21}, func(r *confirmationRig) error {
			if err := r.db.Create(&model.Instance{ID: 12, UUID: "other", Name: "同节点另一实例", NodeID: 8}).Error; err != nil {
				return err
			}
			return r.db.Model(&model.InstanceSnapshot{}).Where("id = ?", 21).Update("instance_id", 12).Error
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newConfirmationRig(t)
			ticket := r.submit(t, tc.tool, tc.args)
			require.NoError(t, tc.change(r))
			r.approve(t, ticket.ID, false)
			r.checkCalls(t)
			_, err := r.deps.Node.GetArchived(9)
			require.NoError(t, err)
		})
	}
}

// TestApprovalConfirmReplayRejectsInvalidFrozenArguments 保持目标证据和散列合法，单独验证回放时的确认检查。
func TestApprovalConfirmReplayRejectsInvalidFrozenArguments(t *testing.T) {
	for _, tc := range []struct {
		name, field string
		args        map[string]any
		bad         any
	}{
		{"instance_delete", "confirmInstanceName", map[string]any{"id": 11, "confirmInstanceName": "Room"}, nil},
		{"instance_kill", "confirmInstanceName", map[string]any{"id": 11, "confirmInstanceName": "Room"}, "room"},
		{"node_purge_archived", "confirmNodeName", map[string]any{"id": 9, "confirmNodeName": "归档节点"}, "其他节点"},
		{"file_delete", "confirmPath", map[string]any{"id": 11, "path": "file", "confirmPath": "file"}, "other"},
		{"instance_snapshot_rollback", "confirmSnapshotId", map[string]any{"snapshotId": 21, "confirmSnapshotId": 21}, 11},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newConfirmationRig(t)
			valid := r.submit(t, tc.name, tc.args)
			var evidence map[string]any
			require.NoError(t, json.Unmarshal([]byte(valid.Evidence), &evidence))
			if tc.bad == nil {
				delete(tc.args, tc.field)
			} else {
				tc.args[tc.field] = tc.bad
			}
			ticket, _, err := r.deps.Approval.SubmitApproval(service.SubmitApprovalParams{
				ApplicantKind: valid.ApplicantKind, ApplicantUserID: valid.ApplicantUserID, TokenID: valid.TokenID,
				Action: tc.name, TargetType: valid.TargetType, TargetID: valid.TargetID, Reason: "核对冻结参数",
				Payload: tc.args, Evidence: evidence,
			})
			require.NoError(t, err)
			r.approve(t, ticket.ID, false)
			r.checkCalls(t)
		})
	}
}

// TestApprovalConfirmDelegatedReplay 委托无令牌时也要在执行前确认原用户仍可执行。
func TestApprovalConfirmDelegatedReplay(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("停用=%v", disabled), func(t *testing.T) {
			r := newConfirmationRig(t)
			require.NoError(t, r.db.AutoMigrate(&model.User{}, &model.RoleTemplate{}, &model.RolePermission{},
				&model.UserRoleBinding{}, &model.UserPermissionOverride{}, &model.Group{}, &model.GroupMember{}))
			user := &model.User{Username: "operator", Role: model.RolePlatformAdmin, Status: model.UserStatusActive}
			require.NoError(t, r.db.Create(user).Error)
			p, err := service.AssistantPrincipalForOwner(service.NewAuthzService(r.db), user.ID)
			require.NoError(t, err)
			require.NotNil(t, p)
			r.p = p
			ticket := r.submit(t, "instance_kill", map[string]any{"id": 11, "confirmInstanceName": "Room"})
			require.Empty(t, ticket.TokenID)
			if disabled {
				require.NoError(t, r.db.Model(user).Update("status", model.UserStatusDisabled).Error)
			}
			r.approve(t, ticket.ID, !disabled)
			if disabled {
				r.checkCalls(t)
			} else {
				r.checkCalls(t, "kill:room")
			}
		})
	}
}
