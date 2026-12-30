//go:build windows || linux

package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/localipc"
)

func TestWorkerLocalManagementNativeIPC(t *testing.T) {
	f := newStopFixture(t)
	dir := t.TempDir()
	ctx, shutdown := context.WithCancel(t.Context())
	defer shutdown()
	f.shutdown = shutdown
	server, _, err := localipc.Start(ctx, dir, dir, localipc.RoleWorker, "local-worker", 7, f.Handle)
	require.NoError(t, err)
	defer server.Close()
	id := localipc.Identity{DeploymentID: localipc.DeploymentIDForRoot(dir), Role: localipc.RoleWorker, NodeID: "local-worker"}
	call := func(action string, payload, out any) {
		t.Helper()
		generation, err := localipc.Call(t.Context(), dir, id, os.Getpid(), action, payload, out)
		require.NoError(t, err)
		require.EqualValues(t, 7, generation)
		id.Generation = generation
	}
	var status struct {
		Ready    bool
		NodeUUID string
	}
	call("status", nil, &status)
	require.True(t, status.Ready)
	require.Equal(t, f.nodeUUID, status.NodeUUID)
	for _, action := range []string{"cancel_stop", "commit_stop"} {
		var p workerStopPreview
		call("preview_stop", nil, &p)
		require.NotEmpty(t, p.Fingerprint)
		require.Empty(t, p.Blocked)
		var prepared struct {
			Prepared bool
			Ticket   string
		}
		call("prepare_stop", workerStopPreparePayload{OperationID: action, Fingerprint: p.Fingerprint}, &prepared)
		require.True(t, prepared.Prepared)
		require.NotEmpty(t, prepared.Ticket)
		var response map[string]bool
		call(action, workerStopActionPayload{OperationID: action, Ticket: prepared.Ticket}, &response)
		if action == "cancel_stop" {
			require.True(t, response["cancelled"])
			require.NoError(t, ctx.Err())
		} else {
			require.True(t, response["submitted"])
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
				t.Fatal("收到提交回执后 Worker 未退出")
			}
		}
	}
}
