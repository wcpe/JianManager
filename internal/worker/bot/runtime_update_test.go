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
	for _, name := range []string{"check", "busy", "changed", "bad digest", "oversized", "short read", "incomplete tag", "wrong build", "candidate changed", "swapped", "rollback", "apply", "older"} {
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
				inspect: func(file string) (runtimeBuild, error) {
					if file != path && name == "candidate changed" {
						require.NoError(t, os.WriteFile(file, []byte("changed"), 0600))
					}
					if file == path || name == "wrong build" {
						return runtimeBuild{version: "v1.9.9"}, nil
					}
					return runtimeBuild{version: tag}, nil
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

func TestRuntimeInstalledPseudoVersion(t *testing.T) {
	const current = "v1.2.4-0.20260102121212-abcdef123456"
	revision := "abcdef123456" + strings.Repeat("a", 28)
	require.True(t, validRuntimeVersion(current, revision, "false"))
	require.True(t, validRuntimeVersion("v1.2.3", "", ""))
	require.False(t, validRuntimeVersion(current, revision, "true"))
	require.False(t, validRuntimeVersion(current, revision, ""))
	require.False(t, validRuntimeVersion(current, strings.Repeat("a", 40), "false"))
	require.False(t, validRuntimeVersion(current, revision[:12], "false"))
	require.False(t, validRuntimeVersion("v1.2.3", revision, "true"))
	for _, v := range []string{current + "+dirty", "v1.2.3+dirty", "v1.2.4-rc.1", "v1.2.4-0.20261302121212-abcdef123456", "v01.2.4-0.20260102121212-abcdef123456"} {
		require.False(t, validRuntimeVersion(v, revision, "false"), v)
		require.False(t, newerRuntime("v2.0.0", v), v)
	}
	require.True(t, newerRuntime("v1.2.4", current))
	require.True(t, newerRuntime("v1.3.0", current))
	require.False(t, newerRuntime("v1.2.3", current))
	require.False(t, newerRuntime(current, "v1.2.3"))
}

func TestRuntimeCommitProtection(t *testing.T) {
	revision := strings.Repeat("a", 40)
	artifact := strings.Repeat("b", 40)
	const tag = "v1.5.0"
	const current = "v1.2.4-0.20260102121212-aaaaaaaaaaaa"
	for _, tc := range []struct {
		name, tagStatus, assetStatus string
		wantUpdate, wantSwitch       bool
	}{
		{"newer tag missing current revision", "behind", "", false, false},
		{"diverged", "diverged", "", false, false},
		{"unrecognized", "unknown", "", false, false},
		{"malformed", "invalid", "", false, false},
		{"tag and asset disagree", "ahead", "behind", true, false},
		{"no asset revision", "ahead", "", true, false},
		{"descendant", "ahead", "ahead", true, true},
		{"same revision", "identical", "identical", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "mcbot")
			require.NoError(t, os.WriteFile(path, []byte("old"), 0750))
			data := "candidate"
			digest := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
			downloaded, switched := 0, false
			client := runtimeHTTP(t, tag, data, digest, len(data), func() { downloaded++ })
			transport := client.Transport
			client.Transport = releaseReply(func(req *http.Request) (*http.Response, error) {
				if !strings.Contains(req.URL.Path, "/compare/") {
					return transport.RoundTrip(req)
				}
				status := tc.tagStatus
				ref := tag
				if strings.HasSuffix(req.URL.Path, artifact) {
					ref = artifact
					status = tc.assetStatus
				}
				require.Equal(t, "https://api.github.com/repos/wcpe/mcbot/compare/"+revision+"..."+ref+"?per_page=1", req.URL.String())
				body := fmt.Sprintf(`{"status":%q,"base_commit":{"sha":%q},"merge_base_commit":{"sha":%q}}`, status, revision, revision)
				if status == "invalid" {
					body = "{"
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			r := runtimeInstaller{path: path, client: client, busy: func() bool { return false }, inspect: func(f string) (runtimeBuild, error) {
				if f == path {
					return runtimeBuild{version: current, revision: revision}, nil
				}
				rev := artifact
				if tc.assetStatus == "" {
					rev = ""
				}
				if tc.assetStatus == "identical" {
					rev = revision
				}
				return runtimeBuild{version: tag, revision: rev}, nil
			}, switchImage: func(ctx context.Context, apply func(func(), func() error) error) error {
				switched = true
				return apply(func() {}, func() error { return nil })
			}}
			info, err := r.manage(t.Context(), RuntimeRequest{})
			if tc.tagStatus == "unknown" || tc.tagStatus == "invalid" {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.wantUpdate, info.UpdateAvailable)
			require.Zero(t, downloaded)
			_, err = r.manage(t.Context(), RuntimeRequest{Update: true, Version: tag, SHA256: digest})
			require.Equal(t, tc.wantSwitch, switched)
			if tc.wantSwitch {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				b, err := os.ReadFile(path)
				require.NoError(t, err)
				require.Equal(t, "old", string(b))
			}
			if !tc.wantUpdate {
				require.Zero(t, downloaded)
			}
		})
	}
}
