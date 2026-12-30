package gitops

import (
	"context"
	"strconv"
	"strings"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/pluginconfig"
)

// PluginReceipt records only successful readback and the opaque backup
// identifier. It is not evidence that a game process reloaded anything.
type PluginReceipt struct {
	Digests  map[string]string
	Written  map[string]bool
	BackupID string
}
type pluginDelivery struct {
	binding  instanceImportBinding
	plans    map[string][]byte
	baseline map[string]string
}

// DeliverPlugins is wired exclusively to the approved delivery executor. It
// verifies the frozen batch, reads all source layers at the same revision and
// requires both the reviewed projection and a fresh per-file node snapshot.
func (s *ManifestService) DeliverPlugins(ctx context.Context, pool *cpgrpc.ClientPool, actor uint, manifestID, digest string, target uint) (PluginReceipt, error) {
	var none PluginReceipt
	mid, err := strconv.ParseUint(manifestID, 10, 64)
	if err != nil || mid == 0 || actor == 0 || target == 0 || !manifestDigestPattern.MatchString(digest) {
		return none, ErrInvalidRequest
	}
	m, err := s.Get(ctx, uint(mid))
	if err != nil {
		return none, err
	}
	if m.CreatedBy != actor || m.State != ManifestStateVerified || m.Digest != digest || !strings.HasPrefix(m.ArtifactLockID, pluginLockPrefix) {
		return none, ErrManifestImmutable
	}
	input, err := s.pluginDeliveryInputs(ctx, *m, target)
	if err != nil {
		return none, err
	}
	preview, err := pluginBatch(ctx, s.db, pool, target, input.plans, nil)
	if err != nil {
		return none, err
	}
	receipt := PluginReceipt{Digests: map[string]string{}, Written: map[string]bool{}}
	for _, f := range preview.Files {
		if len(f.ChangedFields) > 0 && input.baseline[f.Path] != f.Sha256 {
			return none, ErrSourceChanged
		}
		receipt.Written[f.Path] = len(f.ChangedFields) > 0
	}
	// Check current source, identity, ownership and approvals again after the
	// network read. No database transaction spans worker communication.
	latest, err := s.Get(ctx, uint(mid))
	if err != nil || latest.Digest != digest || latest.CreatedBy != actor || latest.State != ManifestStateVerified {
		return none, ErrInputChanged
	}
	if _, _, err = s.currentPluginInputs(ctx, *m, target); err != nil {
		return none, err
	}
	result, err := pluginBatch(ctx, s.db, pool, target, input.plans, preview)
	if err != nil {
		return none, err
	}
	for _, f := range result.Files {
		receipt.Digests[f.Path] = f.Sha256
	}
	receipt.BackupID = result.BackupId
	return receipt, nil
}

func (s *ManifestService) currentPluginInputs(ctx context.Context, m model.ReleaseManifest, target uint) (model.GitOpsSource, pluginDelivery, error) {
	var src model.GitOpsSource
	var zero pluginDelivery
	db := s.db.WithContext(ctx)
	if db.First(&src, singletonID).Error != nil || !src.Enabled || src.Revision != m.Revision || src.Commit != m.SourceCommit || src.Tree != m.SourceTree {
		return src, zero, ErrInputChanged
	}
	var snaps []model.ReleaseManifestTargetSnapshot
	if err := db.Where("manifest_id = ?", m.ID).Find(&snaps).Error; err != nil {
		return src, zero, err
	}
	items, err := s.frozenItems(ctx, m, snaps)
	if err != nil {
		return src, zero, err
	}
	ids := make([]uint, 0, len(snaps))
	var inst model.Instance
	for _, snap := range snaps {
		ids = append(ids, snap.TargetID)
		if snap.TargetID == target && (db.First(&inst, target).Error != nil || !TargetMatches(m.ArtifactLockID, inst, snap)) {
			return src, zero, ErrInputChanged
		}
	}
	if inst.ID != target {
		return src, zero, ErrTargetUnsupported
	}
	lock, err := s.artifactLock(ctx, m.ArtifactLockID)
	if err != nil || lock.Digest != m.ArtifactLockDigest || ManifestDigest([]byte(lock.Entries)) != m.ArtifactLockDigest {
		return src, zero, ErrInputChanged
	}
	frozen, err := parseArtifactLock(lock)
	if err != nil {
		return src, zero, err
	}
	entries, bindings, err := s.instanceConfigInputs(ctx, src, m.Environment, ids, true, pluginEntryIDs(frozen))
	if err != nil {
		return src, zero, err
	}
	hash, err := digestJSON(entries)
	if err != nil || m.ArtifactLockDigest != hash || m.ArtifactLockID != pluginLockPrefix+hash {
		return src, zero, ErrInputChanged
	}

	input := pluginDelivery{binding: bindings[target], baseline: map[string]string{}, plans: map[string][]byte{}}
	expected := make(map[string]string)
	locked := map[string]artifactLockEntry{}
	for _, e := range entries {
		if e.TargetID == target {
			input.baseline[e.Path] = e.PluginBaseline
			expected[e.Path] = e.Digest
			locked[e.Path] = e
		}
	}
	for _, item := range items {
		if item.TargetID != target {
			continue
		}
		if item.Kind != "config" || item.Source != "git" || item.Version != m.SourceCommit || item.SecretReference != "" || item.Digest != expected[item.Path] || !pluginconfig.ValidPath(item.Path) {
			return src, zero, ErrInputChanged
		}
		delete(expected, item.Path)
	}
	if len(expected) != 0 || len(input.baseline) == 0 {
		return src, zero, ErrInputChanged
	}
	var managed []model.GitOpsManagedFile
	if err := db.Where("instance_id = ? AND environment = ?", target, m.Environment).Find(&managed).Error; err != nil {
		return src, zero, err
	}
	for _, r := range managed {
		if e, ok := locked[r.Path]; ok && r.EntryID == e.PluginEntryID && r.PluginBaseline == e.PluginBaseline && r.ExpectedHash == e.Digest && importDigest(r.PluginPlan) == e.Digest {
			input.plans[r.Path] = []byte(r.PluginPlan)
		}
	}
	if len(input.plans) != len(input.baseline) {
		return src, zero, ErrInputChanged
	}
	return src, input, nil
}

func (s *ManifestService) pluginDeliveryInputs(ctx context.Context, m model.ReleaseManifest, target uint) (pluginDelivery, error) {
	src, input, err := s.currentPluginInputs(ctx, m, target)
	if err != nil {
		return pluginDelivery{}, err
	}
	paths := map[string]bool{input.binding.root(m.Environment) + "instance.yaml": true}
	for p := range input.plans {
		paths[pluginconfig.RepoPath(p)] = true
	}
	files, err := s.remote.ReadRemoteFiles(ctx, src, m.SourceCommit, m.SourceTree, func(name string) bool { return paths[name] })
	if err != nil {
		return pluginDelivery{}, ErrSourceUnavailable
	}
	for p, cached := range input.plans {
		plan, err := renderPlugin(m.Environment, input.binding, p, files)
		if err != nil || plan != string(cached) {
			return pluginDelivery{}, ErrInputChanged
		}
	}
	return input, nil
}
