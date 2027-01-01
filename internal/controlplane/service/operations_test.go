package service

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestOperationTransitions(t *testing.T) {
	for _, kind := range []string{"drain", "retire"} {
		require.True(t, opStep(kind, "review", "approve"))
		for _, action := range []string{"stop", "hold", "archive", "detach", "open", "complete", "start"} {
			require.False(t, opStep(kind, "review", action))
			require.False(t, opStep(kind, "detached", action))
		}
	}
	require.False(t, opStep("drain", "stopped", "start"))
	require.False(t, opStep("drain", "held", "open"))
	require.False(t, opStep("retire", "approved", "detach"))
	require.True(t, opStep("retire", "archived", "detach"))
	require.True(t, opStep("drain", "ready", "open"))
	require.True(t, opStep("drain", "reopened", "complete"))
}
func TestRouteReceiptsBoundToRegisteredTargets(t *testing.T) {
	gate := opMember{ID: 1, NodeID: 1, Role: "gateway"}
	p := scopePlan{Members: []opMember{gate, {ID: 2, NodeID: 2, Port: 21000, Role: "target", Endpoint: deskDigest("192.0.2.1")}, {ID: 3, NodeID: 1, Role: "refuge", Port: 21001}}, Routes: map[uint]map[uint]string{1: {2: "backend", 3: "safe"}}}
	n := 0
	w := windowPulse{Routes: map[string]routeCount{"backend": {Host: "192.0.2.1", Port: 21000, Online: &n}, "safe": {Host: "127.0.0.1", Port: 21001, Online: &n}}, Online: &n, Owner: "closed", Refuge: "safe"}
	require.True(t, matchingRoutes(p, gate, w))
	w.Refuge = "backend"
	require.False(t, matchingRoutes(p, gate, w))
	w.Refuge = "safe"
	n = 2
	require.False(t, matchingRoutes(p, gate, w))
	n = 0
	w.Routes["backend"] = routeCount{Host: "192.0.2.2", Port: 21000, Online: &n}
	require.False(t, matchingRoutes(p, gate, w))
	delete(w.Routes, "backend")
	require.False(t, matchingRoutes(p, gate, w))
}
func TestBedrockCommandCannotInjectArguments(t *testing.T) {
	spec := &LaunchSpec{CoreKind: "bedrock", CoreJar: "bedrock_server", LauncherDigest: deskDigest("sample")}
	cmd, e := deriveStartCommand(spec)
	require.NoError(t, e)
	require.Equal(t, "./bedrock_server", cmd)
	spec.JvmArgs = []string{"extra"}
	_, e = deriveStartCommand(spec)
	require.Error(t, e)
	spec.JvmArgs = nil
	spec.CoreJar = "../other"
	_, e = deriveStartCommand(spec)
	require.Error(t, e)
}
