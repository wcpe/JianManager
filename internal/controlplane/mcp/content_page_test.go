package mcp

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
)

func TestContentPageMasksBeforeSlicing(t *testing.T) {
	src := []byte("motd=测试世界\ntoken=fixture-value\nother=unrelated\n")
	var joined, cursor, rev string
	for range 32 {
		out := pageContent("one", "server.properties", src, "", cursor, 7)
		require.False(t, out.IsError)
		var v contentPage
		require.NoError(t, json.Unmarshal([]byte(firstText(out)), &v))
		require.True(t, v.Redacted)
		if rev != "" {
			require.Equal(t, rev, v.Revision)
		}
		rev = v.Revision
		joined += v.Content
		if v.Complete {
			require.Empty(t, v.Next)
			break
		}
		cursor = v.Next
		require.True(t, pageContent("two", "server.properties", src, "", cursor, 7).IsError)
		require.True(t, pageContent("one", "server.properties", append(src, '!'), "", cursor, 7).IsError)
		require.True(t, pageContent("one", "server.properties", src, "token", cursor, 7).IsError)
	}
	require.Equal(t, "motd=测试世界\ntoken="+mcpRedactedValue+"\nother=unrelated\n", joined)
	masked := pageContent("one", "server.properties", src, "fixture-value", "", 64)
	require.NotContains(t, firstText(masked), "fixture")
	require.True(t, pageContent("one", "secret.key", src, "", "", 64).IsError)
	require.True(t, pageContent("one", "server.properties", []byte(strings.Repeat("a", 4<<20+1)), "", "", 64).IsError)
}
