package gitops

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

const (
	// ImportSourceFlatGit 按平台绑定的提交读取平铺仓库。
	ImportSourceFlatGit = "flat_git"
	// ImportSourceInstanceGit 仅读取经实例声明核验的单实例文件目录。
	ImportSourceInstanceGit = "instance_git"
	// ImportSourcePluginGit 仅读取明确分配给本实例的分层插件配置。
	ImportSourcePluginGit = "plugin_git"
	// ImportSourceTopologyGit 仅处理指定环境的拓扑声明，目录中的运维文件不属于该来源。
	ImportSourceTopologyGit = "topology_git"
	// ImportSourceLegacy 按旧平台配置文件和层版本读取原文。
	ImportSourceLegacy = "legacy"
	// ImportStatePreview 表示已冻结输入、尚未确认。
	ImportStatePreview = "preview"
	// ImportStateConfirmed 表示已将选中项原子写入操作员工作区。
	ImportStateConfirmed = "confirmed"
	// ImportStateDraft 表示有冲突裁决草稿但尚未确认。
	ImportStateDraft = "draft"
	// ImportStateFailed 表示采集或导入失败，不能据此接管文件。
	ImportStateFailed = "failed"
	// ConflictStateOpen 的冲突必须显式裁决，不按来源优先级自动取值。
	ConflictStateOpen = "open"
	// ConflictStateResolved 表示已经记录了操作员的选择。
	ConflictStateResolved = "resolved"
	// DriftStateChecked 表示本次成功读取并核验摘要。
	DriftStateChecked = "checked"
	// DriftStateEquivalent 表示字节不一致，但两个通过校验的语义摘要相同。
	DriftStateEquivalent = "equivalent"
	// DriftStateUnknown 表示当前不能证明一致。
	DriftStateUnknown = "unknown"
	// DriftStateMismatch 表示读到的摘要与期望不同。
	DriftStateMismatch = "mismatch"
)

const (
	// ErrSensitivePath 覆盖禁止采集的目录、文件和敏感正文。
	ErrSensitivePath Code = "SENSITIVE_PATH"
	// ErrAllowlistViolation 表示输入不属于允许清单。
	ErrAllowlistViolation Code = "ALLOWLIST_VIOLATION"
	// ErrConflictUnresolved 表示仍有未裁决的差异。
	ErrConflictUnresolved Code = "CONFLICT_UNRESOLVED"
	// ErrCollectionInProgress 表示已有采集持有执行权。
	ErrCollectionInProgress Code = "COLLECTION_IN_PROGRESS"
	// ErrWorkerUnavailable 表示采集来源不可用。
	ErrWorkerUnavailable Code = "WORKER_UNAVAILABLE"
)

// ImportPreviewRequest 的主来源为 Git 时指定绑定和提交，为旧平台时指定文件和层版本主键。
// 追加来源只接受版本、批次及实例标识，不接受调用者提供的摘要和正文。
type ImportPreviewRequest struct {
	SourceType       string `json:"sourceType"`
	SourceID         uint   `json:"sourceId"`
	Revision         string `json:"revision"`
	Environment      string `json:"environment,omitempty"`
	Type             string `json:"type,omitempty"`
	LegacyVersionIDs []uint `json:"legacyVersionIds,omitempty"`
	CollectionID     string `json:"collectionId,omitempty"`
	InstanceID       uint   `json:"instanceId,omitempty"`
}

// ImportSelection 只有显式选择的条目才进入工作区。
type ImportSelection struct {
	EntryID  uint `json:"entryId"`
	Selected bool `json:"selected"`
}

// ImportPreviewResponse 不含配置正文，批次编号可用于同步回查。
type ImportPreviewResponse struct {
	ID              uint                  `json:"id"`
	SourceType      string                `json:"sourceType"`
	SourceID        uint                  `json:"sourceId"`
	SourceRevision  string                `json:"sourceRevision"`
	SourceCommit    string                `json:"sourceCommit"`
	SourceTree      string                `json:"sourceTree"`
	BindingRevision uint64                `json:"bindingRevision"`
	CollectionID    string                `json:"collectionId,omitempty"`
	InstanceID      uint                  `json:"instanceId,omitempty"`
	Environment     string                `json:"environment,omitempty"`
	Type            string                `json:"type,omitempty"`
	State           string                `json:"state"`
	Revision        uint64                `json:"revision"`
	WorkspaceID     uint                  `json:"workspaceId,omitempty"`
	TaskID          string                `json:"taskId,omitempty"`
	ErrorCode       string                `json:"errorCode,omitempty"`
	CreatedAt       time.Time             `json:"createdAt"`
	HashAlgorithm   string                `json:"hashAlgorithm"`
	Entries         []ImportEntryResponse `json:"entries"`
}

