package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/topology"
	"github.com/wcpe/JianManager/proto/workerpb"
)

const safeReleaseAction = "gitops.safe_release"

var ErrSafeReleaseBlocked = errors.New("受控发布条件未满足，请核对当前版本、业务状态及进程凭据")

type SafeReleaseService struct {
	db                               *gorm.DB
	topology                         *TopologyReleaseService
	instances                        *InstanceService
	delivery                         *DeliveryService
	poll, drainBudget, startupBudget time.Duration
}

func NewSafeReleaseService(t *TopologyReleaseService, instances *InstanceService, delivery *DeliveryService) *SafeReleaseService {
	return &SafeReleaseService{db: t.db, topology: t, instances: instances, delivery: delivery,
		poll: 2 * time.Second, drainBudget: 5 * time.Minute, startupBudget: 20 * time.Minute}
}

// RecoverInterrupted 只能在控制面启动、审批执行器尚未接受请求前调用，不重放在途操作。
func (s *SafeReleaseService) RecoverInterrupted() error {
	return s.db.Model(&model.SafeRelease{}).Where("state = ?", "running").Updates(map[string]any{
		"state": "paused", "last_error": "CONTROL_RESTARTED", "version": gorm.Expr("version + 1"), "pause_requested": false,
	}).Error
}

func (s *SafeReleaseService) Register(exec *ApprovalExecutor) {
	exec.RegisterAdapterWithResult(safeReleaseAction, s.execute)
}

type SafeReleaseInput struct {
	Namespace  string `json:"namespace"`
	InstanceID uint   `json:"instanceId"`
	Operation  string `json:"operation"`
	BatchID    uint   `json:"batchId,omitempty"`
}

type SafeReleasePlan struct {
	SafeReleaseInput
	Actor             uint   `json:"actor"`
	InstanceUUID      string `json:"instanceUuid"`
	InstanceRef       string `json:"instanceRef"`
	NodeUUID          string `json:"nodeUuid"`
	NodeID            uint   `json:"nodeId"`
	Port              int    `json:"serverPort"`
	LaunchDigest      string `json:"launchDigest"`
	LifecycleRevision uint64 `json:"lifecycleRevision"`
	EndpointDigest    string `json:"endpointDigest"`
	NamespaceID       uint   `json:"namespaceId"`
	ServerID          string `json:"serverId"`
	TopologyDigest    string `json:"topologyDigest"`
	TopologyRevision  uint64 `json:"topologyRevision"`
	ManifestDigest    string `json:"manifestDigest,omitempty"`
	FilesDigest       string `json:"filesDigest,omitempty"`
	ProcessID         string `json:"processId"`
	RunID             string `json:"runId"`
}

type SafeReleasePreview struct {
	Plan       SafeReleasePlan          `json:"plan"`
	PlanDigest string                   `json:"planDigest"`
	Status     topology.ServingSnapshot `json:"status"`
}

