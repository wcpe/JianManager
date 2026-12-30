package gitops

import (
	"context"
	"errors"
	"github.com/wcpe/JianManager/internal/platform/pluginconfig"
	"strconv"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// SampleDrift 同步采样该操作员管理的实例路径，返回真实实例编号，不创建占位任务。
func (s *ImportDriftService) SampleDrift(ctx context.Context, ownerID, instanceID uint) (uint, error) {
	if ownerID == 0 || instanceID == 0 {
		return 0, ErrInvalidRequest
	}
	if check, ok := ctx.Value(instanceAccessKey).(func(uint) bool); ok && (check == nil || !check(instanceID)) {
		return 0, ErrNotFound
	}
	return instanceID, s.sampleDrift(ctx, ownerID, instanceID, nil)
}

func (r repository) sampleRows(ownerID, instanceID, after uint, due *time.Time) ([]model.GitOpsDrift, error) {
	q := r.db.Model(&model.GitOpsDrift{})
	if due == nil {
		q = visibleDrift(r.db, ownerID)
	} else {
		q = samplesDue(q.Where("owner_id = ?", ownerID), *due)
	}
	q = q.Where("instance_id = ? AND id > ?", instanceID, after)
	var rows []model.GitOpsDrift
	err := q.Order("id ASC").Limit(gitopsconfig.MaxFiles).Find(&rows).Error
	return rows, err
}

func (s *ImportDriftService) sampleDrift(ctx context.Context, ownerID, instanceID uint, due *time.Time) error {
	ctx, done, err := s.sampling.claim(ctx, 0, []uint{instanceID})
	if err != nil {
		return err
	}
	defer done()
	var after uint
	var firstErr error
	for {
		rows, err := (repository{s.db.WithContext(ctx)}).sampleRows(ownerID, instanceID, after, due)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return firstErr
		}
		if err := s.sampleDriftPage(ctx, instanceID, rows); err != nil {
			if ErrorCode(err) == ErrInternal || ctx.Err() != nil {
				return err
			}
			if firstErr == nil {
				firstErr = err
			}
		}
		// 自动轮询每目标只取一页，后续轮次继续处理到期项；手动请求受整次截止时间限制。
		if due != nil || len(rows) < gitopsconfig.MaxFiles {
			return firstErr
		}
		after = rows[len(rows)-1].ID
	}
}

type driftReading struct {
	hash, semantic, generation string
	failure                    error
}

func (s *ImportDriftService) sampleDriftPage(ctx context.Context, instanceID uint, rows []model.GitOpsDrift) error {
	var paths []string
	readings := make(map[string]driftReading, len(rows))
	for _, row := range rows {
		if _, ok := readings[row.Path]; ok {
			continue
		}
		if row.OwnerID == 0 && row.SourceType == managedGitSourceType && pluginconfig.ValidPath(row.Path) {
			continue
		}
		if !gitopsconfig.SamplePath(row.Path) {
			readings[row.Path] = driftReading{failure: sampleFailure{ErrAllowlistViolation, "allowlist_violation"}}
			continue
		}
		paths = append(paths, row.Path)
		readings[row.Path] = driftReading{failure: sampleFailure{ErrSourceChanged, "missing"}}
	}
	var failure error
	if len(paths) > 0 {
		out, err := s.sampleWorker(ctx, instanceID, &workerpb.SampleGitOpsConfigRequest{Paths: paths})
		failure = err
		if err != nil {
			for _, name := range paths {
				readings[name] = driftReading{failure: err}
			}
		} else {
			for _, file := range out.Files {
				readings[file.Path] = driftReading{hash: file.Sha256, semantic: file.SemanticSha256, generation: out.Generation}
			}
		}
	}
	if err := s.pluginDrift(ctx, instanceID, rows, readings); err != nil && failure == nil {
		failure = err
	}
	if ctx.Err() != nil {
		failure = sampleRPCFailure(ctx.Err())
		for _, name := range paths {
			readings[name] = driftReading{failure: failure}
		}
	}
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), sampleWriteTimeout)
	defer cancel()
	if err := (repository{s.db.WithContext(persist)}).saveDriftReadings(rows, readings); err != nil {
		return err
	}
	if failure != nil {
		return failure
	}
	for _, row := range rows {
		if err := readings[row.Path].failure; err != nil {
			return err
		}
	}
	return nil
}

