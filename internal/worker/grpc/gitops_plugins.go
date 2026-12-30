package grpc

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"github.com/wcpe/JianManager/internal/platform/pluginconfig"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// ProcessGitOpsPlugins never accepts arbitrary file contents or exposes
// existing YAML. A read-only pass must precede each batch of writes.
func (s *Server) ProcessGitOpsPlugins(ctx context.Context, req *workerpb.PluginConfigRequest) (*workerpb.PluginConfigResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	index := 0
	var backupID string
	fail := func(code string) (*workerpb.PluginConfigResponse, error) {
		return &workerpb.PluginConfigResponse{ErrorCode: code, FailedIndex: uint32(index), BackupId: backupID}, nil
	}
	if req.GetInstanceUuid() == "" || req.Revision != pluginconfig.Version || len(req.Files) == 0 || len(req.Files) > gitopsconfig.MaxFiles || req.Apply != (req.ExpectedGeneration != "") {
		return fail(sampleDenied)
	}
	digest := pluginconfig.Digest([]byte(req.InstanceUuid))
	lock := &s.pluginConfigLocks[(int(digest[0])+int(digest[1])*7)%len(s.pluginConfigLocks)]
	lock.Lock()
	defer lock.Unlock()
	inst, ok := s.manager.ConfigSampleSnapshot(req.InstanceUuid)
	if !ok || inst.WorkDir == "" {
		return fail(sampleReadError)
	}
	if inst.State != process.StateStopped && (inst.State != process.StateRunning || inst.StartedAt.IsZero()) {
		return fail(sampleRestarted)
	}
	gen := configGeneration(req.InstanceUuid, inst)
	if req.Apply && req.ExpectedGeneration != gen {
		return fail(sampleRestarted)
	}
	sameInstance := func() bool {
		current, exists := s.manager.ConfigSampleSnapshot(req.InstanceUuid)
		return exists && current == inst
	}
	valid := func() bool { return ctx.Err() == nil && sameInstance() }
	jobs := make([]pluginJob, len(req.Files))
	seen := map[string]bool{}
	total, original, rendered, changed := 0, 0, 0, 0
	for i, item := range req.Files {
		index = i
		if item == nil || seen[strings.ToLower(item.Path)] || req.Apply != (item.ExpectedSnapshot != "") {
			return fail(sampleDenied)
		}
		seen[strings.ToLower(item.Path)] = true
		if !valid() {
			return fail(sampleRestarted)
		}
		total += len(item.Plan)
		if total > gitopsconfig.MaxBytes {
			return fail(sampleLimit)
		}
		plan, err := pluginconfig.Decode(item.Path, item.Plan)
		if err != nil {
			return fail(sampleDenied)
		}
		snap, err := pluginFile(inst.WorkDir, gen, item.Path)
		if err != nil {
			return fail(sampleReadError)
		}
		if req.Apply && snap.token != item.ExpectedSnapshot {
			return fail(sampleChanged)
		}
		original += len(snap.raw)
		if original > gitopsconfig.MaxBytes {
			return fail(sampleLimit)
		}
		projection, err := pluginconfig.Project(plan, snap.raw, os.LookupEnv)
		if err != nil {
			if errors.Is(err, pluginconfig.ErrMissing) {
				return fail("PLUGIN_FIELD_MISSING")
			}
			if errors.Is(err, pluginconfig.ErrConflict) {
				return fail("PLUGIN_FIELD_CONFLICT")
			}
			return fail(sampleDenied)
		}
		rendered += len(projection.Next)
		if rendered > gitopsconfig.MaxBytes {
			return fail(sampleLimit)
		}
		if len(projection.Changed) != 0 {
			changed++
		}
		jobs[i] = pluginJob{plan: plan, before: snap, projection: projection}
	}
	if !valid() {
		return fail(sampleRestarted)
	}
	if req.Apply && changed > 0 {
		var err error
		backupID, err = s.backupPlugins(inst.WorkDir, req.InstanceUuid, jobs)
		if err != nil {
			return fail("PLUGIN_BACKUP_FAILED")
		}
	}
	uncertain := false
	rollback := func(code string) (*workerpb.PluginConfigResponse, error) {
		if !restorePlugins(inst.WorkDir, gen, jobs, sameInstance) || uncertain {
			return fail("PLUGIN_RESTORE_CONFLICT")
		}
		return fail(code)
	}
	if req.Apply {
		for i := range jobs {
			index = i
			j := &jobs[i]
			if len(j.projection.Changed) == 0 {
				continue
			}
			if err := replacePluginFile(inst.WorkDir, gen, j.plan.Path, j.before, j.projection.Next, valid); err != nil {
				return rollback(sampleChanged)
			}
			snap, err := pluginFile(inst.WorkDir, gen, j.plan.Path)
			if err != nil || !bytes.Equal(snap.raw, j.projection.Next) {
				uncertain = true
				return rollback(sampleChanged)
			}
			j.written = &snap
		}
	}
	out := &workerpb.PluginConfigResponse{Generation: gen, BackupId: backupID}
	for i, j := range jobs {
		index = i
		current, err := pluginFile(inst.WorkDir, gen, j.plan.Path)
		expected := &j.before
		if j.written != nil {
			expected = j.written
		}
		if err != nil || !sameSampleFile(current.info, expected.info) || current.token != expected.token {
			return rollback(sampleChanged)
		}
		projection := j.projection
		if req.Apply {
			projection, err = pluginconfig.Project(j.plan, current.raw, os.LookupEnv)
			if err != nil || len(projection.Changed) != 0 || projection.Hash != pluginconfig.Digest(req.Files[i].Plan) {
				return rollback(sampleChanged)
			}
		}
		out.Files = append(out.Files, &workerpb.PluginConfigReading{Path: j.plan.Path, Sha256: projection.Hash, Snapshot: current.token, ChangedFields: projection.Changed})
	}
	if !valid() {
		return rollback(sampleRestarted)
	}
	return out, nil
}
