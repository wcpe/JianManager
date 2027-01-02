package gitops

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/platform/managedsvc"
)

type fixtureSeal struct{ a cipher.AEAD }

func (f fixtureSeal) Encrypt(s string) (string, error) {
	return base64.StdEncoding.EncodeToString(f.a.Seal(nil, nil, []byte(s), nil)), nil
}
func (f fixtureSeal) Decrypt(s string) (string, error) {
	b, e := base64.StdEncoding.DecodeString(s)
	if e != nil {
		return "", e
	}
	raw, e := f.a.Open(nil, nil, b, nil)
	return string(raw), e
}

func TestPullRoundTripAndFailedReplacement(t *testing.T) {
	dir := privateMirrorFixture(t)
	cmd := exec.Command("git", "init", "-q", "--bare", "-b", "main", filepath.Join(dir, "repo.git"))
	require.NoError(t, cmd.Run())
	s, e := NewConfigured(testDB(t), func() *http.Client { panic("unexpected transport") }, filepath.Join(dir, "repo.git"), "sample/config")
	require.NoError(t, e)
	defer s.Close()
	key := make([]byte, 32)
	_, e = rand.Read(key)
	require.NoError(t, e)
	block, e := aes.NewCipher(key)
	require.NoError(t, e)
	a, e := cipher.NewGCMWithRandomNonce(block)
	require.NoError(t, e)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	blocked := false
	p, e := s.NewMirrorPull(ctx, dir, fixtureSeal{a}, func() bool { return blocked })
	require.NoError(t, e)
	require.False(t, p.Status().Enabled)
	token := base64.RawURLEncoding.EncodeToString(key)
	n := 0
	p.fetch = func(_ context.Context, cred string) (string, error) {
		n++
		if cred != token {
			return "", errPull
		}
		return strings.Repeat("a", 40), nil
	}
	require.NoError(t, p.Apply(ctx, 0, "connect", token))
	require.True(t, p.Status().Enabled)
	require.Equal(t, uint64(1), p.Status().Revision)
	raw, e := os.ReadFile(p.path)
	require.NoError(t, e)
	require.NotContains(t, string(raw), token)
	info, e := os.Stat(p.path)
	require.NoError(t, e)
	require.True(t, managedsvc.PrivateInput(p.path, info))
	public, _ := json.Marshal(p.Status())
	require.NotContains(t, string(public), token)
	require.ErrorIs(t, p.Apply(ctx, 0, "remove", ""), ErrRevisionConflict)
	require.Error(t, p.Apply(ctx, 1, "connect", token+"bad"))
	require.NoError(t, p.Apply(ctx, 1, "refresh", ""))
	blocked = true
	require.ErrorIs(t, p.Apply(ctx, 1, "refresh", ""), ErrForbidden)
	require.Equal(t, 3, n)
	blocked = false
	reloaded, e := s.NewMirrorPull(ctx, dir, fixtureSeal{a}, func() bool { return false })
	require.NoError(t, e)
	reloaded.fetch = p.fetch
	require.NoError(t, reloaded.Apply(ctx, 1, "refresh", ""))
	require.Equal(t, 4, n)
	require.NoError(t, reloaded.Apply(ctx, 1, "remove", ""))
	require.False(t, reloaded.Status().Enabled)
	raw, e = os.ReadFile(p.path)
	require.NoError(t, e)
	require.NotContains(t, string(raw), p.state.Ciphertext)
	require.Error(t, reloaded.Apply(ctx, 2, "refresh", ""))
}

func TestPullOnlyFastForwardsProduction(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		c := exec.Command("git", args...)
		c.Dir = dir
		c.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}
		b, e := c.Output()
		require.NoError(t, e)
		return strings.TrimSpace(string(b))
	}
	git("init", "-q", "-b", "main")
	commit := func(name string) string {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("local sample"), 0600))
		git("add", "--", name)
		git("-c", "user.name=fixture", "-c", "user.email=fixture@example.test", "commit", "-qm", "fixture")
		return git("rev-parse", "HEAD")
	}
	initial := commit("README.md")
	git("clone", "--bare", "--no-local", ".", "mirror.git")
	target := filepath.Join(dir, "mirror.git")
	m, e := openMirror(target, "sample/config")
	require.NoError(t, e)
	stage := func(ref string) { git("push", "-q", "--force", target, ref+":refs/remotes/incoming/main") }
	second := commit("environments/prod/base/example.yml")
	stage(second)
	updated, e := m.advance(t.Context(), initial)
	require.NoError(t, e)
	require.Equal(t, second, updated)
	stage(initial)
	_, e = m.advance(t.Context(), second)
	require.Error(t, e)
	stage(commit("environments/test/blocked.yml"))
	_, e = m.advance(t.Context(), second)
	require.Error(t, e)
	require.Equal(t, second, git("--git-dir="+target, "rev-parse", "main"))
}
