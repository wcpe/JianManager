package pluginconfig

import (
	"github.com/stretchr/testify/require"
	"os"
	"strings"
	"testing"
)

func examplePlan(t *testing.T, target string) Plan {
	t.Helper()
	d, err := Parse(demoFile, demoDeclaration)
	require.NoError(t, err)
	r, err := d.Render(target, "lobby")
	require.NoError(t, err)
	return r.Plan
}
func TestPatchPreservesUnmanaged(t *testing.T) {
	p := examplePlan(t, "alpha/red")
	raw := "# preface\r\nui:\r\n  enabled: true # keep this\r\n  title: 'local # title'\r\n  slots:\r\n    - 11\r\n    - 12\r\n  # local\r\n  untouched: 'preserve me'\r\nlimit: 20\r\nlegacy: true\r\nratio: 0.0\r\nconnection: {private: 'node only'}\r\n"
	state, err := Project(p, []byte(raw), os.LookupEnv)
	require.NoError(t, err)
	require.Equal(t, []string{"/legacy", "/limit", "/ui/enabled", "/ui/slots", "/ui/title"}, state.Changed)
	got := string(state.Next)
	require.Contains(t, got, "  enabled: false # keep this\r\n")
	require.Contains(t, got, "  # local\r\n  untouched: 'preserve me'\r\n")
	require.Contains(t, got, "connection: {private: 'node only'}\r\n")
	require.NotContains(t, got, "legacy:")
	same, err := Project(p, state.Next, os.LookupEnv)
	require.NoError(t, err)
	require.Empty(t, same.Changed)
	require.Equal(t, got, string(same.Next))
	require.NotEqual(t, state.Hash, same.Hash)
	changed, err := Project(p, []byte(strings.Replace(got, "node only", "updated credentials", 1)), os.LookupEnv)
	require.NoError(t, err)
	require.Empty(t, changed.Changed)
	require.Equal(t, same.Hash, changed.Hash)
}
func TestProjectFailClosed(t *testing.T) {
	p := examplePlan(t, "alpha/red")
	raw := "ui:\n  enabled: true\n  title: test\n  slots: [1, 2]\nlimit: 1\nratio: 0.0\n"
	for _, v := range []string{strings.Replace(raw, "limit: 1", "limit: '1'", 1), strings.Replace(raw, "limit: 1", "", 1), raw + "limit: 3\n", raw + "---\n", raw + "local: &alias 1\n", "ui: [item]\n", strings.Replace(raw, "  enabled: true", "  enabled: null", 1), strings.Replace(raw, "[1, 2]", "[{secret: local}]", 1)} {
		_, err := Project(p, []byte(v), os.LookupEnv)
		require.Error(t, err)
	}
	p.AllowCreate = []string{"/limit"}
	x, err := Project(p, []byte(strings.Replace(raw, "limit: 1\n", "", 1)), os.LookupEnv)
	require.NoError(t, err)
	require.Contains(t, string(x.Next), "limit: 0\n")
	p.RequiredRefs = map[string]string{"/api-key": "${JM_GITOPS_VALUE_DEMO}"}
	_, err = Project(p, []byte(raw), os.LookupEnv)
	require.Error(t, err)
	local := []byte(raw + "api-key: 'node only'\n")
	_, err = Project(p, local, func(string) (string, bool) { return "no", true })
	require.Error(t, err)
	x, err = Project(p, local, func(name string) (string, bool) { return "node only", name == "JM_GITOPS_VALUE_DEMO" })
	require.NoError(t, err)
	require.Contains(t, string(x.Next), "api-key: 'node only'")
}
func TestWholeFileAndRollback(t *testing.T) {
	d, err := Parse(demoFile, `apiVersion: jianmanager.io/v1alpha1
kind: PluginConfig
targets: [alpha/red]
mode: file
global:
  values: {ui: {enabled: true, colors: [red, blue]}, limit: 4}
`)
	require.NoError(t, err)
	r, err := d.Render("alpha/red", "arena")
	require.NoError(t, err)
	raw := []byte("ui: {enabled: false}\nlimit: 2\n")
	state, err := Project(r.Plan, raw, os.LookupEnv)
	require.NoError(t, err)
	require.Len(t, state.Changed, 3)
	same, err := Project(r.Plan, state.Next, os.LookupEnv)
	require.NoError(t, err)
	require.Equal(t, Digest(r.Body), same.Hash)
	for _, extra := range []string{"local: 3", "db: private", "token: private", "ui: duplicated"} {
		_, err = Project(r.Plan, append(raw, []byte(extra)...), os.LookupEnv)
		require.Error(t, err)
	}
}

func TestUnownedNumericMapping(t *testing.T) {
	p := examplePlan(t, "alpha/red")
	live := "ui:\n  enabled: true\n  title: test\n  slots: [1, 2]\nlimit: 1\nratio: 0.0\nlevels:\n  1: 'keep this'\n  2: true\n"
	out, err := Project(p, []byte(live), os.LookupEnv)
	require.NoError(t, err)
	require.True(t, strings.HasSuffix(string(out.Next), "levels:\n  1: 'keep this'\n  2: true\n"))
	p.Values["/levels/1"] = "overwrite"
	_, err = Project(p, []byte(live), os.LookupEnv)
	require.Error(t, err, "a numeric YAML key must not be coerced to a string pointer")
}
