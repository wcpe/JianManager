package topology

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestServingClientCompletenessAndFreshness(t *testing.T) {
	at := time.Now()
	sample := ServingSnapshot{Namespace: "dev", NamespaceID: 3, ServerID: "sample", RunID: uuid.NewString(), OperationID: uuid.NewString(),
		State: "DRAINED", Sequence: 2, Draining: true, Ready: true, Fresh: true, AdmissionsClosed: true, SafeToStop: true, ObservedAtMs: at.UnixMilli()}
	require.True(t, sample.Drained(at, sample.RunID, sample.OperationID))
	require.False(t, sample.Serving(at))
	require.False(t, sample.Drained(at, uuid.NewString(), sample.OperationID))
	require.False(t, sample.Drained(at, sample.RunID, uuid.NewString()))
	require.False(t, sample.Drained(at.Add(10*time.Second), sample.RunID, sample.OperationID))
	require.False(t, sample.Drained(at.Add(-time.Second), sample.RunID, sample.OperationID))
	packet, err := json.Marshal(sample)
	require.NoError(t, err)
	for _, key := range []string{"namespace", "namespaceId", "serverId", "sequence", "runId", "operationId", "state", "draining", "fresh", "ready",
		"admissionsClosed", "safeToStop", "observedAtMs", "players", "activeRooms", "reservations", "pendingWrites"} {
		t.Run(key, func(t *testing.T) {
			var body map[string]any
			require.NoError(t, json.Unmarshal(packet, &body))
			delete(body, key)
			raw, _ := json.Marshal(body)
			_, err := decodeServing(raw, nil, sample.Namespace, sample.ServerID)
			require.ErrorIs(t, err, ErrDrift)
			body[key] = nil
			raw, _ = json.Marshal(body)
			_, err = decodeServing(raw, nil, sample.Namespace, sample.ServerID)
			require.ErrorIs(t, err, ErrDrift)
		})
	}
	for _, counts := range []struct{ players, rooms, reservations, writes int }{{1, 0, 0, 0}, {0, 1, 0, 0}, {0, 0, 1, 0}, {0, 0, 0, 1}, {-1, 0, 0, 0}} {
		m := sample
		m.Players, m.ActiveRooms, m.Reservations, m.PendingWrites = counts.players, counts.rooms, counts.reservations, counts.writes
		require.False(t, m.Drained(at, m.RunID, m.OperationID))
	}
	v, err := decodeServing(packet, nil, sample.Namespace, sample.ServerID)
	require.NoError(t, err)
	require.Equal(t, sample, v)
	_, err = decodeServing(packet, nil, "other", sample.ServerID)
	require.ErrorIs(t, err, ErrDrift)
}

func TestServingTransportRejectsLegacyAndForeignResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "untrusted content", http.StatusConflict)
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(srv.URL, "bk_example", nil)
	require.NoError(t, err)
	_, err = client.SetServingDrain(context.Background(), ServingIntent{}, true)
	require.ErrorIs(t, err, ErrRejected)
	_, err = client.ServingStatus(context.Background(), "test", "node")
	require.ErrorIs(t, err, ErrDrift)
	require.NotContains(t, err.Error(), "untrusted")
}
