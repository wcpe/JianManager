package localipc

import (
	"encoding/json"
	"net"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateHandshakeRejectsVersionTargetGenerationAndPermission(t *testing.T) {
	base := Identity{DeploymentID: "demo", Role: RoleWorker, NodeID: "node-a", Generation: 7}
	tests := []struct {
		name   string
		mutate func(Handshake) Handshake
		expect Expectation
		code   ErrorCode
	}{
		{"version", func(h Handshake) Handshake { h.ProtocolVersion = 99; return h }, Expectation{Identity: base}, ErrorUnsupportedVersion},
		{"target", func(h Handshake) Handshake { h.NodeID = "node-b"; return h }, Expectation{Identity: base}, ErrorTargetMismatch},
		{"generation", func(h Handshake) Handshake { h.Generation = 8; return h }, Expectation{Identity: base}, ErrorGenerationMismatch},
		{"permission", func(h Handshake) Handshake { h.Permission = PermissionRead; return h }, Expectation{Identity: base, Permission: PermissionControl}, ErrorPermissionDenied},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := base.Handshake("request-1", PermissionControl)
			err := ValidateHandshake(tc.mutate(got), tc.expect)
			var pe *ProtocolError
			require.ErrorAs(t, err, &pe)
			require.Equal(t, tc.code, pe.Code)
		})
	}
}

func TestFrameRoundTripAndSizeLimit(t *testing.T) {
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	done := make(chan error, 1)
	go func() { done <- EncodeFrame(left, map[string]any{"action": "status", "value": 1}) }()
	var got map[string]any
	require.NoError(t, DecodeFrame(right, &got))
	require.Equal(t, "status", got["action"])
	require.NoError(t, <-done)
	require.Error(t, EncodeFrame(right, make([]byte, MaxFrameSize)))
}

func TestEndpointSanitizesAndUsesStableShape(t *testing.T) {
	got := Endpoint("/run/app", "demo/one", RoleWorker, "node a")
	if runtime.GOOS == "windows" {
		require.Contains(t, got, "jianmanager-demo-one-worker-node-a")
	} else {
		require.Equal(t, "/run/app/ipc/jianmanager-demo-one-worker-node-a.sock", got)
	}
}

func TestResponseJSONCompatibility(t *testing.T) {
	resp := Response{Handshake: Handshake{RequestID: "r"}, OK: true}
	raw, err := json.Marshal(resp)
	require.NoError(t, err)
	require.Contains(t, string(raw), "requestId")
}

func TestAuthorizeBindsOSPermissionRoleAndGeneration(t *testing.T) {
	worker := Identity{DeploymentID: "test", Role: RoleWorker, NodeID: "worker-a", Generation: 9}
	cp := Identity{DeploymentID: "test", Role: RoleControlPlane, Generation: 9}
	for _, tc := range []struct {
		name               string
		target             Identity
		action             string
		generation         uint64
		granted, requested Permission
		code               ErrorCode
	}{
		{"status", worker, "status", 0, PermissionRead, PermissionRead, ""},
		{"health", cp, "health", 0, PermissionControl, PermissionControl, ""},
		{"preview", worker, "preview_stop", 9, PermissionRead, PermissionRead, ""},
		{"preview-generation", worker, "preview_stop", 0, PermissionRead, PermissionRead, ErrorGenerationMismatch},
		{"control", worker, "prepare_stop", 9, PermissionControl, PermissionControl, ""},
		{"read-only", worker, "cancel_stop", 9, PermissionRead, PermissionControl, ErrorPermissionDenied},
		{"self-declared-admin", worker, "commit_stop", 9, PermissionRead, PermissionAdmin, ErrorPermissionDenied},
		{"wrong-scope", worker, "prepare_stop", 9, PermissionControl, PermissionRead, ErrorPermissionDenied},
		{"unknown-permission", worker, "status", 9, PermissionControl, "unknown", ErrorPermissionDenied},
		{"missing-generation", worker, "commit_stop", 0, PermissionControl, PermissionControl, ErrorGenerationMismatch},
		{"stale", worker, "prepare_stop", 8, PermissionControl, PermissionControl, ErrorGenerationMismatch},
		{"cp-control", cp, "prepare_stop", 9, PermissionControl, PermissionControl, ErrorInvalidRequest},
		{"unknown-action", worker, "anything", 9, PermissionControl, PermissionControl, ErrorInvalidRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := Request{Handshake: tc.target.Handshake("id", tc.requested), Action: tc.action}
			req.Generation = tc.generation
			err := authorize(&req, tc.target, tc.granted)
			if tc.code != "" {
				require.True(t, IsCode(err, tc.code), "%v", err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.target.Generation, req.Generation)
			if tc.action == "prepare_stop" {
				require.Equal(t, PermissionControl, req.Permission)
			} else {
				require.Equal(t, PermissionRead, req.Permission)
			}
		})
	}
}

func TestValidateResponseRejectsUnrelatedOrInvalidReplies(t *testing.T) {
	identity := Identity{DeploymentID: "test", Role: RoleWorker, NodeID: "node", Generation: 9}
	req := Request{Handshake: identity.Handshake("id", PermissionRead), Action: "status"}
	for _, mutate := range []func(*Response){
		func(r *Response) { r.RequestID = "different" },
		func(r *Response) { r.ProtocolVersion++ },
		func(r *Response) { r.Role = RoleControlPlane },
		func(r *Response) { r.DeploymentID = "wrong" },
		func(r *Response) { r.NodeID = "other" },
		func(r *Response) { r.Generation++ },
		func(r *Response) { r.Permission = PermissionAdmin },
		func(r *Response) { r.OK = false },
		func(r *Response) { r.Error = &ProtocolError{Code: ErrorInternal} },
	} {
		resp := Response{Handshake: req.Handshake, OK: true}
		mutate(&resp)
		require.Error(t, validateResponse(identity, req, resp))
	}
	identity.Generation = 0
	req.Generation = 0
	require.True(t, IsCode(validateResponse(identity, req, Response{Handshake: req.Handshake, OK: true}), ErrorGenerationMismatch))
}