// ImportEntryResponse 区分原始三源摘要和裁决后确实写入的来源。
type ImportEntryResponse struct {
	Plugin          *PluginReview          `json:"plugin,omitempty"`
	ID              uint                   `json:"id"`
	InstanceID      uint                   `json:"instanceId,omitempty"`
	RepoPath        string                 `json:"repoPath"`
	TargetPath      string                 `json:"targetPath"`
	TargetKind      string                 `json:"targetKind"`
	Environment     string                 `json:"environment,omitempty"`
	SourceKind      string                 `json:"sourceKind"`
	SourceHash      string                 `json:"sourceHash"`
	GitHash         string                 `json:"gitHash,omitempty"`
	TargetHash      string                 `json:"targetHash,omitempty"`
	LegacyHash      string                 `json:"legacyHash,omitempty"`
	LegacyVersionID uint                   `json:"legacyVersionId,omitempty"`
	ScopeLevel      model.ConfigScopeLevel `json:"scopeLevel,omitempty"`
	ScopeRefID      uint                   `json:"scopeRefId,omitempty"`
	InstanceHash    string                 `json:"instanceHash,omitempty"`
	SizeBytes       int64                  `json:"sizeBytes"`
	Selected        bool                   `json:"selected"`
	State           string                 `json:"state"`
	ConflictID      uint                   `json:"conflictId,omitempty"`
	ErrorCode       string                 `json:"errorCode,omitempty"`
	Safety          map[string]bool        `json:"safety"`
}

// CollectionAllowlist 将只读采集的路径范围与修订一起展示。
type CollectionAllowlist struct {
	InstanceID uint            `json:"instanceId"`
	Revision   uint64          `json:"revision"`
	Paths      []string        `json:"paths"`
	Rules      []string        `json:"rules"`
	Safety     map[string]bool `json:"safety"`
}

// CollectionResponse 不包含实例正文。
type CollectionResponse struct {
	ID                string             `json:"id"`
	OwnerID           uint               `json:"ownerId"`
	AllowlistRevision uint64             `json:"allowlistRevision"`
	State             string             `json:"state"`
	TaskID            string             `json:"taskId,omitempty"`
	ErrorCode         string             `json:"errorCode,omitempty"`
	StartedAt         time.Time          `json:"startedAt"`
	FinishedAt        *time.Time         `json:"finishedAt,omitempty"`
	Snapshots         []SnapshotResponse `json:"snapshots"`
	Safety            map[string]bool    `json:"safety"`
}

// SnapshotResponse 保留采样时刻和失败状态，不将未读到的文件视为空文件。
type SnapshotResponse struct {
	InstanceID uint      `json:"instanceId"`
	Path       string    `json:"path"`
	SHA256     string    `json:"sha256,omitempty"`
	SizeBytes  int64     `json:"sizeBytes"`
	ModTime    int64     `json:"modTime,omitempty"`
	Status     string    `json:"status"`
	ErrorCode  string    `json:"errorCode,omitempty"`
	Source     string    `json:"source"`
	SampledAt  time.Time `json:"sampledAt"`
}

// ConflictResponse 只展示裁决事实，手工合并的正文不回显。
type ConflictResponse struct {
	ID           uint       `json:"id"`
	BatchID      uint       `json:"batchId"`
	EntryID      uint       `json:"entryId"`
	Path         string     `json:"path"`
	GitHash      string     `json:"gitHash,omitempty"`
	TargetHash   string     `json:"targetHash,omitempty"`
	LegacyHash   string     `json:"legacyHash,omitempty"`
	InstanceHash string     `json:"instanceHash,omitempty"`
	State        string     `json:"state"`
	Decision     string     `json:"decision,omitempty"`
	Revision     uint64     `json:"revision"`
	ResolvedBy   uint       `json:"resolvedBy,omitempty"`
	ResolvedAt   *time.Time `json:"resolvedAt,omitempty"`
}

// DriftResponse 区分上次实际读数和当前采样结论。
type DriftResponse struct {
	ID             uint            `json:"id"`
	InstanceID     uint            `json:"instanceId"`
	Path           string          `json:"path"`
	Environment    string          `json:"environment,omitempty"`
	ExpectedHash   string          `json:"expectedHash,omitempty"`
	ActualHash     string          `json:"actualHash,omitempty"`
	State          string          `json:"state"`
	Reason         string          `json:"reason,omitempty"`
	SourceType     string          `json:"sourceType,omitempty"`
	SourceRevision string          `json:"sourceRevision,omitempty"`
	CollectionID   string          `json:"collectionId,omitempty"`
	SampledAt      *time.Time      `json:"sampledAt,omitempty"`
	UpdatedAt      time.Time       `json:"updatedAt"`
	Safety         map[string]bool `json:"safety"`
}

