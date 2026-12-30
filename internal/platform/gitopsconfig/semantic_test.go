package gitopsconfig

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSemanticDigestEquivalence(t *testing.T) {
	for _, tt := range []struct{ path, source, actual string }{
		{Properties, "# timestamp\nmotd=x\nserver-port=1\n", "! generated\r\nserver-port: 1\r\nmotd=x\r\n"},
		{"config/paper.yml", "a: 1\nb: [true, hello]", "b: [true, 'hello']\n# comment\na: 1"},
		{"config/paper-global.yml", "proxies: {velocity: {enabled: false}}", "proxies:\n  velocity:\n    secret: ''\n    enabled: false"},
		{Velocity, "n=1\n[servers]\ntry=['a','b']", "n = 1 # text\nservers.try = [\"a\",\"b\"]"},
	} {
		first := SemanticDigest(tt.path, tt.source)
		require.Len(t, first, 64, tt.path)
		require.Equal(t, first, SemanticDigest(tt.path, tt.actual), tt.path)
	}
}
func TestSemanticDigestRetainsMeaning(t *testing.T) {
	for _, tt := range []struct{ path, before, after string }{
		{Properties, "motd=a ", "motd=a"}, {Properties, "motd=x", "motd=y"}, {Properties, "a=1\nb=2", "a=1"},
		{"config/paper.yml", "x: 1", "x: '1'"}, {"config/paper.yml", "x: false", "x: 'false'"}, {"config/paper.yml", "a: [1,2]", "a: [2,1]"},
		{"config/paper.yml", "x: on", "x: 'on'"}, {"config/paper.yml", "x: null", "x: ''"},
		{"config/paper-global.yml", "proxies: {velocity: {enabled: true}}", "proxies: {velocity: {enabled: true, secret: ''}}"},
		{"config/other.yml", "proxies: {velocity: {enabled: false}}", "proxies: {velocity: {enabled: false, secret: ''}}"},
		{Velocity, "x=1", "x=1.0"}, {Velocity, "a=[1,2]", "a=[2,1]"},
	} {
		left, right := SemanticDigest(tt.path, tt.before), SemanticDigest(tt.path, tt.after)
		require.NotEmpty(t, left, tt.path)
		require.NotEmpty(t, right, tt.path)
		require.NotEqual(t, left, right, tt.path)
	}
}
func TestSemanticDigestAmbiguousInputDoesNotEquate(t *testing.T) {
	for path, inputs := range map[string][]string{
		Properties:         {"a=2\na=3", "a=foo\\\nbar=1", "key without separator", "key\\=foo=1", "x=\xff"},
		"config/paper.yml": {"a: 1\na: 1", "a: &A hello\nb: *A", "a: 1\n---\nb: 2", "a: [", "a: !unknown 2", "a: " + strings.Repeat("[", 80) + "1" + strings.Repeat("]", 80), "password: " + strings.Repeat("x", 10)},
		"config/a.json":    {`{"a":1}`}, Velocity: {"x=1\nx=1", "x=["}, "../outside.yml": {"a: 1"},
	} {
		for _, v := range inputs {
			require.Empty(t, SemanticDigest(path, v), path)
		}
	}
}
