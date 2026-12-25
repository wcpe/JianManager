package gitops

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestCanonicalManifestJSONStableOrderingAndDigest(t *testing.T) {
	itemsA := []ManifestItemView{
		{TargetID: 2, Kind: "config", Path: "z.yml", Digest: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Source: "git"},
		{TargetID: 1, Kind: "artifact", Path: "server.jar", Version: "1.0", Digest: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Source: "lock"},
	}
	itemsB := []ManifestItemView{itemsA[1], itemsA[0]}
	first, err := CanonicalManifestJSON("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "prod", "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd", "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", itemsA)
	require.NoError(t, err)
	second, err := CanonicalManifestJSON("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "prod", "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd", "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", itemsB)
	require.NoError(t, err)
	require.Equal(t, first, second)
	require.Equal(t, ManifestDigest(first), ManifestDigest(second))

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(first, &decoded))
	require.NotContains(t, string(first), "createdAt")
	require.NotContains(t, string(first), "createdBy")
	require.NotContains(t, string(first), "manifestId")
}

func TestManifestDigestChangesWhenInputChanges(t *testing.T) {
	base, err := CanonicalManifestJSON("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "prod", "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd", "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", nil)
	require.NoError(t, err)
	changed, err := CanonicalManifestJSON("ffffffffffffffffffffffffffffffffffffffff", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "prod", "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd", "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", nil)
	require.NoError(t, err)
	require.NotEqual(t, ManifestDigest(base), ManifestDigest(changed))
}

func TestSortedManifestConfigItemsStableAcrossInputOrder(t *testing.T) {
	a := []model.ReleaseManifestItem{
		{TargetID: 1, Kind: "config", Path: "z.properties", Digest: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Source: "git"},
		{TargetID: 1, Kind: "effective_config", Path: "z.properties", Digest: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Source: "baseline"},
	}
	b := []model.ReleaseManifestItem{a[1], a[0]}
	first, err := digestJSON(sortedManifestConfigItems(a))
	require.NoError(t, err)
	second, err := digestJSON(sortedManifestConfigItems(b))
	require.NoError(t, err)
	require.Equal(t, first, second)
	require.Equal(t, "config", sortedManifestConfigItems(a)[0].Kind)
}

func TestArtifactLockNormalizationAndDigest(t *testing.T) {
	lock := model.ReleaseArtifactLock{Entries: `[{"targetId":2,"kind":" ARTIFACT ","path":" server.jar ","version":" 1.0 ","digest":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA","source":" CATALOG "},{"targetId":1,"kind":"config","path":"server.properties","digest":"BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB","source":"git"}]`}
	entries, err := parseArtifactLock(lock)
	require.NoError(t, err)
	require.Equal(t, "artifact", entries[1].Kind)
	require.Equal(t, "server.jar", entries[1].Path)
	require.Equal(t, strings.Repeat("a", 64), entries[1].Digest)
	require.Equal(t, "catalog", entries[1].Source)
	digest, err := digestJSON(entries)
	require.NoError(t, err)
	require.Equal(t, digest, ManifestDigest(mustJSON(t, entries)))
}

func TestArtifactLockRejectsDuplicateNormalizedEntries(t *testing.T) {
	_, err := parseArtifactLock(model.ReleaseArtifactLock{Entries: `[{"kind":"artifact","path":"server.jar","digest":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"},{"kind":" ARTIFACT ","path":" server.jar ","digest":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]`})
	require.ErrorIs(t, err, ErrMissingArtifactDigest)
}

func TestFilterEnvironmentFiles(t *testing.T) {
	files := filterEnvironmentFiles(map[string]string{
		"environments/prod/base/server.properties": "prod",
		"environments/test/base/server.properties": "test",
		"README.md": "ignored",
	}, "prod")
	require.Equal(t, map[string]string{"environments/prod/base/server.properties": "prod"}, files)
}

func TestSupersedeCreatesReplacementRelationAndIsIdempotent(t *testing.T) {
	db := testDB(t)
	require.NoError(t, db.AutoMigrate(&model.ReleaseManifest{}, &model.ReleaseManifestTargetSnapshot{}, &model.ReleaseManifestSupersession{}))
	old := &model.ReleaseManifest{Revision: 1, SourceCommit: strings.Repeat("a", 40), SourceTree: strings.Repeat("b", 40), Environment: "prod", ArtifactLockID: "lock", ConfigDigest: strings.Repeat("c", 64), ArtifactLockDigest: strings.Repeat("d", 64), TargetSnapshotDigest: strings.Repeat("e", 64), Digest: strings.Repeat("f", 64), State: ManifestStateVerified, CreatedBy: 7}
	replacement := &model.ReleaseManifest{Revision: 1, SourceCommit: strings.Repeat("a", 40), SourceTree: strings.Repeat("b", 40), Environment: "prod", ArtifactLockID: "lock", ConfigDigest: strings.Repeat("c", 64), ArtifactLockDigest: strings.Repeat("d", 64), TargetSnapshotDigest: strings.Repeat("e", 64), Digest: strings.Repeat("0", 64), State: ManifestStateCandidate, CreatedBy: 7}
	require.NoError(t, db.Create(old).Error)
	replacement.SupersedesID = old.ID
	require.NoError(t, db.Create(replacement).Error)
	for _, id := range []uint{old.ID, replacement.ID} {
		require.NoError(t, db.Create(&model.ReleaseManifestTargetSnapshot{ManifestID: id, TargetID: 1, InstanceRevision: 1, Status: "RUNNING", Online: true, Authorized: true, CapabilitiesDigest: strings.Repeat("a", 64), SnapshotDigest: strings.Repeat("b", 64), DriftState: "checked"}).Error)
	}
	svc := NewManifestService(db, nil, nil)
	ctx := WithManifestTargetAccess(t.Context(), func(uint) bool { return true })
	got, err := svc.Supersede(ctx, 7, old.ID, "替代旧清单")
	require.NoError(t, err)
	require.Equal(t, old.ID, got.ID)
	require.Equal(t, ManifestStateSuperseded, got.State)
	var relation model.ReleaseManifestSupersession
	require.NoError(t, db.First(&relation).Error)
	require.Equal(t, replacement.ID, relation.ManifestID)
	require.Equal(t, old.ID, relation.SupersedesID)
	_, err = svc.Supersede(ctx, 7, old.ID, "重复请求")
	require.NoError(t, err)
	var count int64
	require.NoError(t, db.Model(&model.ReleaseManifestSupersession{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	out, err := json.Marshal(value)
	require.NoError(t, err)
	return out
}
