package main

import (
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestLocalWSAddrOnlyUsesLoopback(t *testing.T) {
	listener, err := net.Listen("tcp", localWSAddr(0))
	if err != nil {
		t.Fatalf("监听本机 WebSocket 地址失败: %v", err)
	}
	defer listener.Close()

	host, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatalf("解析监听地址失败: %v", err)
	}
	if host != "127.0.0.1" {
		t.Fatalf("Worker WebSocket 必须仅监听 IPv4 回环地址，实际为 %q", host)
	}
	if _, err := strconv.Atoi(port); err != nil {
		t.Fatalf("监听端口无效: %q", port)
	}
}

// TestNormalizeSubcommandArgsAcceptsSpaceAndEqualsForms 守「用法注释与解析器一致」：
// `--k v` 与 `--k=v` 必须解析出同一个结果。
//
// 为什么能转红：回到「只认等号」的旧行为后，用例一的 `--source`/`--from` 会被整条丢弃，
// 归一化结果只剩 `--to=200`（甚至为空），断言立即失败——那正是「按注释敲参数却导出全源全区间」的静默失真。
func TestNormalizeSubcommandArgsAcceptsSpaceAndEqualsForms(t *testing.T) {
	known := []string{"--data-dir", "--source", "--from", "--to", "--at"}

	space, err := normalizeSubcommandArgs(
		[]string{"--data-dir", "data-root", "--source", "inst:1/stdout", "--from", "100", "--to", "200"}, known...)
	if err != nil {
		t.Fatalf("空格分隔写法应被接受，实际报错: %v", err)
	}
	equal, err := normalizeSubcommandArgs(
		[]string{"--data-dir=data-root", "--source=inst:1/stdout", "--from=100", "--to=200"}, known...)
	if err != nil {
		t.Fatalf("等号写法应被接受，实际报错: %v", err)
	}
	want := []string{"--data-dir=data-root", "--source=inst:1/stdout", "--from=100", "--to=200"}
	if len(space) != len(want) {
		t.Fatalf("空格写法的归一化结果长度应为 %d，实际 %v", len(want), space)
	}
	for index := range want {
		if space[index] != want[index] {
			t.Fatalf("空格写法的第 %d 项应为 %q，实际 %q（整串 %v）", index, want[index], space[index], space)
		}
	}
	for index := range want {
		if equal[index] != want[index] {
			t.Fatalf("等号写法与空格写法应等价：第 %d 项 %q ≠ %q", index, equal[index], want[index])
		}
	}
}

// TestNormalizeSubcommandArgsRejectsUnknownAndMissingValues 守「诊断工具宁可失败也不要静默」：
// 未知参数、非参数、缺值、空值、下一参又是另一个参数，全部必须报错。
func TestNormalizeSubcommandArgsRejectsUnknownAndMissingValues(t *testing.T) {
	known := []string{"--data-dir", "--source", "--from", "--to", "--at"}
	cases := []struct {
		name string
		args []string
	}{
		{"未知参数", []string{"--sourc", "inst:1/stdout"}},
		{"裸位置参数", []string{"inst:1/stdout"}},
		{"末位缺值", []string{"--source"}},
		{"下一参是另一个参数", []string{"--from", "--to", "200"}},
		{"取值为空", []string{"--source="}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeSubcommandArgs(tc.args, known...)
			if err == nil {
				t.Fatalf("应报错并退出，实际被静默接受：%v", got)
			}
			if got != nil {
				t.Fatalf("报错时不得返回部分结果，实际 %v", got)
			}
		})
	}
}

// TestFlagValueRejectsDuplicates 守「重复参数不许静默取末值」：`--out a --out b` 在旧实现里会
// 先截断 a、再只写 b，留下一个被清零的 a —— 现在的语义是直接报错。
func TestFlagValueRejectsDuplicates(t *testing.T) {
	value, err := flagValue([]string{"--out=a.json", "--data-dir=root"}, "--out")
	if err != nil {
		t.Fatalf("单一取值不应报错: %v", err)
	}
	if value != "a.json" {
		t.Fatalf("取值应为 a.json，实际 %q", value)
	}
	if _, err := flagValue([]string{"--out=a.json", "--out=b.json"}, "--out"); err == nil {
		t.Fatal("重复 --out 应报错")
	}
	if value, err := flagValue([]string{"--data-dir=root"}, "--out"); err != nil || value != "" {
		t.Fatalf("缺省 --out 应返回空串且不报错，实际 %q / %v", value, err)
	}
}

// assertNoTempExportLeftovers 断言导出目录里没有残留的临时文件（成功/失败路径都不许留）。
func assertNoTempExportLeftovers(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取导出目录失败: %v", err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp-") {
			t.Fatalf("导出目录残留临时文件 %q", entry.Name())
		}
	}
}
