package bot

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type releaseReply func(*http.Request) (*http.Response, error)

func (f releaseReply) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func runtimeHTTP(t *testing.T, tag, body string, digest string, size int, observe func()) *http.Client {
	t.Helper()
	return &http.Client{Transport: releaseReply(func(req *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodGet, req.Method)
		var text string
		switch req.URL.String() {
		case releasesAPI:
			text = fmt.Sprintf(`{"tag_name":%q,"assets":[{"name":%q,"size":%d,"digest":"sha256:%s","browser_download_url":"https://invalid.example.com/file"}]}`, tag, runtimeAssetName(), size, digest)
		case "https://github.com/wcpe/mcbot/releases/download/" + tag + "/" + runtimeAssetName():
			if observe != nil {
				observe()
			}
			text = body
		default:
			t.Fatalf("意外的发布地址 %s", req.URL.Redacted())
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(text)), Header: make(http.Header)}, nil
	})}
}

func TestRuntimeUpdateValidation(t *testing.T) {
	old := "old image"
	next := "new image"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(next)))
	for _, name := range []string{"check", "busy", "changed", "bad digest", "oversized", "short read", "incomplete tag", "wrong build", "swapped", "rollback", "apply", "older"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "mcbot")
			require.NoError(t, os.WriteFile(path, []byte(old), 0750))
			tag := "v1.10.0"
			length := len(next)
			payload := next
			switch name {
			case "bad digest":
				payload = "bad image"
			case "oversized":
				payload += "!"
			case "short read":
				length++
			case "incomplete tag":
				tag = "v1.10.0-rc1"
			case "older":
				tag = "v1.8.5"
			}
			req := RuntimeRequest{Update: name != "check", Version: tag, SHA256: digest}
			if name == "changed" {
				req.SHA256 = strings.Repeat("b", 64)
			}
			stops, starts, downloads := 0, 0, 0
			r := runtimeInstaller{path: path, busy: func() bool { return name == "busy" },
				client: runtimeHTTP(t, tag, payload, digest, length, func() {
					downloads++
					if name == "swapped" {
						require.NoError(t, os.WriteFile(path, []byte("external image"), 0750))
					}
				}),
				inspect: func(file string) (string, error) {
					if file == path || name == "wrong build" {
						return "v1.9.9", nil
					}
					return tag, nil
				},
				switchImage: func(ctx context.Context, fn func(func(), func() error) error) error {
					return fn(func() { stops++ }, func() error {
						starts++
						image, err := os.ReadFile(path)
						require.NoError(t, err)
						if starts == 1 {
							require.Equal(t, next, string(image))
							if name == "rollback" {
								return errors.New("handshake")
							}
						} else {
							require.Equal(t, old, string(image))
						}
						return nil
					})
				},
			}
			result, err := r.manage(t.Context(), req)
			expected := old
			switch name {
			case "check":
				require.NoError(t, err)
				require.True(t, result.UpdateAvailable)
				require.Zero(t, downloads)
			case "apply":
				require.NoError(t, err)
				require.True(t, result.Updated)
				require.False(t, result.UpdateAvailable)
				require.Equal(t, tag, result.CurrentVersion)
				expected = next
				data, err := os.ReadFile(path + ".previous")
				require.NoError(t, err)
				require.Equal(t, old, string(data))
				require.Equal(t, 1, starts)
			case "rollback":
				require.ErrorContains(t, err, "已回滚")
				require.Equal(t, 2, starts)
				require.Equal(t, 2, stops)
			default:
				require.Error(t, err)
				require.False(t, result.Updated)
				require.Zero(t, stops)
				if name == "swapped" {
					expected = "external image"
				}
				if name == "busy" || name == "changed" || name == "older" {
					require.Zero(t, downloads)
				}
			}
			data, e := os.ReadFile(path)
			require.NoError(t, e)
			require.Equal(t, expected, string(data))
			tmp, e := filepath.Glob(filepath.Join(dir, ".mcbot-*"))
			require.NoError(t, e)
			require.Empty(t, tmp)
		})
	}
}

func TestRuntimeGateRechecksLiveState(t *testing.T) {
	s := NewShardedManager(ShardedManagerConfig{Shards: 2, NewShard: func(i, n int) *Manager { return NewManager(ManagerConfig{ShardIndex: i}) }})
	defer s.Stop()
	apply := func(func(), func() error) error { t.Fatal("不应进入切换"); return nil }
	s.runtimeGate.RLock()
	err := s.switchRuntime(t.Context(), apply)
	s.runtimeGate.RUnlock()
	require.ErrorIs(t, err, ErrRuntimeBusy)
	sh := s.shards[1]
	sh.capacity.ActiveBots = 1
	require.ErrorIs(t, s.switchRuntime(t.Context(), apply), ErrRuntimeBusy)
	sh.capacity.ActiveBots = 0
	sh.capacity.ConnectingBots = 1
	require.ErrorIs(t, s.switchRuntime(t.Context(), apply), ErrRuntimeBusy)
	sh.capacity.ConnectingBots = 0
	sh.desired["planned"] = &desiredAssignment{DesiredState: "running"}
	require.ErrorIs(t, s.switchRuntime(t.Context(), apply), ErrRuntimeBusy)
}

func TestRuntimeRejectsUntrustedMetadata(t *testing.T) {
	for _, body := range []string{`{"tag_name":"v1.1.0","prerelease":true}`, `{"tag_name":"v1.1.0","draft":true}`, `{"tag_name":"v1.1.0","assets":[]}`, `{"tag_name":"v1.1.0","assets":[{"name":"wrong","size":1}]}`, `{"tag_name":"v1.1.0/extra"}`, strings.Repeat("x", releaseLimit+1)} {
		client := &http.Client{Transport: releaseReply(func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		_, _, err := latestRuntime(t.Context(), client)
		require.Error(t, err)
	}
	require.False(t, newerRuntime("v1.10.0", "v1.10.0"))
	require.True(t, newerRuntime("v2.0.0", "v1.10.9"))
	require.False(t, newerRuntime("v3.1.2", "local"))
}
