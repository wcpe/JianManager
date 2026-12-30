package gitops

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"github.com/wcpe/JianManager/proto/workerpb"
)

var sampleDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)

// 只传递固定原因，节点返回的字符串可能含文件名、绝对路径或正文。
type sampleFailure struct {
	code   Code
	reason string
}

func (e sampleFailure) Error() string { return string(e.code) }
func (e sampleFailure) Unwrap() error { return e.code }

func sampleReason(err error) string {
	var failure sampleFailure
	if errors.As(err, &failure) {
		return failure.reason
	}
	return "read_failed"
}

func sampleRPCFailure(err error) error {
	switch {
	case errors.Is(err, context.DeadlineExceeded) || status.Code(err) == codes.DeadlineExceeded:
		return sampleFailure{ErrWorkerUnavailable, "timeout"}
	case errors.Is(err, context.Canceled) || status.Code(err) == codes.Canceled:
		return sampleFailure{ErrWorkerUnavailable, "cancelled"}
	case status.Code(err) == codes.Unimplemented:
		return sampleFailure{ErrWorkerUnavailable, "unsupported"}
	default:
		return sampleFailure{ErrWorkerUnavailable, "read_failed"}
	}
}

type sampleTarget struct {
	Role       model.InstanceRole
	Tags       string
	UUID       string
	NodeUUID   string
	NodeStatus model.NodeStatus
	Status     model.InstanceStatus
	StartedAt  *time.Time
}

func (r repository) sampleTarget(id uint) (sampleTarget, error) {
	var target sampleTarget
	err := r.db.Model(&model.Instance{}).
		Select("instances.role, instances.tags, instances.uuid, instances.status, instances.started_at, nodes.uuid AS node_uuid, nodes.status AS node_status").
		Joins("LEFT JOIN nodes ON nodes.id = instances.node_id AND nodes.deleted_at IS NULL").
		Where("instances.id = ?", id).Take(&target).Error
	return target, importDBError(err)
}

func (s *ImportDriftService) sampleWorker(ctx context.Context, id uint, req *workerpb.SampleGitOpsConfigRequest) (*workerpb.SampleGitOpsConfigResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, sampleRPCFailure(err)
	}
	target, err := (repository{s.db.WithContext(ctx)}).sampleTarget(id)
	if err != nil {
		return nil, err
	}
	if slices.Contains(req.Paths, gitopsconfig.Velocity) && (len(req.Paths) != 1 || target.Role != model.InstanceRoleProxy || !slices.Contains(model.ParseTags(target.Tags), "platform:velocity")) {
		return nil, sampleFailure{ErrAllowlistViolation, "allowlist_violation"}
	}
	if target.NodeStatus != model.NodeStatusOnline || target.NodeUUID == "" || target.UUID == "" || s.pool == nil {
		return nil, sampleFailure{ErrWorkerUnavailable, "offline"}
	}
	if target.Status != model.InstanceStatusRunning && target.Status != model.InstanceStatusStopped {
		return nil, sampleFailure{ErrSourceChanged, "restarted"}
	}
	client, ok := s.pool.Get(target.NodeUUID)
	if !ok || client.Worker == nil {
		return nil, sampleFailure{ErrWorkerUnavailable, "offline"}
	}
	timeout := 10 * time.Second
	if req.GenerationOnly {
		timeout = time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req.InstanceUuid, req.AllowlistRevision = target.UUID, gitopsconfig.Revision
	out, err := client.Worker.SampleGitOpsConfig(ctx, req)
	if ctx.Err() != nil {
		return nil, sampleRPCFailure(ctx.Err())
	}
	if err != nil || out == nil {
		return nil, sampleRPCFailure(err)
	}
	if err := validateSample(req, out); err != nil {
		return nil, err
	}
	// 节点只知道本地代次。读取文件期间可能发生迁移、重启或隧道断开，落库前还要核对控制面身份。
	if !req.GenerationOnly {
		current, err := (repository{s.db.WithContext(ctx)}).sampleTarget(id)
		if err != nil {
			return nil, err
		}
		if _, online := s.pool.Get(target.NodeUUID); !online || current.NodeStatus != model.NodeStatusOnline {
			return nil, sampleFailure{ErrWorkerUnavailable, "offline"}
		}
		if current.generation(out.Generation) != target.generation(out.Generation) {
			return nil, sampleFailure{ErrSourceChanged, "restarted"}
		}
	}
	out.Generation = target.generation(out.Generation)
	return out, nil
}

