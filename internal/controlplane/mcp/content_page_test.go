package mcp

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"strings"
	"testing"
)

func TestContentPageMasksBeforeSlicing(t *testing.T) {
	src := []byte("motd=测试世界\ntoken=demo\nother=unrelated\n")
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
	require.Equal(t, strings.Replace(string(src), "demo", mcpRedactedValue, 1), joined)
	masked := pageContent("one", "server.properties", src, "demo", "", 64)
	require.NotContains(t, firstText(masked), "demo")
	require.True(t, pageContent("one", "secret.key", src, "", "", 64).IsError)
	require.True(t, pageContent("one", "server.properties", []byte(strings.Repeat("a", 4<<20+1)), "", "", 64).IsError)
}

func TestFilePrivacyDoesNotDependOnPaging(t *testing.T) {
	for _, p := range []string{"secret.key", "sample/.env", "config/id_rsa", "config/private-key.txt"} {
		require.True(t, restrictedContentPath(p))
		require.True(t, buildReadTextResult(p, []byte("demo")).IsError)
		require.True(t, pageContent("reader", p, []byte("demo"), "", "", 4).IsError)
	}
	body := "example = 192.0.2.35"
	result := buildReadTextResult("demo.txt", []byte(body))
	require.False(t, result.IsError)
	require.NotContains(t, firstText(result), "192.0.2.35")
	require.NotContains(t, redactMCPFileVersionDiff(&service.FileVersionDiff{UnifiedDiff: body}).UnifiedDiff, "192.0.2.35")
}
