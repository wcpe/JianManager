package gitops

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestReadOnlyMirrorUsesRealObjectsWithoutNetwork(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		c := exec.Command("git", args...)
		c.Dir = dir
		c.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "PATH=" + os.Getenv("PATH")}
		out, err := c.CombinedOutput()
		require.NoError(t, err)
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("config", "core.autocrlf", "false")
	name := "sample/units/example.yml"
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "sample", "units"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("value: 12\n"), 0600))
	git("add", "--", name)
	git("-c", "user.name=fixture", "-c", "user.email=fixture"+"@"+"example.test", "commit", "-qm", "fixture")
	git("clone", "--bare", "--no-local", ".", "mirror.git")
	m, e := openMirror(filepath.Join(dir, "mirror.git"), "qa/config")
	require.NoError(t, e)
	binding := model.GitOpsBinding{Owner: "qa", Repo: "config", Branch: "main", Enabled: true, PollSeconds: 90}
	got, protected, e := m.head(t.Context(), binding)
	require.NoError(t, e)
	require.True(t, *protected)
	require.Equal(t, git("rev-parse", "HEAD"), got.commit)
	binding.Branch = "other"
	_, _, e = m.head(t.Context(), binding)
	require.ErrorIs(t, e, ErrForbidden)
	binding.Branch = "main"
	s, e := NewConfigured(testDB(t), func() *http.Client { panic("unexpected network access") }, m.dir, m.repo)
	require.NoError(t, e)
	defer s.Close()
	_, e = s.Save(t.Context(), binding)
	require.NoError(t, e)
	src := assertState(t, s, "ready")
	files, e := s.ReadImportFiles(t.Context(), *src, func(k string) bool { return k == name })
	require.NoError(t, e)
	require.Equal(t, "value: 12\n", files[name])
	_, e = s.github.request(context.Background(), "qa", "config", "", "POST", "/git/trees", nil, nil)
	require.ErrorIs(t, e, ErrForbidden)
	binding.TokenEnv = "JM_GITOPS_TOKEN_UNUSED"
	_, e = s.Save(t.Context(), binding)
	require.ErrorIs(t, e, ErrForbidden)
}