func (p SafeReleasePlan) digest() string {
	raw, _ := json.Marshal(p)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (s *SafeReleaseService) authorize(actor uint) error {
	u, err := s.topology.authz.LoadUserAccess(actor)
	if err != nil || actor == 0 || !u.IsPlatformAdmin || !u.Can("instance.operate") || !u.Can("release.write") {
		return ErrTopologyForbidden
	}
	return nil
}

func (s *SafeReleaseService) Preview(ctx context.Context, actor uint, in SafeReleaseInput) (SafeReleasePreview, error) {
	var out SafeReleasePreview
	if err := s.authorize(actor); err != nil {
		return out, err
	}
	if in.Namespace == "prod" || !s.topology.AllowsNamespace(in.Namespace) {
		return out, ErrTopologyForbidden
	}
	if in.InstanceID == 0 || !slices.Contains([]string{"stop", "restart", "activate"}, in.Operation) || (in.Operation == "activate") != (in.BatchID > 0) {
		return out, gitops.ErrInvalidRequest
	}
	inst, err := s.instances.GetByID(in.InstanceID)
	if err != nil || s.instances.protects(inst) || inst.Status != model.InstanceStatusRunning || inst.Role != model.InstanceRoleBackend || inst.ProcessType != model.ProcessTypeDaemon ||
		inst.KindOrInfer() != model.InstanceKindPlugin || inst.ServerPort < 1 || inst.ServerPort > 65535 {
		return out, ErrSafeReleaseBlocked
	}
	tags := model.ParseTags(inst.Tags)
	if !slices.Contains(tags, "namespace:"+in.Namespace) || !slices.Contains(tags, "environment:"+in.Namespace) {
		return out, ErrTopologyForbidden
	}
	for _, tag := range tags {
		k, v, _ := strings.Cut(tag, ":")
		if (k == "namespace" || k == "environment") && v != in.Namespace {
			return out, ErrTopologyForbidden
		}
	}
	var node model.Node
	if s.db.WithContext(ctx).First(&node, inst.NodeID).Error != nil || node.Status != model.NodeStatusOnline {
		return out, ErrSafeReleaseBlocked
	}
	p := SafeReleasePlan{SafeReleaseInput: in, Actor: actor, InstanceUUID: inst.UUID, InstanceRef: inst.Name, NodeID: inst.NodeID, NodeUUID: node.UUID,
		Port: inst.ServerPort, LaunchDigest: launchDigest(s.db, inst), LifecycleRevision: inst.LifecycleRevision, EndpointDigest: s.topology.client.EndpointDigest()}
	if err = s.bindTopology(ctx, &p); err != nil {
		return out, err
	}
	if p.BatchID != 0 {
		p.ManifestDigest, err = s.checkBatch(ctx, &p, false)
		if err != nil {
			return out, err
		}
	}
	facts, err := s.inspect(ctx, p)
	if err != nil || facts.State != "RUNNING" {
		return out, ErrSafeReleaseBlocked
	}
	v, err := s.status(ctx, p)
	if err != nil {
		return out, err
	}
	if !v.Serving(time.Now()) || v.RunID != facts.ProcessId {
		return out, ErrSafeReleaseBlocked
	}
	p.ProcessID, p.RunID = facts.ProcessId, v.RunID
	return SafeReleasePreview{Plan: p, PlanDigest: p.digest(), Status: v}, nil
}

func launchDigest(db *gorm.DB, inst *model.Instance) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d:%d:%s", instanceApprovalFingerprint(db, inst), inst.ServerPort, inst.Tags))))
}

// 目标只能来自当前白名单内已由本控制面确认的拓扑，不接受请求体自报的 serverId。
func (s *SafeReleaseService) bindTopology(ctx context.Context, p *SafeReleasePlan) error {
	if !s.topology.AllowsNamespace(p.Namespace) || p.EndpointDigest != s.topology.client.EndpointDigest() {
		return ErrTopologyForbidden
	}
	state, err := s.topology.client.Current(ctx, p.Namespace)
	if err != nil {
		return err
	}
	if state.Manifest == nil || state.Revision == 0 || state.Manifest.Metadata.Environment != p.Namespace {
		return topology.ErrDrift
	}
	var pub model.TopologyPublication
	err = s.db.WithContext(ctx).Where("endpoint_digest = ? AND namespace_id = ? AND namespace = ? AND revision = ? AND manifest_digest = ? AND source_commit = ? AND source_path = ?",
		p.EndpointDigest, state.NamespaceID, p.Namespace, state.Revision, state.ManifestDigest, state.SourceCommit, state.SourcePath).Take(&pub).Error
	if err != nil {
		return topology.ErrDrift
	}
	p.ServerID = ""
	for _, srv := range state.Manifest.Spec.Servers {
		if srv.InstanceRef != p.InstanceRef {
			continue
		}
		if srv.Kind != "backend" || srv.DesiredState != "active" || p.ServerID != "" || srv.ServerID == "" {
			return topology.ErrDrift
		}
		p.ServerID = srv.ServerID
	}
	if p.ServerID == "" {
		return topology.ErrDrift
	}
	p.NamespaceID, p.TopologyRevision, p.TopologyDigest = state.NamespaceID, state.Revision, state.ManifestDigest
	return nil
}

