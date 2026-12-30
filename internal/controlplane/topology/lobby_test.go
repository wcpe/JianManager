package topology

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTopologyLobbyMemberIsExclusive(t *testing.T) {
	old, err := ParseYAML([]byte(validManifestYAML))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(old)
	if err != nil || strings.Contains(string(raw), "lobbyClusterId") {
		t.Fatalf("legacy JSON changed: %v", err)
	}
	body := strings.Replace(validManifestYAML, "  routes:", `    - serverId: entrance
      instanceRef: common-entrance
      kind: backend
      serviceRole: login
      agentRole: bukkit
      lobbyClusterId: 30
      desiredState: active
  routes:`, 1)
	m, err := ParseYAML([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Spec.Servers) != 3 || m.Spec.Servers[2].LobbyClusterID != 30 {
		t.Fatal("missing entry binding")
	}
	for _, line := range []string{"zoneRef: zone-1", "clusterRef: prod-proxy", "isDefaultEntry: true", "poolRefs: [lobby]", "routeGroupRefs: [prod-main]"} {
		if _, err := ParseYAML([]byte(strings.Replace(body, "lobbyClusterId: 30", "lobbyClusterId: 30\n      "+line, 1))); err == nil {
			t.Fatalf("unexpected dual membership for %s", line)
		}
	}
	m.Spec.Servers[0].LobbyClusterID = 30
	if m.Validate() == nil {
		t.Fatal("proxy cannot join lobby")
	}
	m.Spec.Servers[0].LobbyClusterID = 0
	m.Spec.Pools["lobby"] = Pool{Members: []string{"entrance"}}
	if m.Validate() == nil {
		t.Fatal("route pool cannot include entry lobby")
	}
}
