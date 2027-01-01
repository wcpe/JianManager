package mcp

import (
	"github.com/stretchr/testify/require"
	"os"
	"strings"
	"testing"
)

func TestEveryOperationNamesAnIndexedPage(t *testing.T) {
	doc, e := os.ReadFile("../../../docs/wiki/pages.md")
	require.NoError(t, e)
	tools := RegisteredTools()
	require.Len(t, operationPages, len(tools))
	for _, d := range tools {
		page := operationPages[d.Name]
		require.True(t, strings.HasPrefix(page, "/") && !strings.HasPrefix(page, "//"), d.Name)
		require.Contains(t, string(doc), "`"+page+"`", d.Name)
	}
}
