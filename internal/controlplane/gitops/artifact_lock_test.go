package gitops

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func lockFixture(t *testing.T) (*ManifestService, context.Context, ArtifactLockRequest) {
	t.Helper()
	db := testDB(t)
	require.NoError(t, db.AutoMigrate(&model.ReleaseArtifactLock{}, &model.Instance{}, &model.Asset{}, &model.ArtifactCatalogVersion{}))
	for id, kind := range []model.AssetType{model.AssetTypeCore, model.AssetTypePlugin} {
		target := uint(id + 1)
		require.NoError(t, db.Create(&model.Instance{ID: target, UUID: fmt.Sprint(target), Name: "test", Type: model.InstanceTypeMinecraftJava, Role: model.InstanceRoleBackend, Status: model.InstanceStatusRunning}).Error)
		asset := model.Asset{Type: kind, Size: 3, RelPath: "artifacts/fixture.jar", SHA256: ManifestDigest([]byte("jar"))}
		require.NoError(t, db.Create(&asset).Error)
		require.NoError(t, db.Create(&model.ArtifactCatalogVersion{Type: kind, PackageKey: "demo", SourceKey: "build", Version: "001A", VersionDigest: model.IdentityDigest("001A"), AssetID: asset.ID, SHA256: asset.SHA256}).Error)
	}
	s := NewManifestService(db, nil, nil)
	s.SetArtifactReader(func(_ context.Context, a model.Asset) error {
		if a.Size != 3 || a.SHA256 != ManifestDigest([]byte("jar")) {
			return errors.New("字节校验失败")
		}
		return nil
	})
	ctx := WithManifestTargetAccess(t.Context(), func(uint) bool { return true })
	return s, ctx, ArtifactLockRequest{Entries: []ArtifactLockInput{{TargetID: 2, VersionID: 1}, {TargetID: 1, VersionID: 2}}}
}

func TestArtifactLockCanonicalOwnerAndRetry(t *testing.T) {
	s, ctx, in := lockFixture(t)
	first, reused, err := s.CreateArtifactLock(ctx, 7, in)
	require.NoError(t, err)
	require.False(t, reused)
	require.Equal(t, 2, first.EntryCount)
	in.Entries[0], in.Entries[1] = in.Entries[1], in.Entries[0]
	retry, reused, err := s.CreateArtifactLock(ctx, 7, in)
	require.NoError(t, err)
	require.True(t, reused)
	require.Equal(t, first, retry)
	other, reused, err := s.CreateArtifactLock(ctx, 8, in)
	require.NoError(t, err)
	require.False(t, reused)
	require.NotEqual(t, first.ID, other.ID)
	require.Equal(t, first.Digest, other.Digest)
	var row model.ReleaseArtifactLock
	require.NoError(t, s.db.First(&row, "id = ?", first.ID).Error)
	require.Contains(t, row.Entries, `"ownerId":7`)
	require.Contains(t, row.Entries, `"schema":2`)
	require.Contains(t, row.Entries, `"path":"plugins/demo.jar"`)
	require.Contains(t, row.Entries, `"path":"server.jar"`)
	require.NotContains(t, row.Entries, "fixture.jar")
	require.NotContains(t, row.Entries, "versionId")
	require.Less(t, strings.Index(row.Entries, `"targetId":1`), strings.Index(row.Entries, `"targetId":2`))
	s.SetArtifactReader(nil)
	_, _, err = s.CreateArtifactLock(ctx, 7, in)
	require.ErrorIs(t, err, ErrMissingArtifactDigest)
}