func (s *SafeReleaseService) current(ctx context.Context, p SafeReleasePlan) (*model.Instance, error) {
	if err := s.authorize(p.Actor); err != nil {
		return nil, err
	}
	inst, err := s.instances.GetByID(p.InstanceID)
	if err != nil || inst.UUID != p.InstanceUUID || inst.NodeID != p.NodeID || inst.Name != p.InstanceRef ||
		inst.ServerPort != p.Port || launchDigest(s.db, inst) != p.LaunchDigest {
		return nil, ErrSafeReleaseBlocked
	}
	var node model.Node
	if s.db.WithContext(ctx).First(&node, p.NodeID).Error != nil || node.UUID != p.NodeUUID || node.Status != model.NodeStatusOnline {
		return nil, ErrSafeReleaseBlocked
	}
	return inst, nil
}

func (s *SafeReleaseService) checkRoute(ctx context.Context, p SafeReleasePlan) error {
	have := p
	if err := s.bindTopology(ctx, &have); err != nil {
		return err
	}
	if have != p {
		return topology.ErrDrift
	}
	return nil
}

func (s *SafeReleaseService) status(ctx context.Context, p SafeReleasePlan) (topology.ServingSnapshot, error) {
	v, err := s.topology.client.ServingStatus(ctx, p.Namespace, p.ServerID)
	if err == nil && v.NamespaceID != p.NamespaceID {
		err = topology.ErrDrift
	}
	return v, err
}

func (p SafeReleasePlan) target() *workerpb.SafeLifecycleTarget {
	return &workerpb.SafeLifecycleTarget{InstanceUuid: p.InstanceUUID, ServerPort: uint32(p.Port)}
}

