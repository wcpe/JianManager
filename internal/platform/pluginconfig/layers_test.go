package pluginconfig

import (
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
)

const demoFile = "plugins/Example/settings/config.yml"
const demoDeclaration = `apiVersion: jianmanager.io/v1alpha1
kind: PluginConfig
targets: [alpha/red, alpha/blue, beta/green]
mode: fields
fields: [/ui/enabled, /ui/title, /ui/slots, /limit, /legacy, /ratio]
global:
  values:
    ui: {enabled: true, title: "base", slots: [1, 2]}
    limit: 20
    ratio: 0.0
    legacy: true
environments:
  alpha:
    values: {limit: 0, ui: {enabled: false, title: "shared"}}
types:
  lobby:
    values: {ui: {title: "lobby", slots: [3]}}
instances:
  alpha/red:
    values: {ui: {title: "", slots: []}}
    remove: [/legacy]
`

func TestLayers(t *testing.T) {
	d, err := Parse(demoFile, demoDeclaration)
	require.NoError(t, err)
	for _, tt := range []struct {
		target, typ, title, layer string
		count                     int
		enabled                   bool
	}{
		{"alpha/red", "lobby", "", "instance", 0, false},
		{"alpha/blue", "lobby", "lobby", "type", 1, false},
		{"beta/green", "arena", "base", "global", 2, true},
		{"alpha/blue", "arena", "shared", "environment", 2, false},
	} {
		r, err := d.Render(tt.target, tt.typ)
		require.NoError(t, err)
		require.Equal(t, tt.title, r.Plan.Values["/ui/title"])
		require.Equal(t, tt.enabled, r.Plan.Values["/ui/enabled"])
		require.Len(t, r.Plan.Values["/ui/slots"], tt.count)
		require.Equal(t, tt.layer, r.Origins["/ui/title"])
		if tt.target == "alpha/red" {
			require.Equal(t, []string{"/legacy"}, r.Plan.Remove)
			require.Equal(t, "instance", r.Origins["/legacy"])
			require.NotContains(t, r.Plan.Values, "/legacy")
			require.Contains(t, string(r.Body), `"/limit":0`)
		}
		require.Contains(t, string(r.Body), `"/ratio":0.0`)
		plan, err := Decode(demoFile, r.Body)
		require.NoError(t, err)
		require.Equal(t, r.Plan, plan)
		again, err := d.Render(tt.target, tt.typ)
		require.NoError(t, err)
		require.Equal(t, r.Body, again.Body)
	}
	_, err = d.Render("other/red", "lobby")
	require.Error(t, err)
}
func TestReservedPluginPaths(t *testing.T) {
	for _, file := range []string{"topology.yml", "region.yaml", "entities.yml", "poi.yml", "advancements.yml", "ssh-settings.yml"} {
		path := "plugins/Example/" + file
		require.False(t, ValidPath(path), path)
		require.Empty(t, TargetPath("plugin-config/Example/"+file))
	}
}
func TestBoundaries(t *testing.T) {
	for _, p := range []string{"plugins/Example/config.yaml", demoFile, "plugins/X/关卡/第一关.yml"} {
		require.True(t, ValidPath(p), p)
		require.Equal(t, p, TargetPath(RepoPath(p)))
	}
	for _, p := range []string{"plugins/Example/private.key", "plugins/x/../config.yml", "plugins/x/.cache/config.yml", "plugins/x/cache.yml", "plugins/x/identity.yml", "plugins/x/users/one.yml", "plugins/Example/logs/latest.yml", "plugins/Example/plugin.yml", "plugins/Example/players.yml", "plugins/Example/userdata/abc.yml", "plugins/Example/c.yml/../../w.yml", "plugins/Example/playerdata/x.yml", "plugins/Example/data/x.yml", "plugins/Example/world/level.yml", "plugins/Example/queue.yml", "plugins/x/config.json", "plugins/X/backup/1.yml", "plugins/x/scripts/run.yml", "plugins/X/a\\b.yaml", "plugins/A/.x.yml", "plugins/A/x*.yml"} {
		require.False(t, ValidPath(p), p)
	}
	for _, repl := range [][2]string{
		{"20", "null"}, {"20", "&x 5"}, {"20", "!bad 5"}, {"20", "1\n    limit: 2"}, {"20", "0x10"}, {"20", "yes"}, {"20", "[null]"}, {"20", "{enabled: 2}"}, {"limit: 0", "limit: 'wrong'"}, {"title: \"lobby\"", "title: [3]"}, {"[3]", "[4], color: 1"}, {"[3]", "[{api-key: bad}]"}, {"[3]", "[\"jdbc:mysql://local/\"]"}, {"20", "\"replace-${UNSAFE}\""}, {"alpha/red, alpha/blue", "alpha/red, alpha/red"}, {"[alpha/red", "[alpha/../red"}, {"alpha/red:\n", "alpha/missing:\n"}, {"remove: [/legacy]", "remove: [/absent]"}, {"remove: [/legacy]", "remove: [/ui/title]"}, {"kind:", "other: 1\nkind:"}, {"mode: fields", "mode: file"}, {"fields: [", "fields: [/server/id, "}, {"kind:", "kind: PluginConfig\nkind:"},
	} {
		_, err := Parse(demoFile, strings.Replace(demoDeclaration, repl[0], repl[1], 1))
		if err == nil {
			d, _ := Parse(demoFile, strings.Replace(demoDeclaration, repl[0], repl[1], 1))
			_, err = d.Render("alpha/red", "lobby")
		}
		require.Error(t, err, "invalid input %s", repl[0])
	}
	for _, p := range []string{"server-id", "server", "zoneId", "zone-id", "data-group", "datasource", "apiKey", "redis", "node-role", "connection", "password", "authorization", "messaging", "coordination", "proxy-return", "allincore-ui-switch-allowed-servers", "database", "serverUUID", "auth_token", "webhook", "command", "script"} {
		_, err := Parse(demoFile, strings.ReplaceAll(demoDeclaration, "limit", p))
		require.Error(t, err, p)
	}
}
