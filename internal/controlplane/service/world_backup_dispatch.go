package service

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

var worldDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)

// dispatch 仅在将要调用受信通道时展开口令。请求、执行器输出与底层错误都不进入任务日志。
func (s *WorldBackupService) dispatch(ctx context.Context, job *worldJob) ([]string, string) {
	run, p := &job.run, &job.policy
	inst, err := s.store.instance(run.InstanceID)
	if err != nil || inst.Status != model.InstanceStatusStopped || inst.UUID != run.InstanceUUID || inst.NodeID != job.task.NodeID {
		return nil, "INSTANCE_NOT_STOPPED"
	}
	var node model.Node
	if err := s.store.db.Select("uuid").Where("id = ?", inst.NodeID).Take(&node).Error; err != nil {
		return nil, "NODE_OFFLINE"
	}
	client, ok := s.pool.Get(node.UUID)
	if !ok {
		return nil, "NODE_OFFLINE"
	}
	if !validWorldPolicy(p) {
		return nil, "INVALID_POLICY"
	}
	st, location, err := s.store.worldStorage(p, inst.UUID)
	if err != nil {
		return nil, "INVALID_POLICY"
	}
	if location != run.Location {
		return nil, "REPOSITORY_MISMATCH"
	}
	repo, known, err := s.store.history(run, p.KeepLast > 0)
	if err != nil {
		return nil, "INTERNAL_ERROR"
	}
	storage, err := resolveBackupStorageSpec(st)
	// 密码与备份渠道凭证同一路径解析：环境变量优先、etc/<变量名>.key 密钥文件回落——
	// 否则环境变量缺失时即使已落盘密钥文件也只会得到空串，被误判为授权失败。
	password, pwErr := resolveEnvRef("${" + p.PasswordEnv + "}")
	if err != nil || pwErr != nil || storage.AccessKey == "" || storage.SecretKey == "" || strings.TrimSpace(password) == "" || password == storage.AccessKey || password == storage.SecretKey {
		return nil, "AUTH_FAILED"
	}
	req := &workerpb.CreateWorldBackupRequest{InstanceUuid: run.InstanceUUID, RunId: run.RunID, WorldDirs: p.WorldDirs, PluginDirs: p.PluginDirs, Storage: storage, Password: password, ExpectedRepositoryId: repo, KnownSnapshotIds: known, KeepLast: int32(p.KeepLast)}
	s.tasks.SetStage(run.TaskID, 30, "节点正在核对目录并创建加密快照")
	if ctx.Err() != nil {
		return nil, "INTERRUPTED"
	}
	resp, err := client.Worker.CreateWorldBackup(ctx, req)
	if err != nil {
		switch {
		case status.Code(err) == codes.Unimplemented:
			return nil, "WORKER_UNSUPPORTED"
		case status.Code(err) == codes.FailedPrecondition:
			return nil, "TRANSPORT_UNTRUSTED"
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded), status.Code(err) == codes.Canceled, status.Code(err) == codes.DeadlineExceeded:
			return nil, "INTERRUPTED"
		case status.Code(err) == codes.Unavailable, isClosedChannelError(err):
			return nil, "NODE_OFFLINE"
		default:
			return nil, "INTERNAL_ERROR"
		}
	}
	return acceptWorldReceipt(run, req, resp)
}

// isClosedChannelError 识别隧道库在通道关闭时返回的普通错误（非 gRPC status）。
// grpctunnel 在通道关闭后以 errors.New("channel is closed") 拒绝新流；
// 重连交叠窗口内旧通道可能刚关闭，对节点调用而言等价于节点离线。
func isClosedChannelError(err error) bool {
	if err == nil || status.Code(err) != codes.Unknown {
		return false
	}
	return strings.Contains(err.Error(), "channel is closed")
}

// acceptWorldReceipt 校验成功证明和保留结果。任何错误均不能让未经确认的标识进入后续清理范围。
func acceptWorldReceipt(run *model.WorldBackupRun, req *workerpb.CreateWorldBackupRequest, resp *workerpb.CreateWorldBackupResponse) ([]string, string) {
	if resp == nil {
		return nil, "INTERNAL_ERROR"
	}
	if !resp.Success {
		switch resp.ErrorCode {
		case "INSTANCE_NOT_STOPPED", "BACKUP_IN_PROGRESS", "INVALID_PATH", "TOOL_MISSING", "AUTH_FAILED", "REPOSITORY_UNAVAILABLE", "REPOSITORY_MISMATCH", "SOURCE_CHANGED", "INSUFFICIENT_SPACE", "UPLOAD_FAILED", "INTERRUPTED", "WORKER_UNSUPPORTED":
			return nil, resp.ErrorCode
		default:
			return nil, "INTERNAL_ERROR"
		}
	}
	if req.ExpectedRepositoryId != "" && req.ExpectedRepositoryId != resp.RepositoryId {
		return nil, "REPOSITORY_MISMATCH"
	}
	if !worldDigest.MatchString(resp.RepositoryId) || !worldDigest.MatchString(resp.SnapshotId) || slices.Contains(req.KnownSnapshotIds, resp.SnapshotId) ||
		resp.FileCount <= 0 || resp.TotalBytes < 0 || resp.AddedBytes < 0 || (resp.ErrorCode != "" && resp.ErrorCode != "RETENTION_FAILED") {
		return nil, "INTERNAL_ERROR"
	}
	run.State, run.RepositoryID, run.SnapshotID = "succeeded", resp.RepositoryId, resp.SnapshotId
	run.FileCount, run.TotalBytes, run.AddedBytes = resp.FileCount, resp.TotalBytes, resp.AddedBytes
	run.Retention = resp.Retention
	if resp.Retention == "failed" || resp.ErrorCode == "RETENTION_FAILED" || (resp.Retention != "skipped" && resp.Retention != "succeeded") || (req.KeepLast == 0 && resp.Retention != "skipped") {
		run.Retention, run.ErrorCode = "failed", "RETENTION_FAILED"
	}
	if len(resp.RemovedSnapshotIds) == 0 {
		return nil, ""
	}
	if req.KeepLast <= 0 || req.ExpectedRepositoryId == "" || (resp.Retention != "succeeded" && resp.Retention != "failed") {
		run.Retention, run.ErrorCode = "failed", "RETENTION_FAILED"
		return nil, ""
	}
	// 保留数量限制节点本轮实际删除的范围。完整清单还能确认前次中断时已缺失的快照，
	// 包括历史列表前部的条目，不能按列表下标推断它们仍存在。只认同位置同仓库的请求白名单。
	allowed := make(map[string]bool, len(req.KnownSnapshotIds))
	for _, id := range req.KnownSnapshotIds {
		allowed[id] = true
	}
	var removed []string
	for _, id := range resp.RemovedSnapshotIds {
		if !allowed[id] || id == run.SnapshotID || !worldDigest.MatchString(id) {
			run.Retention, run.ErrorCode = "failed", "RETENTION_FAILED"
			continue
		}
		delete(allowed, id)
		removed = append(removed, id)
	}
	return removed, ""
}
