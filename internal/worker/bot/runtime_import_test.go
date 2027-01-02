package bot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestApprovedRuntimeRequiresIndependentAuthorization(t *testing.T) {
	digest := strings.Repeat("a", 64)
	for _, approved := range []string{"", strings.Repeat("b", 64)} {
		m := &ShardedManager{approvedSHA256: approved}
		_, err := m.InstallApprovedRuntime(t.Context(), "v1.0.0", digest, 1, nil)
		require.ErrorIs(t, err, ErrRuntimeUnapproved)
	}
	m := &ShardedManager{approvedSHA256: digest}
	m.runtimeUpdate.Lock()
	_, err := m.InstallApprovedRuntime(t.Context(), "v1.0.0", digest, 1, nil)
	m.runtimeUpdate.Unlock()
	require.ErrorIs(t, err, ErrRuntimeBusy)
}

func TestApprovedRuntimeInstall(t *testing.T) {
	for _, name := range []string{"ok", "rollback", "idempotent", "cancel", "tamper", "short", "long", "wrong version", "wrong platform", "original changed", "staged changed"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "engine")
			const version = "v1.0.2"
			data := []byte("new")
			digest := fmt.Sprintf("%x", sha256.Sum256(data))
			initial := "old"
			if name == "idempotent" {
				initial = string(data)
			}
			require.NoError(t, os.WriteFile(path, []byte(initial), 0700))
			require.NoError(t, os.WriteFile(path+".previous", []byte("previous"), 0700))
			starts, stops := 0, 0
			r := runtimeInstaller{path: path,
				inspect: func(staged string) (runtimeBuild, error) {
					switch name {
					case "wrong platform":
						return runtimeBuild{}, errors.New("platform")
					case "wrong version":
						return runtimeBuild{version: "v1.0.3"}, nil
					case "original changed":
						require.NoError(t, os.WriteFile(path, []byte("other"), 0700))
					case "staged changed":
						require.NoError(t, os.WriteFile(staged, []byte("other"), 0700))
					}
					return runtimeBuild{version: version}, nil
				},
				switchImage: func(ctx context.Context, apply func(func(), func() error) error) error {
					return apply(func() { stops++ }, func() error {
						starts++
						if starts == 1 && name == "rollback" {
							return errors.New("not ready")
						}
						return nil
					})
				},
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			in := data
			switch name {
			case "short":
				in = in[:1]
			case "long":
				in = append(in, 'x')
			case "tamper":
				in = []byte("bad")
			case "cancel":
				cancel()
			}
			changed, err := r.installApproved(ctx, version, digest, int64(len(data)), bytes.NewReader(in))
			require.Equal(t, name == "ok", changed)
			want := initial
			switch name {
			case "ok":
				require.NoError(t, err)
				require.Equal(t, 1, starts)
				require.Equal(t, 1, stops)
				want = string(data)
				b, err := os.ReadFile(path + ".previous")
				require.NoError(t, err)
				require.Equal(t, initial, string(b))
			case "idempotent":
				require.NoError(t, err)
				require.Zero(t, starts)
				require.Zero(t, stops)
				b, err := os.ReadFile(path + ".previous")
				require.NoError(t, err)
				require.Equal(t, "previous", string(b))
			case "rollback":
				require.Error(t, err)
				require.Equal(t, 2, starts)
				require.Equal(t, 2, stops)
			default:
				require.Error(t, err)
				require.Zero(t, starts)
				require.Zero(t, stops)
				if name == "original changed" {
					want = "other"
				}
			}
			b, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, want, string(b))
			files, err := filepath.Glob(filepath.Join(dir, ".mcbot-*"))
			require.NoError(t, err)
			require.Empty(t, files)
		})
	}
}

func TestRuntimeCustomBuildRequiresExplicitApproval(t *testing.T) {
	revision := strings.Repeat("a", 40)
	for _, version := range []string{"v1.2.3+dirty", "v1.2.4-0.20260102121212-aaaaaaaaaaaa+dirty"} {
		require.True(t, acceptedRuntimeBuild(version, revision, "true", true))
		require.False(t, acceptedRuntimeBuild(version, revision, "true", false))
		require.False(t, acceptedRuntimeBuild(version, revision, "false", true))
		require.False(t, acceptedRuntimeBuild(version, "", "true", true))
	}
	require.False(t, acceptedRuntimeBuild("v1.2.4-0.20260102121212-bbbbbbbbbbbb+dirty", revision, "true", true))
}
