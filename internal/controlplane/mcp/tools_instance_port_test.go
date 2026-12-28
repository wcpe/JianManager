package mcp

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInstanceUpdatePortSchema(t *testing.T) {
	for _, tool := range RegisteredTools() {
		if tool.Name != "instance_update_config" {
			continue
		}
		props := tool.InputSchema["properties"].(map[string]any)
		for _, k := range []string{"serverPort", "queryPort"} {
			require.Contains(t, props, k)
			require.Equal(t, "integer", props[k].(map[string]any)["type"])
		}
		return
	}
	t.Fatal("缺少更新工具")
}
func TestInstanceUpdatePortValue(t *testing.T) {
	for _, v := range []any{nil, "20020", 1.5, -1, 65536, 0, true} {
		_, err := instancePortArg(v, 1)
		require.Error(t, err)
	}
	for _, v := range []any{20021, float64(65535), int64(0)} {
		_, err := instancePortArg(v, 0)
		require.NoError(t, err)
	}
}
