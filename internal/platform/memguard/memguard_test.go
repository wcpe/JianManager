package memguard

import (
	"strings"
	"testing"
)

// TestParseXmxMB 各单位与缺省解析。
func TestParseXmxMB(t *testing.T) {
	tests := []struct {
		name string
		cmd  string
		want int64
	}{
		{"G 单位", "java -Xms2048M -Xmx2G -jar server.jar nogui", 2048},
		{"M 单位", "java -Xmx2048M -jar server.jar", 2048},
		{"小写 g", "java -xmx4g -jar s.jar", 4096},
		{"K 单位向上取整", "java -Xmx2097152k -jar s.jar", 2048},
		{"无 Xmx", "java -jar server.jar nogui", 0},
		{"多个取第一个", "java -Xmx1G -Xmx8G -jar s.jar", 1024},
		{"空命令", "", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ParseXmxMB(tt.cmd); got != tt.want {
				t.Fatalf("ParseXmxMB(%q) = %d, want %d", tt.cmd, got, tt.want)
			}
		})
	}
}

// TestEstimateStartMB docker 上限优先 > Xmx 估算 > 保守默认。
func TestEstimateStartMB(t *testing.T) {
	if got := EstimateStartMB("java -Xmx2G -jar s.jar", 4096); got != 4096 {
		t.Fatalf("docker MemLimit 应优先: %d", got)
	}
	// 2048*1.15+256 = 2611
	if got := EstimateStartMB("java -Xmx2G -jar s.jar", 0); got != 2611 {
		t.Fatalf("Xmx 估算不对: %d", got)
	}
	if got := EstimateStartMB("./start.sh", 0); got != defaultEstimateMB {
		t.Fatalf("无声明应用保守默认: %d", got)
	}
}

// TestDefaultReserveMB max(512, 10%)。
func TestDefaultReserveMB(t *testing.T) {
	if got := DefaultReserveMB(4096); got != 512 {
		t.Fatalf("4G 主机保留应 512: %d", got)
	}
	if got := DefaultReserveMB(16384); got != 1638 {
		t.Fatalf("16G 主机保留应 10%%=1638: %d", got)
	}
}

func TestReserveMBEnvOverride(t *testing.T) {
	t.Setenv("JIANMANAGER_MEMORY_GUARD_RESERVE_MB", "2048")
	if got := ReserveMB(80691); got != 2048 {
		t.Fatalf("ReserveMB env override = %d, want 2048", got)
	}
	t.Setenv("JIANMANAGER_MEMORY_GUARD_RESERVE_MB", "128")
	if got := ReserveMB(80691); got != 8069 {
		t.Fatalf("ReserveMB rejects unsafe override = %d, want default 8069", got)
	}
}

// TestCheck 水位判定边界与错误文案可操作性。
func TestCheck(t *testing.T) {
	// 可用 3000，需求 2611，保留 512 → 3000-2611=389 < 512 拒绝
	err := Check(3000, 2611, 512)
	if err == nil {
		t.Fatal("应拒绝")
	}
	for _, want := range []string{"3000", "2611", "512", "拒绝启动"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("错误文案缺 %q: %v", want, err)
		}
	}
	// 恰好等于保留线 → 放行
	if err := Check(3123, 2611, 512); err != nil {
		t.Fatalf("等于水位线应放行: %v", err)
	}
}

func TestLaunchMB(t *testing.T) {
	for _, tc := range []struct {
		command    string
		configured int64
		daemon     bool
		want       int64
	}{
		{"java -Xmx4G", 0, true, 5120},
		{"java -Xmx64M", 0, true, 329},
		{"launcher", 0, true, 768},
		{"launcher", 1025, true, 1282},
		{"launcher", 1025, false, 1025},
		{"java -Xmx4G", 0, false, 4966},
	} {
		got, err := LaunchMB(tc.command, tc.configured, tc.daemon)
		if err != nil || got != tc.want {
			t.Errorf("%+v => %d, %v", tc, got, err)
		}
	}
}

func TestDaemonLimitsRequireAnExplicitInstanceDeclaration(t *testing.T) {
	t.Setenv("JM_DAEMON_MEMORY_MB", "1")
	empty, err := DaemonLimits(nil)
	if err != nil || empty != (Limits{}) {
		t.Fatalf("不能继承 Worker 自身的环境变量: %+v, %v", empty, err)
	}
	got, err := DaemonLimits(map[string]string{"JM_DAEMON_MEMORY_MB": "1024", "JM_DAEMON_CPU_LIMIT": "1.5"})
	if err != nil || got.MemoryMB != 1024 || got.CPUCores != 1.5 {
		t.Fatalf("实例限额解析错误: %+v, %v", got, err)
	}
	for key, cases := range map[string][]string{
		"JM_DAEMON_MEMORY_MB": {"", "1G", "-1", "9223372036854775807"},
		"JM_DAEMON_CPU_LIMIT": {"", "NaN", "-1", "Inf"},
	} {
		for _, value := range cases {
			if _, err := DaemonLimits(map[string]string{key: value}); err == nil {
				t.Errorf("%s 无效时必须拒绝", key)
			}
		}
	}
}
