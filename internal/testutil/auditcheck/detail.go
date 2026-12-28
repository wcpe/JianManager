// Package auditcheck 对审计事件的结构化字段作断言，避免依赖 JSON 排版或键顺序。
package auditcheck

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// Detail 解码单个审计对象。给出字段清单时，只允许这些字段且一个也不能少。
func Detail(t testing.TB, raw string, keys ...string) map[string]any {
	t.Helper()
	var fields map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &fields))
	require.NotNil(t, fields)
	if len(keys) != 0 {
		actual := make([]string, 0, len(fields))
		for key := range fields {
			actual = append(actual, key)
		}
		require.ElementsMatch(t, keys, actual)
	}
	return fields
}