// ImportGitReader 必须读取指定提交的普通文件，拒绝软链接，并复核远端分支头。
type ImportGitReader interface {
	ReadImportFiles(ctx context.Context, source model.GitOpsSource, selectPath func(string) bool) (map[string]string, error)
}

// ImportDriftService 只接收已授权的来源引用，不允许外部请求指定工作区根目录。
type ImportDriftService struct {
	db        *gorm.DB
	workspace *WorkspaceService
	pool      *cpgrpc.ClientPool
	gitReader ImportGitReader
	sampling  samplingRuntime
}

// NewImportDriftService 允许在无在线节点时独立审查旧平台或 Git 来源。
func NewImportDriftService(db *gorm.DB, workspace *WorkspaceService, pool *cpgrpc.ClientPool) *ImportDriftService {
	if workspace == nil {
		workspace = NewWorkspaceService(db)
	}
	return &ImportDriftService{db: db, workspace: workspace, pool: pool}
}

// WithGitReader 在装配时注入真实配置源；缺少读取器时禁止伪造空树。
func (s *ImportDriftService) WithGitReader(reader ImportGitReader) *ImportDriftService {
	s.gitReader = reader
	return s
}

type importAccessKey uint8

const (
	instanceAccessKey importAccessKey = iota
	groupAccessKey
)

// WithImportInstanceAccess 把本次身份和令牌范围的判据传入服务，不能复用上次预览的授权。
func WithImportInstanceAccess(ctx context.Context, canAccess func(uint) bool) context.Context {
	return context.WithValue(ctx, instanceAccessKey, canAccess)
}

// WithImportGroupAccess 按旧配置层的组织分组口径单独检查组作用域。
func WithImportGroupAccess(ctx context.Context, canAccess func(uint) bool) context.Context {
	return context.WithValue(ctx, groupAccessKey, canAccess)
}

func importAccess(ctx context.Context, key importAccessKey) func(uint) bool {
	check, _ := ctx.Value(key).(func(uint) bool)
	return func(id uint) bool { return check != nil && id != 0 && check(id) }
}

// Preview 保留单一来源入口，混合来源统一由 PreviewImport 处理。
func (s *ImportDriftService) Preview(ctx context.Context, ownerID uint, sourceType string, sourceID uint, revision, environment string) (*ImportPreviewResponse, error) {
	return s.PreviewImport(ctx, ownerID, ImportPreviewRequest{SourceType: sourceType, SourceID: sourceID, Revision: revision, Environment: environment})
}

// PreviewImport 先完成所有外部读取和内容校验，再在同一短事务中冻结批次、条目和冲突。
func (s *ImportDriftService) PreviewImport(ctx context.Context, ownerID uint, in ImportPreviewRequest) (*ImportPreviewResponse, error) {
	plan, err := s.readImportSources(ctx, ownerID, in)
	if err != nil {
		return nil, err
	}
	if err := (repository{s.db.WithContext(ctx)}).saveImportPreview(plan); err != nil {
		return nil, err
	}
	return s.GetPreview(ctx, ownerID, plan.batch.ID)
}

// GetPreview 回查时重验实例、组织组和采集全目标授权，不要求远端仍然在线。
func (s *ImportDriftService) GetPreview(ctx context.Context, ownerID, id uint) (*ImportPreviewResponse, error) {
	b, entries, err := s.authorizedImport(ctx, ownerID, id)
	if err != nil {
		return nil, err
	}
	out := &ImportPreviewResponse{ID: b.ID, SourceType: b.SourceType, SourceID: b.SourceID, SourceRevision: b.SourceRevision,
		SourceCommit: b.SourceCommit, SourceTree: b.SourceTree, BindingRevision: b.BindingRevision, CollectionID: b.CollectionID,
		InstanceID: b.InstanceID, Environment: b.Environment, Type: b.Type, State: b.State, Revision: b.Revision, WorkspaceID: b.WorkspaceID,
		ErrorCode: b.ErrorCode, CreatedAt: b.CreatedAt, HashAlgorithm: "sha256", Entries: make([]ImportEntryResponse, 0, len(entries))}
	for _, e := range entries {
		out.Entries = append(out.Entries, ImportEntryResponse{Plugin: decodePluginReview(e.PluginReview), ID: e.ID, InstanceID: e.InstanceID, RepoPath: e.RepoPath,
			TargetPath: e.TargetPath, TargetKind: e.TargetKind, Environment: e.Environment, SourceKind: e.SourceKind, SourceHash: e.SourceHash,
			GitHash: e.GitHash, TargetHash: e.TargetHash, LegacyHash: e.LegacyHash, LegacyVersionID: e.LegacyVersionID, ScopeLevel: e.ScopeLevel, ScopeRefID: e.ScopeRefID,
			InstanceHash: e.InstanceHash, SizeBytes: e.SizeBytes, Selected: e.Selected, State: e.State, ConflictID: e.ConflictID, ErrorCode: e.ErrorCode,
			Safety: map[string]bool{"contentOmitted": true, "readOnlySource": true}})
	}
	return out, nil
}

