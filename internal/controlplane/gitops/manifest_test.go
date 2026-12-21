package gitops

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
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