func manifestLockFixture(t *testing.T) (*ManifestService, context.Context, ManifestCreateRequest) {
	t.Helper()
	s, ctx, in := lockFixture(t)
	require.NoError(t, s.db.AutoMigrate(&model.ReleaseManifest{}, &model.ReleaseManifestItem{}, &model.ReleaseManifestTargetSnapshot{}, &model.ReleaseManifestVerification{}, &model.GitOpsBaseline{}, &model.GitOpsInstanceOverride{}, &model.GitOpsDrift{}))
	s.remote = start(s.db, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/repos/team/config/git/commits/" + remoteBase:
			return response(200, remoteObject(remoteBase, remoteTree, remoteRoot)), nil
		case "/repos/team/config/git/trees/" + remoteTree:
			return remoteListing(remoteTree), nil
		default:
			return nil, errors.New("非预期请求")
		}
	})
	t.Cleanup(s.remote.Close)
	src := model.GitOpsSource{ID: 1, GitOpsBinding: binding(), State: "ready", Commit: remoteBase, Tree: remoteTree}
	src.Revision = 7
	require.NoError(t, s.db.Create(&src).Error)
	lock, _, err := s.CreateArtifactLock(ctx, 7, in)
	require.NoError(t, err)
	return s, ctx, ManifestCreateRequest{SourceCommit: src.Commit, Environment: "prod", ArtifactLockID: lock.ID, TargetIDs: []uint{2, 1}, ExpectedRevision: src.Revision}
}

func TestManifestLockExactScopeAndBytes(t *testing.T) {
	s, ctx, in := manifestLockFixture(t)
	_, err := s.Create(ctx, 8, in)
	require.ErrorIs(t, err, ErrMissingArtifactDigest)
	for _, ids := range [][]uint{{1}, {1, 2, 3}} {
		other := in
		other.TargetIDs = ids
		_, err = s.Create(ctx, 7, other)
		require.ErrorIs(t, err, ErrTargetUnsupported)
	}
	out, err := s.Create(ctx, 7, in)
	require.NoError(t, err)
	require.False(t, out.Reused)
	verification, err := s.Verify(ctx, 7, out.Manifest.ID)
	require.NoError(t, err)
	require.Equal(t, ManifestStateVerified, verification.State, "%+v", verification.Reasons)
	s.SetArtifactReader(func(context.Context, model.Asset) error { return errors.New("私有路径") })
	_, err = s.Create(ctx, 7, in)
	require.ErrorIs(t, err, ErrMissingArtifactDigest)
	verification, err = s.Verify(ctx, 7, out.Manifest.ID)
	require.NoError(t, err)
	require.Equal(t, ManifestStateInvalid, verification.State)
	require.Equal(t, string(ErrMissingArtifactDigest), verification.Reasons[0].Code)
	require.NotContains(t, string(mustJSON(t, verification)), "私有路径")
	frozen, err := s.Get(ctx, out.Manifest.ID)
	require.NoError(t, err)
	require.Equal(t, out.Manifest.Digest, frozen.Digest)
	require.Equal(t, out.Manifest.ArtifactLockDigest, frozen.ArtifactLockDigest)
}

func legacyLockFixture(t *testing.T, data string) (*ManifestService, context.Context, model.ReleaseManifest, model.ReleaseArtifactLock) {
	t.Helper()
	s, ctx, in := manifestLockFixture(t)
	legacy := model.ReleaseArtifactLock{ID: "legacy", Available: true, Entries: data}
	entries, err := parseArtifactLock(legacy)
	require.NoError(t, err)
	legacy.Digest, err = digestJSON(entries)
	require.NoError(t, err)
	require.NoError(t, s.db.Create(&legacy).Error)
	in.ArtifactLockID = legacy.ID
	if artifactLockEntryRequiresCatalog(entries[0]) {
		_, err = s.Create(ctx, 7, in)
		require.ErrorIs(t, err, ErrMissingArtifactDigest)
	}
	var src model.GitOpsSource
	require.NoError(t, s.db.First(&src).Error)
	items, config, err := s.collectItems(ctx, 7, src, in, entries)
	require.NoError(t, err)
	digest, targets, err := s.collectTargets(ctx, 7, in.Environment, in.TargetIDs, in.ArtifactLockID)
	require.NoError(t, err)
	manifest := model.ReleaseManifest{CreatedBy: 7, SourceCommit: remoteBase, SourceTree: remoteTree, Revision: 7, Environment: in.Environment, ConfigDigest: config, TargetSnapshotDigest: digest, ArtifactLockID: legacy.ID, ArtifactLockDigest: legacy.Digest, State: ManifestStateCandidate}
	manifest.Digest, err = releaseDigest(manifest, items)
	require.NoError(t, err)
	require.NoError(t, s.db.Create(&manifest).Error)
	for i := range items {
		items[i].ManifestID = manifest.ID
	}
	require.NoError(t, s.db.Create(&items).Error)
	for i := range targets {
		targets[i].ManifestID = manifest.ID
	}
	require.NoError(t, s.db.Create(&targets).Error)
	return s, ctx, manifest, legacy
}

