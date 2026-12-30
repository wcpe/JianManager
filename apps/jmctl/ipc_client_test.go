//go:build windows || linux

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/localipc"
)

func TestCallComponentIPC(t *testing.T) {
	root := filepath.Join(t.TempDir(), strings.Repeat("a", 58))
	for _, target := range []componentTarget{
		{Root: root, Role: "control-plane"},
		{Root: root, Role: "worker", Worker: "local-worker"},
	} {
		t.Run(target.Role, func(t *testing.T) {
			dataRoot := componentDataRoot(target)
			server, _, err := localipc.Start(t.Context(), dataRoot, dataRoot, localipc.Role(target.Role), target.Worker, 42, func(_ context.Context, req localipc.Request) (any, error) {
				return req.Handshake, nil
			})
			require.NoError(t, err)
			defer server.Close()
			var out localipc.Handshake
			generation, err := callComponentIPC(t.Context(), target, os.Getpid(), 0, "status", nil, &out)
			require.NoError(t, err)
			require.Equal(t, uint64(42), generation)
			require.Equal(t, target.Worker, out.NodeID)
			require.Equal(t, localipc.PermissionRead, out.Permission)
			require.Equal(t, generation, out.Generation)
			if target.Role == "control-plane" {
				_, err = callComponentIPC(t.Context(), target, os.Getpid(), generation, "prepare_stop", nil, nil)
				require.True(t, localipc.IsCode(err, localipc.ErrorInvalidRequest))
				return
			}
			_, err = callComponentIPC(t.Context(), target, os.Getpid(), generation, "preview_stop", nil, &out)
			require.NoError(t, err)
			require.Equal(t, localipc.PermissionRead, out.Permission)
			_, err = callComponentIPC(t.Context(), target, os.Getpid(), generation, "prepare_stop", nil, &out)
			require.NoError(t, err)
			require.Equal(t, localipc.PermissionControl, out.Permission)
		})
	}
}
