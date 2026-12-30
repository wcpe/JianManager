package gitops

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"github.com/wcpe/JianManager/internal/platform/pluginconfig"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type pluginReadings struct {
	*workerpb.PluginConfigResponse
	generation string
}

// pluginBatch is the only RPC path for plugin configuration. No worker-
// supplied string is forwarded until it has been checked against the plan.
func pluginBatch(ctx context.Context, db *gorm.DB, pool *cpgrpc.ClientPool, id uint, plans map[string][]byte, preview *pluginReadings) (*pluginReadings, error) {
	target, err := (repository{db.WithContext(ctx)}).sampleTarget(id)
	if err != nil {
		return nil, err
	}
	offline := sampleFailure{ErrWorkerUnavailable, "offline"}
	invalid := sampleFailure{ErrSourceChanged, "source_changed"}
	if pool == nil || target.NodeStatus != model.NodeStatusOnline || target.NodeUUID == "" || target.UUID == "" {
		return nil, offline
	}
	client, ok := pool.Get(target.NodeUUID)
	if !ok || client.Worker == nil {
		return nil, offline
	}
	if len(plans) == 0 || len(plans) > gitopsconfig.MaxFiles {
		return nil, ErrInvalidRequest
	}
	req := &workerpb.PluginConfigRequest{InstanceUuid: target.UUID, Revision: pluginconfig.Version}
	if preview != nil {
		if target.generation(preview.Generation) != preview.generation || len(preview.Files) != len(plans) {
			return nil, invalid
		}
		req.Apply = true
		req.ExpectedGeneration = preview.Generation
	}
	allowed := map[string]map[string]bool{}
	total := 0
	for i, p := range slices.Sorted(maps.Keys(plans)) {
		plan, err := pluginconfig.Decode(p, plans[p])
		if err != nil {
			return nil, ErrAllowlistViolation
		}
		total += len(plans[p])
		if total > gitopsconfig.MaxBytes {
			return nil, ErrPayloadTooLarge
		}
		keys := map[string]bool{}
		for k := range plan.Values {
			keys[k] = true
		}
		for _, k := range plan.Remove {
			keys[k] = true
		}
		allowed[p] = keys
		file := &workerpb.PluginConfigInput{Path: p, Plan: plans[p]}
		if preview != nil {
			if preview.Files[i].Path != p {
				return nil, invalid
			}
			file.ExpectedSnapshot = preview.Files[i].Snapshot
		}
		req.Files = append(req.Files, file)
	}
	op, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := client.Worker.ProcessGitOpsPlugins(op, req)
	if err != nil || out == nil {
		return nil, sampleRPCFailure(err)
	}
	switch out.ErrorCode {
	case "":
	case "SOURCE_CHANGED", "INSTANCE_RESTARTED":
		return nil, invalid
	case "PLUGIN_FIELD_MISSING":
		return nil, sampleFailure{ErrPluginMissing, "plugin_field_missing"}
	case "PLUGIN_FIELD_CONFLICT":
		return nil, sampleFailure{ErrPluginConflict, "plugin_field_conflict"}
	case "PLUGIN_BACKUP_FAILED":
		return nil, ErrPluginBackup
	case "PLUGIN_RESTORE_CONFLICT":
		return nil, ErrPluginRecovery
	case "ALLOWLIST_VIOLATION":
		return nil, sampleFailure{ErrAllowlistViolation, "allowlist_violation"}
	case "PAYLOAD_TOO_LARGE":
		return nil, sampleFailure{ErrPayloadTooLarge, "too_large"}
	default:
		return nil, sampleFailure{ErrWorkerUnavailable, "read_failed"}
	}
	if !sampleDigest.MatchString(out.Generation) || len(out.Files) != len(plans) || req.Apply && out.Generation != req.ExpectedGeneration {
		return nil, invalid
	}
	if out.BackupId != "" && (!req.Apply || uuid.Validate(out.BackupId) != nil || len(out.BackupId) != 36) {
		return nil, invalid
	}
	for i, f := range out.Files {
		if f == nil || f.Path != req.Files[i].Path || !sampleDigest.MatchString(f.Sha256) || !sampleDigest.MatchString(f.Snapshot) {
			return nil, invalid
		}
		matches := f.Sha256 == pluginconfig.Digest(plans[f.Path])
		if (len(f.ChangedFields) == 0) != matches || req.Apply && !matches {
			return nil, invalid
		}
		for j, k := range f.ChangedFields {
			if !allowed[f.Path][k] || j > 0 && f.ChangedFields[j-1] >= k {
				return nil, invalid
			}
		}
	}
	current, err := (repository{db.WithContext(ctx)}).sampleTarget(id)
	if err != nil {
		return nil, err
	}
	if _, ok := pool.Get(target.NodeUUID); !ok || current.NodeStatus != model.NodeStatusOnline {
		return nil, offline
	}
	if current.generation(out.Generation) != target.generation(out.Generation) {
		return nil, invalid
	}
	return &pluginReadings{out, target.generation(out.Generation)}, nil
}

const (
	ErrPluginMissing  Code = "PLUGIN_FIELD_MISSING"
	ErrPluginConflict Code = "PLUGIN_FIELD_CONFLICT"
	ErrPluginBackup   Code = "PLUGIN_BACKUP_FAILED"
	ErrPluginRecovery Code = "PLUGIN_RESTORE_CONFLICT"
)

func (s *ImportDriftService) pluginDrift(ctx context.Context, instanceID uint, rows []model.GitOpsDrift, readings map[string]driftReading) error {
	plans := map[string][]byte{}
	for _, r := range rows {
		if r.OwnerID != 0 || r.SourceType != managedGitSourceType || !pluginconfig.ValidPath(r.Path) {
			continue
		}
		plans[r.Path] = nil
	}
	if len(plans) == 0 {
		return nil
	}
	var files []model.GitOpsManagedFile
	if err := s.db.WithContext(ctx).Where("instance_id = ? AND path IN ?", instanceID, slices.Collect(maps.Keys(plans))).Find(&files).Error; err != nil {
		return err
	}
	for _, f := range files {
		if _, ok := plans[f.Path]; ok && importDigest(f.PluginPlan) == f.ExpectedHash && pluginconfig.RepoPath(f.Path) == f.RepoPath {
			for _, r := range rows {
				if r.OwnerID == 0 && r.Path == f.Path && r.ExpectedHash == f.ExpectedHash && r.SourceRevision == f.SourceCommit && r.Environment == f.Environment {
					plans[f.Path] = []byte(f.PluginPlan)
					break
				}
			}
		}
	}
	out, err := pluginBatch(ctx, s.db, s.pool, instanceID, plans, nil)
	if err != nil {
		for p := range plans {
			readings[p] = driftReading{failure: err}
		}
		return err
	}
	for _, item := range out.Files {
		readings[item.Path] = driftReading{hash: item.Sha256, generation: out.generation}
	}
	return nil
}