func (s *ImportDriftService) authorizedImport(ctx context.Context, ownerID, id uint) (*model.GitOpsImportBatch, []model.GitOpsImportEntry, error) {
	if ownerID == 0 || id == 0 {
		return nil, nil, ErrInvalidRequest
	}
	// 同一个快照读取批次和条目，避免并发确认时组合出旧批次修订和已确认条目。
	var b *model.GitOpsImportBatch
	var entries []model.GitOpsImportEntry
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		b, entries, err = (repository{tx}).importPreview(ownerID, id)
		return err
	}); err != nil {
		return nil, nil, err
	}
	if b.CollectionID != "" {
		if _, err := s.GetCollectionScoped(ctx, ownerID, b.CollectionID, importAccess(ctx, instanceAccessKey)); err != nil {
			return nil, nil, err
		}
	}
	if err := s.authorizeImportScopes(ctx, b.InstanceID, entries); err != nil {
		return nil, nil, err
	}
	return b, entries, nil
}

func (s *ImportDriftService) authorizeImportScopes(ctx context.Context, instanceID uint, entries []model.GitOpsImportEntry) error {
	ids := make(map[uint]bool)
	if instanceID != 0 {
		ids[instanceID] = true
	}
	groupAccess := importAccess(ctx, groupAccessKey)
	for _, e := range entries {
		if e.InstanceID != 0 {
			ids[e.InstanceID] = true
		}
		switch e.ScopeLevel {
		case model.ConfigScopeGroup:
			if !groupAccess(e.ScopeRefID) {
				return ErrNotFound
			}
		case model.ConfigScopeInstance:
			ids[e.ScopeRefID] = true
		case "":
			if e.LegacyVersionID != 0 {
				return ErrNotFound
			}
		default:
			return ErrNotFound
		}
	}
	if len(ids) == 0 {
		return nil
	}
	targets := make([]uint, 0, len(ids))
	for id := range ids {
		targets = append(targets, id)
	}
	return s.CheckImportTargets(ctx, targets, importAccess(ctx, instanceAccessKey))
}

// Confirm 在事务外重新读取 Git 和实例，事务内复核本地版本并按修订领取唯一确认权。
func (s *ImportDriftService) Confirm(ctx context.Context, ownerID, id uint, revision uint64, selections []ImportSelection) (*ImportPreviewResponse, error) {
	batch, entries, err := s.authorizedImport(ctx, ownerID, id)
	if err != nil {
		return nil, err
	}
	selected, err := importSelection(entries, selections)
	if err != nil {
		return nil, err
	}
	if batch.State == ImportStateConfirmed {
		if !sameConfirmation(batch, entries, revision, selected) {
			return nil, ErrSourceChanged
		}
		return s.GetPreview(ctx, ownerID, id)
	}
	if revision != batch.Revision || batch.ErrorCode != "" || !pendingImport(batch.State) {
		return nil, ErrSourceChanged
	}
	for _, entry := range entries {
		if entry.ConflictID != 0 && entry.State != ConflictStateResolved {
			return nil, ErrConflictUnresolved
		}
	}
	in := ImportPreviewRequest{SourceType: batch.SourceType, SourceID: batch.SourceID, Revision: batch.SourceRevision,
		Environment: batch.Environment, Type: batch.Type, CollectionID: batch.CollectionID, InstanceID: batch.InstanceID}
	if err := json.Unmarshal([]byte(batch.LegacyVersionIDs), &in.LegacyVersionIDs); err != nil {
		return nil, ErrSourceChanged
	}
	plan, err := s.readImportSources(ctx, ownerID, in)
	if err != nil {
		return nil, err
	}
	if plan.batch.IdempotencyKey != batch.IdempotencyKey || !plan.matches(entries) {
		return nil, ErrSourceChanged
	}
	if err := s.confirmImport(ctx, *batch, plan, selected); err != nil {
		return nil, err
	}
	return s.GetPreview(ctx, ownerID, id)
}