func TestManifestLegacyLockReadOnlyAndFrozenDigest(t *testing.T) {
	s, ctx, manifest, legacy := legacyLockFixture(t, `[{"kind":"config","path":"server.properties","digest":"`+strings.Repeat("a", 64)+`"}]`)
	s.SetArtifactReader(nil)
	v, err := s.Verify(ctx, 7, manifest.ID)
	require.NoError(t, err)
	require.Equal(t, ManifestStateVerified, v.State, "%+v", v.Reasons)
	require.NoError(t, s.db.Model(&manifest).Update("artifact_lock_digest", strings.Repeat("f", 64)).Error)
	v, err = s.Verify(ctx, 7, manifest.ID)
	require.NoError(t, err)
	require.Equal(t, ManifestStateInvalid, v.State)
	var stored model.ReleaseArtifactLock
	require.NoError(t, s.db.First(&stored, "id = ?", legacy.ID).Error)
	require.Equal(t, legacy.Entries, stored.Entries)
}

func TestManifestLegacyArtifactReadsAndBindsUniqueVersion(t *testing.T) {
	digest := ManifestDigest([]byte("jar"))
	s, ctx, m, lock := legacyLockFixture(t, `[{"kind":"plugin","path":"plugins/demo.jar","version":"001A","digest":"`+digest+`"}]`)
	var reads int
	s.SetArtifactReader(func(_ context.Context, a model.Asset) error {
		reads++
		require.Equal(t, model.AssetTypePlugin, a.Type)
		return nil
	})
	v, err := s.Verify(ctx, 7, m.ID)
	require.NoError(t, err)
	require.Equal(t, ManifestStateVerified, v.State, "%+v", v.Reasons)
	require.Equal(t, 1, reads)
	s.SetArtifactReader(func(context.Context, model.Asset) error { return errors.New("内容已损坏") })
	v, err = s.Verify(ctx, 7, m.ID)
	require.NoError(t, err)
	require.Equal(t, ManifestStateInvalid, v.State)
	s.SetArtifactReader(nil)
	v, err = s.Verify(ctx, 7, m.ID)
	require.NoError(t, err)
	require.Equal(t, ManifestStateInvalid, v.State)
	s.SetArtifactReader(func(context.Context, model.Asset) error { return nil })
	// 即使原登记未变，慢读期间新增相同版本与内容的别名也会让历史引用失去唯一性。
	ambiguous := WithArtifactLockRecheck(ctx, func() bool {
		var alias model.ArtifactCatalogVersion
		require.NoError(t, s.db.First(&alias, 2).Error)
		alias.ID = 0
		alias.SourceKey = "mirror"
		require.NoError(t, s.db.Create(&alias).Error)
		return true
	})
	v, err = s.Verify(ambiguous, 7, m.ID)
	require.NoError(t, err)
	require.Equal(t, ManifestStateInvalid, v.State)
	require.Equal(t, string(ErrInputChanged), v.Reasons[0].Code)
	v, err = s.Verify(ctx, 7, m.ID)
	require.NoError(t, err)
	require.Equal(t, ManifestStateInvalid, v.State)
	require.Equal(t, string(ErrMissingArtifactDigest), v.Reasons[0].Code)
	var stored model.ReleaseArtifactLock
	require.NoError(t, s.db.First(&stored, "id = ?", lock.ID).Error)
	require.Equal(t, lock.Entries, stored.Entries)
}

