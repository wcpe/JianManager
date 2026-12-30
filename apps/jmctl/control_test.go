package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestWorkerStopNeedsLivePreviewAndMatchingOperation(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		flags                   controlFlags
		blocked, broken, commit bool
		want                    error
	}{
		{"preview", controlFlags{preview: true}, false, false, false, nil},
		{"unconfirmed", controlFlags{json: true}, false, false, false, errRefused},
		{"wrong-action", controlFlags{accept: "restart-abc"}, false, false, false, errRefused},
		{"active-restore", controlFlags{accept: "stop-abc"}, true, false, false, errRefused},
		{"lost-receipt", controlFlags{accept: "stop-abc"}, false, true, true, errPartial},
		{"confirmed", controlFlags{accept: "stop-abc"}, false, false, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			var op string
			rpc := func(ctx context.Context, target componentTarget, pid int, g uint64, action string, payload, out any) (uint64, error) {
				calls = append(calls, action)
				require.Equal(t, 123, pid)
				if action == "status" {
					require.Zero(t, g)
					return 5, nil
				}
				require.Equal(t, uint64(5), g)
				var result any
				switch action {
				case "preview_stop":
					p := impactPreview{Fingerprint: "abc", Interruptions: []string{"lobby"}}
					if tc.blocked {
						p.Blocked = []string{"restore"}
					}
					result = p
				case "prepare_stop":
					params := payload.(map[string]any)
					op = params["operationId"].(string)
					require.NotEmpty(t, op)
					require.Equal(t, "abc", params["fingerprint"])
					require.Equal(t, true, params["acceptImpact"])
					result = map[string]any{"prepared": true, "ticket": "test-ticket"}
				case "commit_stop":
					require.Equal(t, map[string]string{"operationId": op, "ticket": "test-ticket"}, payload)
					if tc.broken {
						return 0, errors.New("missing response")
					}
					result = map[string]bool{"submitted": true}
				default:
					t.Fatalf("意外动作 %s", action)
				}
				data, err := json.Marshal(result)
				require.NoError(t, err)
				return 5, json.Unmarshal(data, out)
			}
			p, err := submitWorkerStop(t.Context(), componentTarget{}, 123, serviceStop, tc.flags, rpc)
			require.ErrorIs(t, err, tc.want)
			require.Equal(t, "stop-abc", p.Fingerprint)
			want := []string{"status", "preview_stop"}
			if tc.commit {
				want = append(want, "prepare_stop", "commit_stop")
			}
			require.Equal(t, want, calls)
		})
	}
}
func TestParseSCMState(t *testing.T) {
	u := serviceTarget{Name: "worker", Unit: "unit"}
	s, err := parseSCMStatus(u, "STATE : 4 RUNNING\r\nPID : 345\r\n")
	require.NoError(t, err)
	require.True(t, s.Running)
	require.Equal(t, 345, s.PID)
	_, err = parseSCMStatus(u, "STATE : 3 STOP_PENDING")
	require.Error(t, err)
	_, err = parseSCMStatus(u, "")
	require.Error(t, err)
}
func TestDeploymentLockSerializesChanges(t *testing.T) {
	root := t.TempDir()
	release, err := lockDeployment(root)
	require.NoError(t, err)
	_, err = lockDeployment(root)
	release()
	require.ErrorIs(t, err, errRefused)
	again, err := lockDeployment(root)
	require.NoError(t, err)
	again()
}
