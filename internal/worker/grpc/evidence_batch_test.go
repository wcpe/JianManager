package grpc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestEvidenceBatchBounded(t *testing.T) {
	root := t.TempDir()
	srv := NewServer(process.NewManager(root), "test-node", nil, nil, nil)
	var info, lists atomic.Int32
	var interrupt atomic.Bool
	live, abort := context.WithCancel(t.Context())
	defer abort()
	e := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_ping" {
			w.Header().Set("API-Version", "1.47")
			return
		}
		if r.Method != "GET" {
			t.Error("unexpected write")
			return
		}

		switch {
		case strings.HasSuffix(r.URL.Path, "/info"):
			info.Add(1)
			w.Write([]byte(`{"ID":"original"}`))
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			lists.Add(1)
			if interrupt.Load() {
				abort()
			}
			json.NewEncoder(w).Encode([]any{map[string]any{"Id": "foreign", "State": "running", "Names": []string{"/jianmanager-plain"}, "Labels": map[string]string{}}, map[string]any{"Id": "else", "State": "running", "Names": []string{"/jianmanager-conflict"}, "Labels": map[string]string{"com.jianmanager.instance": "different"}}})
		default:
			http.Error(w, "missing", 404)
		}
	}))
	defer e.Close()
	t.Setenv("DOCKER_HOST", "tcp://"+e.Listener.Addr().String())
	for _, k := range []string{"DOCKER_API_VERSION", "DOCKER_CERT_PATH", "DOCKER_TLS_VERIFY"} {
		t.Setenv(k, "")
	}
	var ids []string
	for i := range 130 {
		ids = append(ids, fmt.Sprintf("missing-%02d", i))
	}
	info.Store(0)
	lists.Store(0)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	out, err := srv.ProbeInstanceEvidence(ctx, &workerpb.ProbeInstanceEvidenceRequest{InstanceUuids: ids})
	require.NoError(t, err)
	require.Len(t, out.Evidence, len(ids))
	require.EqualValues(t, 1, lists.Load())
	require.EqualValues(t, 2, info.Load())
	cancel()
	lists.Store(0)
	_, err = srv.ProbeInstanceEvidence(ctx, &workerpb.ProbeInstanceEvidenceRequest{InstanceUuids: ids[:3]})
	require.ErrorIs(t, err, context.Canceled)
	require.Zero(t, lists.Load())
	interrupt.Store(true)
	info.Store(0)
	_, err = srv.ProbeInstanceEvidence(live, &workerpb.ProbeInstanceEvidenceRequest{InstanceUuids: ids})
	require.ErrorIs(t, err, context.Canceled)
	require.EqualValues(t, 1, lists.Load())
	require.EqualValues(t, 1, info.Load())
}