func TestManifestLegacyArtifactRejectsUncertainIdentity(t *testing.T) {
	s, ctx, _ := lockFixture(t)
	for i, item := range []artifactLockEntry{
		{Kind: "artifact", Path: "unknown.jar", Version: "001A"},
		{Kind: "plugin", Path: "test.jar"},
		{Kind: "plugin", Path: "test.jar", Version: "001a"},
	} {
		item.Digest = ManifestDigest([]byte("jar"))
		items := []artifactLockEntry{item}
		lock := model.ReleaseArtifactLock{ID: fmt.Sprint(i), Available: true, Entries: string(mustJSON(t, items)), Digest: ManifestDigest(mustJSON(t, items))}
		require.NoError(t, s.db.Create(&lock).Error)
		_, err := s.prepareManifestLock(ctx, 7, lock.ID, []uint{1}, &lock.Digest)
		require.ErrorIs(t, err, ErrMissingArtifactDigest, "%+v", item)
	}
}

func TestManifestLockSourceChangedBeforeTransaction(t *testing.T) {
	s, ctx, in := manifestLockFixture(t)
	change := func(field string, value any) context.Context {
		return WithArtifactLockRecheck(ctx, func() bool {
			require.NoError(t, s.db.Model(&model.GitOpsSource{}).Where("id = ?", 1).Update(field, value).Error)
			return true
		})
	}
	_, err := s.Create(change("commit_sha", remoteTip), 7, in)
	require.ErrorIs(t, err, ErrInputChanged)
	var count int64
	require.NoError(t, s.db.Model(&model.ReleaseManifest{}).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, s.db.Model(&model.GitOpsSource{}).Where("id = ?", 1).Update("commit_sha", remoteBase).Error)
	created, err := s.Create(ctx, 7, in)
	require.NoError(t, err)
	_, err = s.Create(change("revision", 8), 7, in)
	require.ErrorIs(t, err, ErrInputChanged)
	require.NoError(t, s.db.Model(&model.GitOpsSource{}).Where("id = ?", 1).Update("revision", 7).Error)
	for field, value := range map[string]any{"enabled": false, "tree_sha": remoteNewTree, "commit_sha": remoteTip, "revision": 8} {
		v, err := s.Verify(change(field, value), 7, created.Manifest.ID)
		require.NoError(t, err)
		require.Equal(t, ManifestStateInvalid, v.State, field)
		require.Equal(t, string(ErrInputChanged), v.Reasons[0].Code)
		require.NoError(t, s.db.Model(&model.GitOpsSource{}).Where("id = ?", 1).Updates(map[string]any{"enabled": true, "tree_sha": remoteTree, "commit_sha": remoteBase, "revision": 7}).Error)
	}
}

func TestManifestLockSourceRevisionChangesIdentity(t *testing.T) {
	s, ctx, in := manifestLockFixture(t)
	first, err := s.Create(ctx, 7, in)
	require.NoError(t, err)
	in.ExpectedRevision++
	require.NoError(t, s.db.Model(&model.GitOpsSource{}).Where("id = ?", 1).Update("revision", in.ExpectedRevision).Error)
	next, err := s.Create(ctx, 7, in)
	require.NoError(t, err)
	require.False(t, next.Reused)
	require.Equal(t, in.ExpectedRevision, next.Manifest.Revision)
	require.NotEqual(t, first.Manifest.Digest, next.Manifest.Digest)
	require.Equal(t, first.Manifest.ArtifactLockDigest, next.Manifest.ArtifactLockDigest)
}

