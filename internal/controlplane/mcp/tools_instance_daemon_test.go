package mcp

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInstanceUpdateDaemonMemorySchema(t *testing.T) {
	for _, tool := range RegisteredTools() {
		if tool.Name != "instance_update_config" {
			continue
		}
		props := tool.InputSchema["properties"].(map[string]any)
		field := props["daemonMemoryMb"].(map[string]any)
		require.Equal(t, "integer", field["type"])
		require.Equal(t, 0, field["minimum"])
		require.NotContains(t, tool.InputSchema["required"], "daemonMemoryMb")
		require.Contains(t, props, "memLimitMb")
		return
	}
	t.Fatal("未注册 instance_update_config")
}
