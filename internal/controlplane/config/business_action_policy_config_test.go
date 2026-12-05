package config

import (
	"strings"
	"testing"
)

func TestBusinessActionPolicyConfigDefaults(t *testing.T) {
	for name, src := range map[string]string{
		"未配置": "server:\n  port: 8015\n",
		"空列表": "server:\n  port: 8015\nbusiness_action_policy: []\n",
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := Load(writeTempConfig(t, []byte(src)))
			if err != nil {
				t.Fatalf("未配置策略不应阻止启动: %v", err)
			}
			if len(cfg.BusinessActionPolicy) != 0 || cfg.Server.Port != 8015 {
				t.Error("默认不得登记第三方动作，也不得影响其它配置")
			}
		})
	}
}

func TestBusinessActionPolicyConfigLoadsExactYAMLRows(t *testing.T) {
	// 策略只从启动文件读取，环境变量不参与策略合并。
	t.Setenv("JIANMANAGER_BUSINESS_ACTION_POLICY", "[]")
	src := `business_action_policy:
  - instance_id: 1
    domain: " activity "
    action: list
    risk: READ
  - instance_id: 2
    domain: activity
    action: update-duration
    risk: WRITE
`
	cfg, err := Load(writeTempConfig(t, []byte(src)))
	if err != nil {
		t.Fatalf("加载策略配置失败: %v", err)
	}
	want := []BusinessActionPolicyRule{
		{InstanceID: 1, Domain: " activity ", Action: "list", Risk: "READ"},
		{InstanceID: 2, Domain: "activity", Action: "update-duration", Risk: "WRITE"},
	}
	if len(cfg.BusinessActionPolicy) != len(want) {
		t.Fatalf("策略规则条数: %d，期望 %d", len(cfg.BusinessActionPolicy), len(want))
	}
	for i, row := range cfg.BusinessActionPolicy {
		if row != want[i] {
			t.Errorf("第 %d 条未按原样读取: 得到 %+v，期望 %+v", i+1, row, want[i])
		}
	}
}

func TestBusinessActionPolicyConfigRejectsMalformedYAMLRows(t *testing.T) {
	const privateMarker = "fixture-private-marker"
	const validRow = "  - instance_id: 1\n    domain: activity\n    action: list\n    risk: READ\n"
	for _, tc := range []struct {
		name string
		src  string
	}{
		{"非序列", "business_action_policy: " + privateMarker + "\n"},
		{"空值", "business_action_policy: null\n"},
		{"非映射行", "business_action_policy:\n  - " + privateMarker + "\n"},
		{"缺失字段", "business_action_policy:\n" + strings.Replace(validRow, "    risk: READ\n", "", 1)},
		{"未知字段", "business_action_policy:\n" + validRow + "    " + privateMarker + ": unknown\n"},
		{"重复字段", "business_action_policy:\n" + validRow + "    risk: " + privateMarker + "\n"},
		{"冲突大小写", "business_action_policy:\n" + validRow + "    Risk: " + privateMarker + "\n"},
		{"顶层冲突大小写", "BUSINESS_ACTION_POLICY: []\nbusiness_action_policy:\n" + validRow},
		{"布尔实例 ID", "business_action_policy:\n" + strings.Replace(validRow, "instance_id: 1", "instance_id: true", 1)},
		{"分数实例 ID", "business_action_policy:\n" + strings.Replace(validRow, "instance_id: 1", "instance_id: 1.5", 1)},
		{"字符串实例 ID", "business_action_policy:\n" + strings.Replace(validRow, "instance_id: 1", "instance_id: '1'", 1)},
		{"负数实例 ID", "business_action_policy:\n" + strings.Replace(validRow, "instance_id: 1", "instance_id: -1", 1)},
		{"非字符串动作", "business_action_policy:\n" + strings.Replace(validRow, "action: list", "action: 42", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Load(writeTempConfig(t, []byte(tc.src)))
			if cfg != nil || err == nil {
				t.Fatal("错误配置不应得到可用配置")
			}
			if strings.Contains(err.Error(), privateMarker) || len(err.Error()) > 300 {
				t.Error("无效策略必须返回有限、脱敏的错误")
			}
		})
	}
}
