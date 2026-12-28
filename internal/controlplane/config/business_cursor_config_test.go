package config

import (
	"strings"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

// 仓库示例由配置校验脚本检查。单测使用区别于默认值的参数，避免键名拼错仍误通过。
func parseBusinessConfig(src string) (*Config, error) {
	return loadConfigWith(func(v *viper.Viper) error {
		v.SetConfigType("yaml")
		return v.ReadConfig(strings.NewReader(src))
	})
}

func TestBusinessCursorConfig(t *testing.T) {
	for _, tc := range []struct {
		name string
		yaml string
		env  map[string]string
		want BusinessCursorConfig
	}{
		{"缺省", "server:\n  port: 8080\n", nil, BusinessCursorConfig{Enabled: true, RetentionDays: 7, QueueSize: 10000, BatchSize: 500}},
		{"全部字段", "business_cursor:\n  enabled: false\n  retention_days: 9\n  queue_size: 103\n  batch_size: 23\n", nil, BusinessCursorConfig{Enabled: false, RetentionDays: 9, QueueSize: 103, BatchSize: 23}},
		{"环境覆盖", "business_cursor:\n  enabled: true\n  retention_days: 4\n", map[string]string{"RETENTION_DAYS": "30", "ENABLED": "false"}, BusinessCursorConfig{Enabled: false, RetentionDays: 30, QueueSize: 10000, BatchSize: 500}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, key := range []string{"ENABLED", "RETENTION_DAYS", "QUEUE_SIZE", "BATCH_SIZE"} {
				t.Setenv("JIANMANAGER_BUSINESS_CURSOR_"+key, tc.env[key])
			}
			cfg, err := parseBusinessConfig(tc.yaml)
			require.NoError(t, err)
			require.Equal(t, tc.want, cfg.BusinessCursor)
		})
	}
}
