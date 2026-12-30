package main

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/localipc"
	"github.com/wcpe/JianManager/internal/worker/process"
)

func TestWorkerLocalManagementRejectsCallerEvidence(t *testing.T) {
	h := newWorkerLocalManagementHandler(process.NewManager(t.TempDir()), 7)
	req, err := localipc.NewRequest(localipc.Identity{Generation: 7}, localipc.PermissionControl, "prepare_stop", map[string]any{
		"operationId": "op-1", "evidence": map[string]any{"loadKnown": true, "loadFresh": true},
	})
	require.NoError(t, err)
	_, err = h.Handle(t.Context(), req)
	require.True(t, localipc.IsCode(err, localipc.ErrorInvalidRequest), "调用方不能代替 Worker 提供空载证明")
}
