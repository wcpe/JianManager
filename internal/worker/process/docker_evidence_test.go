package process

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDockerEvidenceRejectsNameReuse(t *testing.T) {
	for _, mode := range []string{"original", "reused", "empty", "foreign-label", "managed-replacement", "missing-label", "conflicting-owner"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			m := NewManager(dir)
			owner, err := m.dockerOwner()
			require.NoError(t, err)
			fakePreflightDocker(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/info"):
					w.Write([]byte(`{"ID":"test-engine"}`))
				case strings.HasSuffix(r.URL.Path, "/version"):
					w.Write([]byte(`{"ApiVersion":"1.47"}`))
				case strings.HasSuffix(r.URL.Path, "/containers/json"):
					if mode == "empty" {
						w.Write([]byte("[]"))
						return
					}
					id := "original-id"
					labels := map[string]string{containerManagedLabelKey: "true", containerWorkerLabelKey: owner, containerInstanceLabelKey: "demo"}
					if mode != "original" {
						id = "replacement-id"
						if mode != "managed-replacement" && mode != "conflicting-owner" {
							labels = map[string]string{}
						}
					}
					if mode == "missing-label" {
						labels[containerManagedLabelKey] = "true"
						labels[containerWorkerLabelKey] = owner
					}
					if mode == "conflicting-owner" {
						labels[containerWorkerLabelKey] = "foreign"
					}
					if mode == "foreign-label" {
						labels[containerInstanceLabelKey] = "another"
					}
					json.NewEncoder(w).Encode([]any{map[string]any{"Id": id, "Names": []string{"/jianmanager-demo"}, "State": "running", "Labels": labels}})
				default:
					http.Error(w, "gone", 404)
				}
			})
			cli := newFakeDockerClient()
			seedDockerBinding(t, m, cli)
			proof, err := m.dockerBinding(t.Context(), cli, "")
			require.NoError(t, err)
			require.NoError(t, m.saveDockerRun("demo", "original-id", proof))
			ev := m.ProbeInstanceEvidence([]string{"demo"})
			switch mode {
			case "original", "managed-replacement":
				require.Len(t, ev, 1)
				require.True(t, ev[0].Running)
			case "empty":
				require.Len(t, ev, 1)
				require.False(t, ev[0].Running)
			default:
				require.Empty(t, ev)
			}
		})
	}
}

func TestUnknownDockerEvidenceWithIncompleteInventory(t *testing.T) {
	for _, mode := range []string{"empty", "null", "unavailable"} {
		t.Run(mode, func(t *testing.T) {
			m := NewManager(t.TempDir())
			fakePreflightDocker(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/info"):
					w.Write([]byte(`{"ID":"test-engine"}`))
				case strings.HasSuffix(r.URL.Path, "/version"):
					w.Write([]byte(`{"ApiVersion":"1.47"}`))
				case strings.HasSuffix(r.URL.Path, "/containers/json"):
					switch mode {
					case "empty":
						w.Write([]byte("[]"))
					case "null":
						w.Write([]byte("null"))
					default:
						http.Error(w, "unavailable", 500)
					}
				default:
					http.NotFound(w, r)
				}
			})
			result := m.ProbeInstanceEvidence([]string{"demo"})
			if mode == "empty" {
				require.Len(t, result, 1)
				require.False(t, result[0].Running)
			} else {
				require.Empty(t, result)
			}
		})
	}
}