func (s *SafeReleaseService) inspect(ctx context.Context, p SafeReleasePlan) (*workerpb.SafeLifecycleReceipt, error) {
	client, ok := s.instances.pool.Get(p.NodeUUID)
	if !ok || client.SafeLifecycle == nil {
		return nil, ErrSafeReleaseBlocked
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	f, err := client.SafeLifecycle.Inspect(ctx, p.target())
	if err != nil || !receiptCurrent(f, p) {
		return nil, ErrSafeReleaseBlocked
	}
	return f, nil
}

func receiptCurrent(r *workerpb.SafeLifecycleReceipt, p SafeReleasePlan) bool {
	now := time.Now().UnixMilli()
	return r != nil && r.InstanceUuid == p.InstanceUUID && len(r.ProcessId) == 36 && uuid.Validate(r.ProcessId) == nil && r.ProcessId != uuid.Nil.String() &&
		r.CheckedAtMs > now-10_000 && r.CheckedAtMs <= now+1000
}

// checkBatch 只推进已落盘的批次，校验源版本、清单、实例范围、原始回执和当前文件。
func (s *SafeReleaseService) checkBatch(ctx context.Context, p *SafeReleasePlan, running bool) (string, error) {
	db := s.db.WithContext(ctx)
	var batch model.DeliveryBatch
	var target model.DeliveryTarget
	var step model.DeliveryStep
	if s.delivery == nil || s.delivery.files == nil || db.First(&batch, p.BatchID).Error != nil || batch.CreatedBy != p.Actor || batch.State != model.DeliveryBatchSucceeded ||
		db.Where("batch_id = ? AND target_id = ?", batch.ID, p.InstanceID).Take(&target).Error != nil || target.State != model.DeliveryTargetStateReadbackOK || target.CurrentStep != "" ||
		db.Where("target_id = ? AND name = ?", target.ID, "activate").Take(&step).Error != nil || step.State != model.DeliveryStepSkipped || !strings.HasPrefix(step.Receipt, "disk_written_pending_restart:") {
		return "", ErrDeliveryManifestChanged
	}
	digest, items, err := s.delivery.validateManifest(batch.ManifestID, []uint{p.InstanceID}, p.Actor)
	if err != nil || digest == "" || digest != batch.ManifestDigest || (p.ManifestDigest != "" && p.ManifestDigest != digest) ||
		target.AppliedDigest != deliveryFilesDigest(items[p.InstanceID]) || target.AppliedDigest != target.ExpectedDigest {
		return "", ErrDeliveryManifestChanged
	}
	id, err := strconv.ParseUint(batch.ManifestID, 10, 64)
	var manifest model.ReleaseManifest
	var source model.GitOpsSource
	if err != nil || db.First(&manifest, id).Error != nil || manifest.Environment != p.Namespace || db.First(&source, 1).Error != nil ||
		!source.Enabled || source.State != "ready" || source.Revision != manifest.Revision ||
		(p.ProcessID == "" && (source.Commit != manifest.SourceCommit || source.Tree != manifest.SourceTree)) {
		return "", ErrDeliveryManifestChanged
	}
	// 重新确认目标快照和全部受管路径，不能借同批重启带入额外配置或旧清单。
	var snap model.ReleaseManifestTargetSnapshot
	var managed []model.GitOpsManagedFile
	if db.Where("manifest_id = ? AND target_id = ?", manifest.ID, p.InstanceID).Take(&snap).Error != nil ||
		!snap.Authorized || !snap.Online || snap.InstanceRevision != p.LifecycleRevision ||
		db.Where("environment = ? AND instance_id = ?", p.Namespace, p.InstanceID).Find(&managed).Error != nil ||
		len(managed) != len(items[p.InstanceID]) {
		return "", ErrDeliveryManifestChanged
	}
	expected := make(map[string]string, len(managed))
	for _, file := range managed {
		if file.SourceID != source.ID || file.BindingRevision != source.Revision || file.SourceCommit != manifest.SourceCommit || file.SourceTree != manifest.SourceTree {
			return "", ErrDeliveryManifestChanged
		}
		expected[file.Path] = file.ExpectedHash
	}
	if p.FilesDigest != "" && p.FilesDigest != target.AppliedDigest {
		return "", ErrDeliveryManifestChanged
	}
	p.FilesDigest = target.AppliedDigest
	var newer int64
	if db.Model(&model.DeliveryTarget{}).Where("target_id = ? AND batch_id > ? AND state NOT IN ?", p.InstanceID, batch.ID, []model.DeliveryTargetState{model.DeliveryTargetStateSkipped, model.DeliveryTargetStatePending}).Count(&newer).Error != nil || newer != 0 {
		return "", ErrDeliveryManifestChanged
	}
	sampledAfter := time.Now().Add(-time.Second)
	if running {
		if s.delivery.sample == nil {
			return "", ErrDeliveryManifestChanged
		}
		if sampled, err := s.delivery.sample(ctx, p.Actor, p.InstanceID); err != nil || sampled != p.InstanceID {
			return "", ErrDeliveryManifestChanged
		}
	}
	for _, f := range items[p.InstanceID] {
		if f.Kind != "config" || f.Source != "git" || f.Version != manifest.SourceCommit || f.SecretReference != "" || expected[f.Path] != f.Digest {
			return "", ErrDeliveryManifestChanged
		}
		delete(expected, f.Path)
		if p.ProcessID == "" {
			// 预览及审批执行入口调用真实冻结内容解析器，复算清单和快照摘要并验证当前目标。
			if s.delivery.resolve == nil {
				return "", ErrDeliveryManifestChanged
			}
			content, err := s.delivery.resolve(ctx, batch.ManifestID, p.InstanceID, f.Path)
			if err != nil || gitops.ManifestDigest(content) != f.Digest {
				return "", ErrDeliveryManifestChanged
			}
		}
		actual, err := s.delivery.files.HashFile(ctx, p.InstanceID, f.Path)
		if err != nil || f.Digest == "" {
			return "", ErrDeliveryManifestChanged
		}
		if !running && actual != f.Digest {
			return "", ErrDeliveryManifestChanged
		}
		if running {
			var drift model.GitOpsDrift
			if db.Where("instance_id = ? AND path = ? AND environment = ? AND source_type = ? AND expected_hash = ? AND actual_hash = ? AND owner_id = 0 AND source_revision = ?",
				p.InstanceID, f.Path, p.Namespace, "managed_git", f.Digest, actual, manifest.SourceCommit).Take(&drift).Error != nil ||
				drift.SampledAt == nil || drift.SampledAt.Before(sampledAfter) || drift.SampledAt.After(time.Now()) ||
				!(actual == f.Digest && drift.State == "checked" || drift.State == "equivalent" && drift.Reason == "semantic_match" && drift.ExpectedSemanticHash != "" && drift.ExpectedSemanticHash == drift.ActualSemanticHash) {
				return "", ErrDeliveryManifestChanged
			}
		}
	}
	return digest, nil
}