func (target sampleTarget) generation(worker string) string {
	started := ""
	if target.StartedAt != nil {
		started = target.StartedAt.UTC().Format(time.RFC3339Nano)
	}
	return importDigest(fmt.Sprintf("%s:%s:%s:%s:%s", target.NodeUUID, target.UUID, target.Status, started, worker))
}

func validateSample(req *workerpb.SampleGitOpsConfigRequest, out *workerpb.SampleGitOpsConfigResponse) error {
	switch out.ErrorCode {
	case "":
	case "SOURCE_CHANGED":
		return sampleFailure{ErrSourceChanged, "source_changed"}
	case "INSTANCE_RESTARTED":
		return sampleFailure{ErrSourceChanged, "restarted"}
	case "PAYLOAD_TOO_LARGE":
		return sampleFailure{ErrPayloadTooLarge, "too_large"}
	case "SENSITIVE_PATH":
		return sampleFailure{ErrSensitivePath, "sensitive_path"}
	case "ALLOWLIST_VIOLATION":
		return sampleFailure{ErrAllowlistViolation, "allowlist_violation"}
	default:
		return sampleFailure{ErrWorkerUnavailable, "read_failed"}
	}
	if !sampleDigest.MatchString(out.Generation) || req.GenerationOnly && len(out.Files) != 0 {
		return sampleFailure{ErrSourceChanged, "invalid_generation"}
	}
	if len(out.Files) > gitopsconfig.MaxFiles {
		return sampleFailure{ErrPayloadTooLarge, "too_large"}
	}
	seen := make(map[string]bool, len(out.Files))
	var total int64
	for _, f := range out.Files {
		if f == nil || !gitopsconfig.SamplePath(f.Path) || seen[f.Path] || len(req.Paths) != 0 && !slices.Contains(req.Paths, f.Path) {
			return sampleFailure{ErrAllowlistViolation, "allowlist_violation"}
		}
		seen[f.Path] = true
		if f.SizeBytes < 0 || f.SizeBytes > gitopsconfig.MaxFileBytes || total+f.SizeBytes > gitopsconfig.MaxBytes {
			return sampleFailure{ErrPayloadTooLarge, "too_large"}
		}
		total += f.SizeBytes
		if (f.SemanticSha256 != "" && !sampleDigest.MatchString(f.SemanticSha256)) || !sampleDigest.MatchString(f.Sha256) || f.SizeBytes == 0 && f.Sha256 != importDigest("") {
			return sampleFailure{ErrSourceChanged, "invalid_digest"}
		}
		if req.IncludeContent {
			if int64(len(f.Content)) != f.SizeBytes || importDigest(string(f.Content)) != f.Sha256 {
				return sampleFailure{ErrSourceChanged, "source_changed"}
			}
			if err := validateImportText(string(f.Content)); err != nil {
				return err
			}
		} else if len(f.Content) != 0 {
			return sampleFailure{ErrSensitivePath, "unexpected_content"}
		}
	}
	return nil
}

// 采集只保留摘要；预览与确认按同一允许清单单独回读指定实例的完整配置。
func (s *ImportDriftService) readImportInstance(ctx context.Context, instanceID uint, name string) (string, error) {
	if err := checkImportPath(name); err != nil {
		return "", err
	}
	if !gitopsconfig.SamplePath(name) {
		return "", ErrAllowlistViolation
	}
	out, err := s.sampleWorker(ctx, instanceID, &workerpb.SampleGitOpsConfigRequest{Paths: []string{name}, IncludeContent: true})
	if err != nil {
		return "", err
	}
	if len(out.Files) != 1 {
		return "", ErrSourceChanged
	}
	return string(out.Files[0].Content), nil
}
