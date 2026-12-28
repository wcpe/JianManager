package decompiler

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestCFRArgs(t *testing.T) {
	// 整 jar / 单 class：无 jarEntry，不带 --jarfilter。
	args := cfrArgs("/tools/cfr.jar", "/work/Foo.class", "")
	require.Equal(t, []string{"-jar", "/tools/cfr.jar", "/work/Foo.class", "--silent", "true"}, args)

	// jar 内某 class：带 --jarfilter，类名去 .class、正斜杠保留。
	args2 := cfrArgs("/tools/cfr.jar", "/work/Foo.jar", "com/example/Foo.class")
	require.Equal(t, []string{"-jar", "/tools/cfr.jar", "/work/Foo.jar", "--silent", "true", "--jarfilter", "com/example/Foo"}, args2)
}

func TestResolveJavaBin(t *testing.T) {
	dir := t.TempDir()
	exeName := "java"
	if runtime.GOOS == "windows" {
		exeName = "java.exe"
	}

	// 构造一个假的实例 JDK bin/java。
	jdkRoot := filepath.Join(dir, "jdk21")
	binDir := filepath.Join(jdkRoot, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0o755))
	javaPath := filepath.Join(binDir, exeName)
	require.NoError(t, os.WriteFile(javaPath, []byte("#!/bin/sh\n"), 0o755))

	// 实例 JDK 根的 bin 应被解析到。
	got := ResolveJavaBin(jdkRoot, "", nil)
	require.Equal(t, javaPath, got)

	// 显式 bin 目录优先。
	got2 := ResolveJavaBin("", binDir, nil)
	require.Equal(t, javaPath, got2)

	// 系统候选。
	got3 := ResolveJavaBin("", "", []string{jdkRoot})
	require.Equal(t, javaPath, got3)

	// 全无（且 PATH 无 java 时）→ 空；此处不强断言（CI 可能 PATH 有 java）。
	_ = ResolveJavaBin(filepath.Join(dir, "nope"), "", nil)
}

func TestRun_NoJavaOrCFR(t *testing.T) {
	_, err := Run(context.Background(), Options{JavaBin: "", CFRJar: "x", Target: "y"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "JDK")

	_, err = Run(context.Background(), Options{JavaBin: "java", CFRJar: "", Target: "y"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "CFR")
}

// 纯内存覆盖边界。真实 class 和 jar 的编译、反编译与执行由 Worker 集成测试统一验证。
func TestCFRResult(t *testing.T) {
	_, err := cfrResult([]byte("\n\t  "))
	require.Error(t, err)
	for _, n := range []int{MaxOutputBytes - 1, MaxOutputBytes, MaxOutputBytes + 1} {
		res, err := cfrResult(bytes.Repeat([]byte{'x'}, n))
		require.NoError(t, err)
		require.Len(t, res.Source, min(MaxOutputBytes, n))
		require.Equal(t, n > MaxOutputBytes, res.Truncated)
		require.Equal(t, "CFR "+CFRVersion, res.Decompiler)
	}
}

func TestCFRResultUTF8(t *testing.T) {
	prefix := bytes.Repeat([]byte{'x'}, MaxOutputBytes-1)
	res, err := cfrResult(append(prefix, []byte("汉字")...))
	require.NoError(t, err)
	require.True(t, res.Truncated)
	require.True(t, utf8.ValidString(res.Source))
	require.Len(t, res.Source, MaxOutputBytes-1)

	raw, err := cfrResult([]byte("x\xffy"))
	require.NoError(t, err)
	require.Equal(t, "x\uFFFDy", raw.Source)
}