func (r repository) saveDriftReadings(rows []model.GitOpsDrift, readings map[string]driftReading) error {
	now := time.Now().UTC()
	// 旧版本接管时没有语义列。仅在已确认工作区的原始摘要仍与接管记录相等时补齐。
	for i, row := range rows {
		reading := readings[row.Path]
		if row.ExpectedSemanticHash == "" && row.OwnerID == 0 && row.SourceType == managedGitSourceType && reading.failure == nil && reading.semantic != "" && row.ExpectedHash != reading.hash {
			rows[i].ExpectedSemanticHash = r.previousSemantic(row)
		}
	}
	var conflict bool
	err := r.db.Transaction(func(tx *gorm.DB) error {
		for _, row := range rows {
			reading := readings[row.Path]
			// 重试和有效期都据此与协调世界时比较，不能让本地时区的自动更新时间推迟失败重试。
			values := map[string]any{"state": DriftStateUnknown, "reason": sampleReason(reading.failure), "updated_at": now}
			if reading.failure == nil {
				values["expected_semantic_hash"], values["actual_semantic_hash"] = row.ExpectedSemanticHash, reading.semantic
				values["sampled_at"], values["actual_hash"], values["sample_generation"] = now, reading.hash, reading.generation
				switch {
				case !sampleDigest.MatchString(row.ExpectedHash):
					values["reason"] = "invalid_expected_hash"
				case reading.hash == row.ExpectedHash:
					values["state"], values["reason"] = DriftStateChecked, "matched"
				case sampleDigest.MatchString(reading.semantic) && reading.semantic == row.ExpectedSemanticHash:
					values["state"], values["reason"] = DriftStateEquivalent, "semantic_match"
				default:
					values["state"], values["reason"] = DriftStateMismatch, "hash_mismatch"
				}
			}
			// 仅改实际读数和判定。来源修订即使前进到相同摘要，也不能接受上次请求的迟到结果。
			result := tx.Model(&model.GitOpsDrift{}).Where("id = ? AND owner_id = ? AND instance_id = ? AND path = ? AND environment = ?", row.ID, row.OwnerID, row.InstanceID, row.Path, row.Environment).
				Where("expected_hash = ? AND source_type = ? AND source_revision = ? AND updated_at = ?", row.ExpectedHash, row.SourceType, row.SourceRevision, row.UpdatedAt).Updates(values)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				conflict = true
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if conflict {
		return ErrSourceChanged
	}
	return nil
}

// ListDrift 供不限实例范围的内部调用使用；用户请求必须传递实时范围。
func (s *ImportDriftService) ListDrift(ctx context.Context, ownerID, instanceID uint, state, environment, cursor string) ([]DriftResponse, string, error) {
	return s.ListDriftScoped(ctx, ownerID, instanceID, state, environment, cursor, nil)
}

// SeedDrift 仅建立期望摘要，不接触节点，也不把原有读数视为本次成功。
func (s *ImportDriftService) SeedDrift(ctx context.Context, row *model.GitOpsDrift) error {
	if row == nil || row.OwnerID == 0 || row.InstanceID == 0 || !gitopsconfig.SamplePath(row.Path) {
		return ErrInvalidPath
	}
	row.State, row.Reason = DriftStateUnknown, "not_sampled"
	return s.db.WithContext(ctx).Save(row).Error
}

func (s *ImportDriftService) driftPage(ctx context.Context, q *gorm.DB, state string) ([]DriftResponse, string, error) {
	const pageSize = 100
	now := time.Now().UTC()
	items := make([]DriftResponse, 0, pageSize)
	// 同一页内每个实例只复核一次代次；此请求不读运行文件，不能替代到期采样。
	probes := make(map[uint]driftReading)
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var after uint
	for {
		var rows []model.GitOpsDrift
		if err := q.Session(&gorm.Session{}).Where("id > ?", after).Order("id ASC").Limit(pageSize + 1).Find(&rows).Error; err != nil {
			return nil, "", err
		}
		for _, row := range rows {
			after = row.ID
			reason := invalidDriftReason(row, now)
			if reason == "" && row.State != DriftStateUnknown {
				probe, ok := probes[row.InstanceID]
				if !ok {
					out, err := s.sampleWorker(probeCtx, row.InstanceID, &workerpb.SampleGitOpsConfigRequest{GenerationOnly: true})
					if err != nil && ErrorCode(err) == ErrInternal && !errors.Is(err, context.DeadlineExceeded) {
						return nil, "", err
					}
					probe = driftReading{generation: out.GetGeneration(), failure: err}
					probes[row.InstanceID] = probe
				}
				if probe.failure != nil {
					reason = sampleReason(probe.failure)
				} else if probe.generation != row.SampleGeneration {
					reason = "restarted"
				}
			}
			if reason != "" {
				row.State, row.Reason = DriftStateUnknown, reason
			}
			if state != "" && row.State != state {
				continue
			}
			if len(items) == pageSize {
				return items, strconv.FormatUint(uint64(items[pageSize-1].ID), 10), nil
			}
			if !sampleDigest.MatchString(row.ExpectedHash) {
				row.ExpectedHash = ""
			}
			if !sampleDigest.MatchString(row.ActualHash) {
				row.ActualHash = ""
			}
			items = append(items, DriftResponse{ID: row.ID, InstanceID: row.InstanceID, Path: row.Path, Environment: row.Environment, ExpectedHash: row.ExpectedHash,
				ActualHash: row.ActualHash, State: row.State, Reason: row.Reason, SourceType: row.SourceType, SourceRevision: row.SourceRevision, CollectionID: row.CollectionID, SampledAt: row.SampledAt, UpdatedAt: row.UpdatedAt, Safety: sampleSafety()})
		}
		if len(rows) <= pageSize {
			return items, "", nil
		}
	}
}

func invalidDriftReason(row model.GitOpsDrift, now time.Time) string {
	switch {
	case row.State == DriftStateUnknown && row.Reason != "":
		return row.Reason
	case row.SampledAt == nil || row.SampledAt.IsZero():
		return "not_sampled"
	case row.SampledAt.After(now) || !row.SampledAt.After(now.Add(-sampleFreshness)):
		return "stale"
	case !gitopsconfig.SamplePath(row.Path) && !(row.OwnerID == 0 && row.SourceType == managedGitSourceType && pluginconfig.ValidPath(row.Path)):
		return "allowlist_violation"
	case !sampleDigest.MatchString(row.ExpectedHash) || !sampleDigest.MatchString(row.ActualHash):
		return "invalid_digest"
	case row.SampleGeneration == "":
		return "not_sampled"
	case row.State == DriftStateEquivalent && row.Reason == "semantic_match" && row.ExpectedHash != row.ActualHash && row.ExpectedSemanticHash == row.ActualSemanticHash && sampleDigest.MatchString(row.ExpectedSemanticHash):
		return ""
	case row.State == DriftStateChecked && row.ExpectedHash == row.ActualHash, row.State == DriftStateMismatch && row.ExpectedHash != row.ActualHash:
		return ""
	default:
		return "inconsistent"
	}
}

func (r repository) previousSemantic(row model.GitOpsDrift) string {
	var source struct{ Content string }
	result := r.db.Table("gitops_managed_files AS mf").
		Select("w.content").
		Joins("JOIN gitops_import_batches AS b ON b.id = mf.batch_id AND b.source_id = mf.source_id AND b.binding_revision = mf.binding_revision").
		Joins("JOIN gitops_workspace_files AS w ON w.workspace_id = b.workspace_id AND w.path = mf.repo_path").
		Where("mf.instance_id = ? AND mf.environment = ? AND mf.path = ? AND mf.expected_hash = ? AND mf.source_commit = ? AND b.state = ?", row.InstanceID, row.Environment, row.Path, row.ExpectedHash, row.SourceRevision, ImportStateConfirmed).
		Limit(1).Scan(&source)
	if result.Error != nil || result.RowsAffected != 1 || importDigest(source.Content) != row.ExpectedHash {
		return ""
	}
	return gitopsconfig.SemanticDigest(row.Path, source.Content)
}