func TestArtifactLockChannelRebinding(t *testing.T) {
	s, ctx, in := lockFixture(t)
	local, _, err := s.CreateArtifactLock(ctx, 7, in)
	require.NoError(t, err)
	require.NoError(t, s.db.AutoMigrate(&model.ArtifactStorageChannel{}))
	ch := model.ArtifactStorageChannel{Type: model.ArtifactStorageS3, Name: "store", Endpoint: "store.invalid", Bucket: "original", Prefix: "assets"}
	require.NoError(t, s.db.Create(&ch).Error)
	require.NoError(t, s.db.Model(&model.Asset{}).Where("id = ?", 2).Updates(map[string]any{"storage_backend": model.AssetBackendS3, "storage_state": model.AssetStorageExternal, "storage_channel_id": ch.ID}).Error)
	external, reused, err := s.CreateArtifactLock(ctx, 7, in)
	require.NoError(t, err)
	require.True(t, reused)
	require.Equal(t, local, external)
	s.SetArtifactReader(func(_ context.Context, a model.Asset) error {
		if a.StorageChannelID == ch.ID {
			require.NoError(t, s.db.Model(&ch).UpdateColumn("bucket", "other").Error)
		}
		return nil
	})
	_, _, err = s.CreateArtifactLock(ctx, 8, in)
	require.ErrorIs(t, err, ErrInputChanged)
	var count int64
	require.NoError(t, s.db.Model(&model.ReleaseArtifactLock{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestArtifactLockConcurrentRetry(t *testing.T) {
	s, ctx, in := lockFixture(t)
	type response struct {
		result ArtifactLockResult
		reused bool
		err    error
	}
	const n = 8
	responses := make(chan response, n)
	start := make(chan struct{})
	for range n {
		go func() {
			<-start
			out, reused, err := s.CreateArtifactLock(ctx, 7, in)
			responses <- response{out, reused, err}
		}()
	}
	close(start)
	var created int
	var first ArtifactLockResult
	for i := range n {
		got := <-responses
		require.NoError(t, got.err)
		if !got.reused {
			created++
		}
		if i == 0 {
			first = got.result
		}
		require.Equal(t, first, got.result)
	}
	require.Equal(t, 1, created)
	var count int64
	require.NoError(t, s.db.Model(&model.ReleaseArtifactLock{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestArtifactLockRejectsInvalidAndConflictingEntries(t *testing.T) {
	s, ctx, in := lockFixture(t)
	_, _, err := s.CreateArtifactLock(ctx, 0, in)
	require.ErrorIs(t, err, ErrSignature)
	denied := WithManifestTargetAccess(ctx, func(id uint) bool { return id == 1 })
	_, _, err = s.CreateArtifactLock(denied, 7, in)
	require.ErrorIs(t, err, ErrForbidden)
	for _, entries := range [][]ArtifactLockInput{nil, {{0, 1}}, {{2, 0}}, {{1, 1}, {1, 1}}} {
		_, _, err = s.CreateArtifactLock(ctx, 7, ArtifactLockRequest{Entries: entries})
		require.ErrorIs(t, err, ErrInvalidRequest)
	}
	_, _, err = s.CreateArtifactLock(ctx, 7, ArtifactLockRequest{Entries: []ArtifactLockInput{{3, 1}}})
	require.ErrorIs(t, err, ErrTargetUnsupported)
	for _, id := range []uint{1, 2} {
		var v model.ArtifactCatalogVersion
		require.NoError(t, s.db.First(&v, id).Error)
		v.ID = 0
		v.SourceKey = "other"
		require.NoError(t, s.db.Create(&v).Error)
		_, _, err = s.CreateArtifactLock(ctx, 7, ArtifactLockRequest{Entries: []ArtifactLockInput{{1, id}, {1, v.ID}}})
		require.ErrorIs(t, err, ErrInvalidRequest)
	}
	for _, key := range []string{"con", "aux.jar", "com9.test", "lpt1", "a.", "../bad", "demo:bad", "a\\b", "nul"} {
		require.NoError(t, s.db.Model(&model.ArtifactCatalogVersion{}).Where("id = ?", 2).Update("package_key", key).Error)
		_, _, err = s.CreateArtifactLock(ctx, 7, in)
		require.ErrorIs(t, err, ErrInvalidRequest, key)
	}
	var count int64
	require.NoError(t, s.db.Model(&model.ReleaseArtifactLock{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestArtifactLockEnvelopeAndCountLimits(t *testing.T) {
	s, ctx, _ := lockFixture(t)
	var versions []model.ArtifactCatalogVersion
	var entries []catalogLockEntry
	for i := range 256 {
		v := model.ArtifactCatalogVersion{Type: model.AssetTypePlugin, PackageKey: fmt.Sprintf("p%03d", i), SourceKey: "repo", Version: "1", VersionDigest: model.IdentityDigest("1"), AssetID: 2, SHA256: ManifestDigest([]byte("jar"))}
		versions = append(versions, v)
		e, err := catalogEntry(1, v)
		require.NoError(t, err)
		entries = append(entries, e)
	}
	// 用合法的版本文本填满含所有者的整份封套，再仅增加一个字节。
	remaining := 60*1024 - len(mustJSON(t, lockEnvelope{Schema: 2, OwnerID: 7, Entries: entries}))
	require.Positive(t, remaining)
	for i := range versions {
		n := min(remaining, 127)
		version := strings.Repeat("x", n+1)
		versions[i].Version = model.CatalogVersionText(version)
		versions[i].VersionDigest = model.IdentityDigest(version)
		remaining -= n
	}
	require.Zero(t, remaining)
	require.NoError(t, s.db.CreateInBatches(&versions, 64).Error)
	in := ArtifactLockRequest{}
	for _, v := range versions {
		in.Entries = append(in.Entries, ArtifactLockInput{1, v.ID})
	}
	reads := 0
	s.SetArtifactReader(func(context.Context, model.Asset) error { reads++; return nil })
	lock, _, err := s.CreateArtifactLock(ctx, 7, in)
	require.NoError(t, err)
	require.Equal(t, 256, lock.EntryCount)
	prepared, err := s.prepareManifestLock(ctx, 7, lock.ID, []uint{1}, nil)
	require.NoError(t, err)
	require.Len(t, prepared.lock.Entries, 60*1024)
	require.Len(t, prepared.versions, 256)
	require.Equal(t, 2, reads)
	_, _, err = s.CreateArtifactLock(ctx, 7, ArtifactLockRequest{Entries: append(in.Entries, ArtifactLockInput{1, 1})})
	require.ErrorIs(t, err, ErrInvalidRequest)
	require.NoError(t, s.db.Model(&versions[255]).Updates(map[string]any{"version": "xx", "version_digest": model.IdentityDigest("xx")}).Error)
	_, _, err = s.CreateArtifactLock(ctx, 7, in)
	require.ErrorIs(t, err, ErrInvalidRequest)
	require.Equal(t, 2, reads)
}

func TestArtifactLockRechecksBindingsAndAuthority(t *testing.T) {
	s, ctx, in := lockFixture(t)
	allowed := true
	access := WithManifestTargetAccess(ctx, func(id uint) bool { return id == 1 || allowed })
	s.SetArtifactReader(func(context.Context, model.Asset) error { allowed = false; return nil })
	_, _, err := s.CreateArtifactLock(access, 7, in)
	require.ErrorIs(t, err, ErrInputChanged)
	// 单连接数据库中，回调若错误地在事务内访问外层连接会自锁。
	s.SetArtifactReader(func(ctx context.Context, a model.Asset) error {
		return s.db.WithContext(ctx).Model(&model.ArtifactCatalogVersion{}).Where("asset_id = ?", a.ID).Update("source_key", "moved").Error
	})
	_, _, err = s.CreateArtifactLock(ctx, 7, in)
	require.ErrorIs(t, err, ErrInputChanged)
	var count int64
	require.NoError(t, s.db.Model(&model.ReleaseArtifactLock{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestManifestLockRechecksBeforeReuseAndVerification(t *testing.T) {
	s, ctx, in := manifestLockFixture(t)
	created, err := s.Create(ctx, 7, in)
	require.NoError(t, err)
	calls := 0
	revoked := WithArtifactLockRecheck(ctx, func() bool {
		calls++
		var count int64
		require.NoError(t, s.db.Model(&model.Instance{}).Count(&count).Error)
		return false
	})
	_, _, err = s.CreateArtifactLock(revoked, 7, ArtifactLockRequest{Entries: []ArtifactLockInput{{1, 1}}})
	require.ErrorIs(t, err, ErrInputChanged)
	_, err = s.Create(revoked, 7, in)
	require.ErrorIs(t, err, ErrInputChanged)
	v, err := s.Verify(revoked, 7, created.Manifest.ID)
	require.NoError(t, err)
	require.Equal(t, ManifestStateInvalid, v.State)
	require.Equal(t, 3, calls)
	change := WithArtifactLockRecheck(ctx, func() bool {
		calls++
		require.NoError(t, s.db.Model(&model.Asset{}).Where("id = ?", 1).Update("rel_path", fmt.Sprintf("moved-%d.jar", calls)).Error)
		return true
	})
	_, err = s.Create(change, 7, in)
	require.ErrorIs(t, err, ErrInputChanged)
	v, err = s.Verify(change, 7, created.Manifest.ID)
	require.NoError(t, err)
	require.Equal(t, ManifestStateInvalid, v.State)
	require.Equal(t, string(ErrInputChanged), v.Reasons[0].Code)
}

func TestManifestLockFrozenTargetsChangeDuringVerify(t *testing.T) {
	s, ctx, in := manifestLockFixture(t)
	created, err := s.Create(ctx, 7, in)
	require.NoError(t, err)
	changed := WithArtifactLockRecheck(ctx, func() bool {
		require.NoError(t, s.db.Where("manifest_id = ? AND target_id = ?", created.Manifest.ID, 2).Delete(&model.ReleaseManifestTargetSnapshot{}).Error)
		return true
	})
	v, err := s.Verify(changed, 7, created.Manifest.ID)
	require.NoError(t, err)
	require.Equal(t, ManifestStateInvalid, v.State)
	require.Equal(t, string(ErrInputChanged), v.Reasons[0].Code)
	_, err = s.Create(ctx, 7, in)
	require.ErrorIs(t, err, ErrInputChanged)
}

func TestManifestLockDirectoryIdentityAndFrozenDigest(t *testing.T) {
	s, ctx, in := manifestLockFixture(t)
	created, err := s.Create(ctx, 7, in)
	require.NoError(t, err)
	// 保留同摘要的另一种制品，确保不误选近似匹配。
	var original model.ArtifactCatalogVersion
	require.NoError(t, s.db.First(&original, 2).Error)
	for _, change := range []map[string]any{{"version": "001a"}, {"version_digest": model.IdentityDigest("001a")}, {"package_key": "other"}, {"source_key": "other"}, {"asset_id": 1}, {"type": model.AssetTypeBlob}} {
		require.NoError(t, s.db.Model(&original).Updates(change).Error)
		_, err = s.Create(ctx, 7, in)
		require.ErrorIs(t, err, ErrMissingArtifactDigest)
		require.NoError(t, s.db.Model(&original).Updates(map[string]any{"type": model.AssetTypePlugin, "version": "001A", "version_digest": model.IdentityDigest("001A"), "package_key": "demo", "source_key": "build", "asset_id": 2}).Error)
	}
	require.NoError(t, s.db.Model(&model.Asset{}).Where("id = ?", 2).Update("storage_state", model.AssetStorageLost).Error)
	_, err = s.Create(ctx, 7, in)
	require.ErrorIs(t, err, ErrMissingArtifactDigest)
	require.NoError(t, s.db.Model(&model.Asset{}).Where("id = ?", 2).Update("storage_state", model.AssetStorageHot).Error)
	retry, err := s.Create(ctx, 7, in)
	require.NoError(t, err)
	require.True(t, retry.Reused)
	require.NoError(t, s.db.Model(created.Manifest).Update("artifact_lock_digest", strings.Repeat("e", 64)).Error)
	v, err := s.Verify(ctx, 7, created.Manifest.ID)
	require.NoError(t, err)
	require.Equal(t, ManifestStateInvalid, v.State)
	// 同时验证清单摘要和制品锁摘要，两者都须拒绝被改动的冻结记录。
	var codes []string
	for _, reason := range v.Reasons {
		codes = append(codes, reason.Code)
	}
	require.Contains(t, codes, string(ErrInputChanged))
	require.Contains(t, codes, string(ErrMissingArtifactDigest))
}
