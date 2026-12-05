package service

import (
	"strings"
	"testing"
)

// TestWithConsoleEncoding 覆盖下发时注入控制台编码参数的行为。
// 重点保证三件事：只改 Java 命令、绝不破坏引号语义、重复下发幂等。
func TestWithConsoleEncoding(t *testing.T) {
	flags := strings.Join(consoleEncodingJVMArgs, " ")

	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "标准 java 命令被注入",
			in:   "java -Xms2048M -Xmx2048M -jar folia-1.20.1.jar nogui",
			want: "java " + flags + " -Xms2048M -Xmx2048M -jar folia-1.20.1.jar nogui",
		},
		{
			name: "带路径的 java 也可注入",
			in:   "/usr/lib/jvm/java-21/bin/java -jar server.jar nogui",
			want: "/usr/lib/jvm/java-21/bin/java " + flags + " -jar server.jar nogui",
		},
		{
			name: "java.exe 也可注入",
			in:   `C:\jdk\bin\java.exe -jar server.jar nogui`,
			want: `C:\jdk\bin\java.exe ` + flags + ` -jar server.jar nogui`,
		},
		{
			name: "引号必须逐字保留",
			in:   `java -jar "paper 1.21.jar" --world "my world"`,
			want: `java ` + flags + ` -jar "paper 1.21.jar" --world "my world"`,
		},
		{
			name: "已含参数时幂等不改",
			in:   "java " + flags + " -jar server.jar nogui",
			want: "java " + flags + " -jar server.jar nogui",
		},
		{
			name: "只含其中一个参数即视为调用方自管",
			in:   "java -Dstdout.encoding=GBK -jar server.jar nogui",
			want: "java -Dstdout.encoding=GBK -jar server.jar nogui",
		},
		{
			name: "非 java 的 shell 命令不注入",
			in:   "sh -c ./start.sh",
			want: "sh -c ./start.sh",
		},
		{
			name: "docker run 不注入",
			in:   "docker run -it --rm minecraft:latest",
			want: "docker run -it --rm minecraft:latest",
		},
		{
			name: "非 java 开头的二进制不注入",
			in:   "./beacon-1.5.0-linux-amd64 --config beacon.yml",
			want: "./beacon-1.5.0-linux-amd64 --config beacon.yml",
		},
		{
			name: "空命令原样返回",
			in:   "   ",
			want: "   ",
		},
		{
			name: "裸 java 无参数时保持原样",
			in:   "java",
			want: "java",
		},
		{
			name: "多个连续空白在参数区被保留",
			in:   "java   -jar server.jar",
			want: "java " + flags + "   -jar server.jar",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := withConsoleEncoding(tt.in); got != tt.want {
				t.Fatalf("withConsoleEncoding(%q)\n got: %q\nwant: %q", tt.in, got, tt.want)
			}
		})
	}
}

// TestWithConsoleEncodingIdempotent 确认多次下发不会叠加参数。
func TestWithConsoleEncodingIdempotent(t *testing.T) {
	once := withConsoleEncoding("java -jar server.jar nogui")
	twice := withConsoleEncoding(once)
	if once != twice {
		t.Fatalf("二次注入改变了命令:\n once: %q\ntwice: %q", once, twice)
	}
	if n := strings.Count(twice, "-Dsun.stdout.encoding"); n != 1 {
		t.Fatalf("参数被重复注入 %d 次，期望 1 次: %q", n, twice)
	}
}

// TestWithConsoleEncodingKeepsJvmArgs 确认用户自定义 JVM 参数位置与内容不被破坏。
func TestWithConsoleEncodingKeepsJvmArgs(t *testing.T) {
	in := "java -Xms4096M -Xmx4096M -XX:+UseG1GC -Dfile.encoding=GBK -jar paper.jar nogui"
	got := withConsoleEncoding(in)
	if !strings.HasSuffix(got, "-Xms4096M -Xmx4096M -XX:+UseG1GC -Dfile.encoding=GBK -jar paper.jar nogui") {
		t.Fatalf("原有参数被破坏: %q", got)
	}
	// 用户显式设置的 file.encoding 必须保留，不得被改成 UTF-8。
	if !strings.Contains(got, "-Dfile.encoding=GBK") {
		t.Fatalf("用户设置的 file.encoding 被改写: %q", got)
	}
}
