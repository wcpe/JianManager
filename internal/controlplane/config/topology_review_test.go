package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTopologyAdminReviewConfiguration(t *testing.T) {
	file := filepath.Join(t.TempDir(), "cp.yml")
	require.NoError(t, os.WriteFile(file, []byte("beacon:\n  endpoint: https://example.com\n  topology-admin-reviews:\n    - namespace: test\n      ticket-id: 12\n      plan-digest: "+strings.Repeat("a", 64)+"\n"), 0600))
	t.Setenv("JIANMANAGER_BEACON_TOPOLOGY_NAMESPACES", "dev,test")
	t.Setenv("JIANMANAGER_BEACON_TOPOLOGY_TOKEN", "example")
	c, err := Load(file)
	require.NoError(t, err)
	require.Len(t, c.Beacon.TopologyAdminReviews, 1)
	r := c.Beacon.TopologyAdminReviews[0]
	require.Equal(t, uint(12), r.TicketID)
	require.NoError(t, ValidateBeaconConfig(c.Beacon))
	c.Beacon.TopologyAdminReviews = append(c.Beacon.TopologyAdminReviews, r)
	require.Error(t, ValidateBeaconConfig(c.Beacon))
	c.Beacon.TopologyAdminReviews = c.Beacon.TopologyAdminReviews[:1]
	for _, n := range []string{"prod", "*", "unknown", ""} {
		c.Beacon.TopologyNamespaces = []string{n}
		c.Beacon.TopologyAdminReviews[0].Namespace = n
		require.Error(t, ValidateBeaconConfig(c.Beacon))
	}
}