func pendingImport(state string) bool {
	return state == ImportStatePreview || state == ImportStateDraft
}

func importSelection(entries []model.GitOpsImportEntry, selections []ImportSelection) (map[uint]bool, error) {
	if len(selections) == 0 || len(selections) > len(entries) {
		return nil, ErrInvalidRequest
	}
	available := make(map[uint]bool, len(entries))
	for _, entry := range entries {
		available[entry.ID] = true
	}
	selected := make(map[uint]bool)
	for _, item := range selections {
		if item.EntryID == 0 || !available[item.EntryID] {
			return nil, ErrInvalidRequest
		}
		delete(available, item.EntryID)
		if item.Selected {
			selected[item.EntryID] = true
		}
	}
	if len(selected) == 0 {
		return nil, ErrInvalidRequest
	}
	return selected, nil
}

func sameConfirmation(batch *model.GitOpsImportBatch, entries []model.GitOpsImportEntry, revision uint64, selected map[uint]bool) bool {
	if batch.WorkspaceID == 0 || revision == 0 || batch.Revision != revision+1 {
		return false
	}
	for _, e := range entries {
		if e.Selected != selected[e.ID] {
			return false
		}
	}
	return true
}

// ResolveConflict 只允许选择已经冻结的来源；手工内容和来源文件使用同一个准入判据。
func (s *ImportDriftService) ResolveConflict(ctx context.Context, ownerID, id uint, revision uint64, decision, content string) (*ConflictResponse, error) {
	if ownerID == 0 || id == 0 || revision == 0 || (decision == "manual") != (content != "") {
		return nil, ErrInvalidRequest
	}
	db := s.db.WithContext(ctx)
	var row model.GitOpsImportConflict
	if err := db.Where("id = ? AND owner_id = ?", id, ownerID).First(&row).Error; err != nil {
		return nil, importDBError(err)
	}
	batch, _, err := s.authorizedImport(ctx, ownerID, row.BatchID)
	if err != nil {
		return nil, err
	}
	if !pendingImport(batch.State) || row.State != ConflictStateOpen || row.Revision != revision {
		return nil, ErrSourceChanged
	}
	switch decision {
	case "manual":
		if err := validateImportText(content); err != nil {
			return nil, err
		}
		if err := ValidateTopologyDocument(row.Path, content, batch.Environment); err != nil {
			return nil, err
		}
	case "git", "legacy", "instance", "target":
		available := map[string]string{"git": row.GitHash, "legacy": row.LegacyHash, "instance": row.InstanceHash, "target": row.TargetHash}
		if available[decision] == "" {
			return nil, ErrInvalidRequest
		}
	default:
		return nil, ErrInvalidRequest
	}
	if err := (repository{db}).resolveImportConflict(&row, decision, content); err != nil {
		return nil, err
	}
	return conflictProjection(&row), nil
}

func conflictProjection(row *model.GitOpsImportConflict) *ConflictResponse {
	return &ConflictResponse{ID: row.ID, BatchID: row.BatchID, EntryID: row.EntryID, Path: row.Path, GitHash: row.GitHash,
		TargetHash: row.TargetHash, LegacyHash: row.LegacyHash, InstanceHash: row.InstanceHash, State: row.State, Decision: row.Decision, Revision: row.Revision,
		ResolvedBy: row.ResolvedBy, ResolvedAt: row.ResolvedAt}
}

// ListConflicts 只返回当前仍有权查看的一个批次，避免按操作者跨实例枚举。
func (s *ImportDriftService) ListConflicts(ctx context.Context, ownerID, batchID uint, state string) ([]ConflictResponse, int64, error) {
	if state != "" && state != ConflictStateOpen && state != ConflictStateResolved {
		return nil, 0, ErrInvalidRequest
	}
	if _, _, err := s.authorizedImport(ctx, ownerID, batchID); err != nil {
		return nil, 0, err
	}
	q := s.db.WithContext(ctx).Where("owner_id = ? AND batch_id = ?", ownerID, batchID)
	if state != "" {
		q = q.Where("state = ?", state)
	}
	var rows []model.GitOpsImportConflict
	if err := q.Omit("manual_content").Order("id ASC").Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := make([]ConflictResponse, 0, len(rows))
	for i := range rows {
		out = append(out, *conflictProjection(&rows[i]))
	}
	return out, int64(len(out)), nil
}

func importDBError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	return err
}
