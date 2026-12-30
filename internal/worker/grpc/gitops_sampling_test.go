package grpc

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func sampleTestFile(t *testing.T, root, name, text string) {
	t.Helper()
	file := filepath.Join(root, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
	require.NoError(t, os.WriteFile(file, []byte(text), 0o644))
}

// TestGitOpsSamplingRPC 通过真实 gRPC 序列化校验允许清单、正文开关及目录没有写探测。
func TestGitOpsSamplingRPC(t *testing.T) {
	srv, root, id := newPermTestServer(t)
	client := lifecycleRPCClient(t, srv)
	const properties = "motd=sample-only\nlevel-name=config/survival\nrcon.password=\n"
	sampleTestFile(t, root, "server.properties", properties)
	sampleTestFile(t, root, "config/engine/demo.yml", "enabled: true")
	for _, name := range []string{"root.yml", "world/test.yml", "logs/chat.txt", "plugins/foo.yml", "config/archive.jar", "config/.env.yml", "config/secrets/key.yml", "config/world_nether/paper.yml", "config/survival/settings.yml", "config/survival_nether/settings.yml", "config/named-world/level.dat", "config/named-world/info.json", "config/players/name.json"} {
		sampleTestFile(t, root, name, "不得采集")
	}
	tracked := []string{".", "plugins", "world", "config", "config/engine", "config/named-world", "config/survival"}
	before := time.Unix(1700000000, 0)
	for _, name := range tracked {
		require.NoError(t, os.Chtimes(filepath.Join(root, name), before, before))
	}
	req := &workerpb.SampleGitOpsConfigRequest{InstanceUuid: id, AllowlistRevision: 1}
	out, err := client.SampleGitOpsConfig(t.Context(), req)
	require.NoError(t, err)
	require.Empty(t, out.ErrorCode)
	require.NotEmpty(t, out.Generation)
	require.Len(t, out.Files, 2)
	for i, file := range out.Files {
		require.Equal(t, []string{"config/engine/demo.yml", "server.properties"}[i], file.Path)
		require.Empty(t, file.Content)
		content, err := os.ReadFile(filepath.Join(root, file.Path))
		require.NoError(t, err)
		require.Equal(t, fmt.Sprintf("%x", sha256.Sum256(content)), file.Sha256)
		require.NotEmpty(t, file.SemanticSha256)
		require.Equal(t, gitopsconfig.SemanticDigest(file.Path, string(content)), file.SemanticSha256)
		require.EqualValues(t, len(content), file.SizeBytes)
	}
	req.Paths, req.IncludeContent = []string{"config/engine/demo.yml"}, true
	one, err := client.SampleGitOpsConfig(t.Context(), req)
	require.NoError(t, err)
	require.Empty(t, one.ErrorCode)
	require.Len(t, one.Files, 1)
	require.Equal(t, "enabled: true", string(one.Files[0].Content))
	require.Equal(t, out.Generation, one.Generation)
	for _, name := range tracked {
		st, err := os.Stat(filepath.Join(root, name))
		require.NoError(t, err)
		require.True(t, before.Equal(st.ModTime()), "采集不得修改目录：%s", name)
	}
	for _, name := range []string{"root.yml", "config/../server.properties", "config\\a.yml", "config/.hidden.yml", "config/server.jar", "config/creDential.yml", "config/named-world/info.json", "config/survival/settings.yml", "config/survival_nether/settings.yml", "config/engine/demo.yml/nested.yml"} {
		req.Paths = []string{name}
		denied, err := client.SampleGitOpsConfig(t.Context(), req)
		require.NoError(t, err)
		require.NotEmpty(t, denied.ErrorCode, name)
		require.Empty(t, denied.Files)
	}
	req.Paths = nil
	denied, err := client.SampleGitOpsConfig(t.Context(), req)
	require.NoError(t, err)
	require.NotEmpty(t, denied.ErrorCode)
	req.IncludeContent, req.GenerationOnly = false, true
	probe, err := client.SampleGitOpsConfig(t.Context(), req)
	require.NoError(t, err)
	require.Empty(t, probe.Files)
	require.Equal(t, out.Generation, probe.Generation)
	req.AllowlistRevision++
	denied, err = client.SampleGitOpsConfig(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, "ALLOWLIST_VIOLATION", denied.ErrorCode)
}

// TestGitOpsSamplingRejectsUnsafeSource 已命中的配置项不可部分成功，失败响应不能暴露原文或本地路径。
func TestGitOpsSamplingRejectsUnsafeSource(t *testing.T) {
	for _, tc := range []struct{ name, file, text string }{
		{"敏感正文", "config/main.yml", fmt.Sprintf("%s: worker-private-detail", "pass"+"word")},
		{"二进制", "config/data.txt", "abc\x00"},
		{"超长", "config/main.yml", strings.Repeat("a", (512<<10)+1)},
		{"过深", "config/" + strings.Repeat("a/", 32) + "main.yml", "x: 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, root, id := newPermTestServer(t)
			sampleTestFile(t, root, tc.file, tc.text)
			out, err := srv.SampleGitOpsConfig(t.Context(), &workerpb.SampleGitOpsConfigRequest{InstanceUuid: id, AllowlistRevision: 1})
			require.NoError(t, err)
			require.NotEmpty(t, out.ErrorCode)
			require.Empty(t, out.Files)
			require.NotContains(t, out.String(), "worker-private-detail")
			require.NotContains(t, out.String(), root)
		})
	}
	for _, name := range []string{"config", "config/sub", "config/sub/main.yml", "server.properties"} {
		t.Run("符号链接_"+name, func(t *testing.T) {
			srv, root, id := newPermTestServer(t)
			target := t.TempDir()
			sampleTestFile(t, target, "main.yml", "outside: true")
			if strings.Contains(filepath.Base(name), ".") {
				target = filepath.Join(target, "main.yml")
			}
			link := filepath.Join(root, name)
			require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o755))
			if name == "server.properties" {
				require.NoError(t, os.Remove(link))
			}
			if err := os.Symlink(target, link); err != nil {
				t.Skipf("环境不支持创建符号链接：%v", err)
			}
			file := "config/sub/main.yml"
			if name == "config" {
				file = "config/main.yml"
			}
			if name == "server.properties" {
				file = name
			}
			for _, paths := range [][]string{nil, {file}} {
				out, err := srv.SampleGitOpsConfig(t.Context(), &workerpb.SampleGitOpsConfigRequest{InstanceUuid: id, AllowlistRevision: 1, Paths: paths, IncludeContent: paths != nil})
				require.NoError(t, err)
				require.NotEmpty(t, out.ErrorCode)
				require.Empty(t, out.Files)
			}
		})
	}
}

// TestGitOpsSamplingStableSnapshot 同名、同长度且恢复了修改时间的变更仍须被摘要识别。
func TestGitOpsSamplingStableSnapshot(t *testing.T) {
	_, root, _ := newPermTestServer(t)
	file := filepath.Join(root, "server.properties")
	before, err := os.Stat(file)
	require.NoError(t, err)
	first, code := scanSample(t.Context(), root, nil, false)
	require.Empty(t, code)
	sampleTestFile(t, root, "server.properties", "motd=ho\n")
	require.NoError(t, os.Chtimes(file, before.ModTime(), before.ModTime()))
	second, code := scanSample(t.Context(), root, nil, false)
	require.Empty(t, code)
	require.False(t, first.sameFiles(second))
	sampleTestFile(t, root, "config/new.yml", "enabled: true")
	third, code := scanSample(t.Context(), root, nil, false)
	require.Empty(t, code)
	require.False(t, second.sameFiles(third))
}

// TestGitOpsSamplingWorldRules 世界目录改名、配置根本身成为世界、插件世界、自定义世界字段歧义均不读取其配置。
func TestGitOpsSamplingWorldRules(t *testing.T) {
	srv, root, id := newPermTestServer(t)
	sampleTestFile(t, root, "config/arena/custom.json", "{}")
	req := &workerpb.SampleGitOpsConfigRequest{InstanceUuid: id, AllowlistRevision: 1, Paths: []string{"config/arena/custom.json"}, IncludeContent: true}
	for _, text := range []string{"level-name=config", "level-name : arena", "level-name=config/arena", `level-name=config\u002farena`, "level-name=config/arena\nlevel-name=other"} {
		sampleTestFile(t, root, "server.properties", text)
		out, err := srv.SampleGitOpsConfig(t.Context(), req)
		require.NoError(t, err)
		require.NotEmpty(t, out.ErrorCode, text)
		require.Empty(t, out.Files)
	}
	sampleTestFile(t, root, "server.properties", "level-name=normal")
	sampleTestFile(t, root, "config/arena/session.lock", "")
	out, err := srv.SampleGitOpsConfig(t.Context(), req)
	require.NoError(t, err)
	require.NotEmpty(t, out.ErrorCode)
	require.Empty(t, out.Files)
}

// TestGitOpsSamplingLimitsAndCancel 文件数量和总量在 Worker 即受约束，取消不能返回已读前缀。
func TestGitOpsSamplingLimitsAndCancel(t *testing.T) {
	srv, dir, id := newPermTestServer(t)
	req := &workerpb.SampleGitOpsConfigRequest{InstanceUuid: id, AllowlistRevision: gitopsconfig.Revision}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := srv.SampleGitOpsConfig(ctx, req)
	require.Equal(t, codes.Canceled, status.Code(err))

	// 直接从边界前一项开始，在同一真实文件上走读取、计数和拒绝路径。
	const name = "config/item.yml"
	const payload = "mode: ok"
	sampleTestFile(t, dir, name, payload)
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer root.Close()
	info, err := root.Lstat(name)
	require.NoError(t, err)
	for _, tc := range []struct {
		name         string
		count, total int
	}{
		{"文件数", gitopsconfig.MaxFiles - 1, 0},
		{"累计大小", 0, gitopsconfig.MaxBytes - len(payload)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scan := configScan{root: root, ctx: t.Context(), seen: map[string]sampledFile{}, files: make([]*workerpb.GitOpsConfigFile, tc.count), bytes: tc.total}
			require.Empty(t, scan.file(name, info))
			require.Len(t, scan.files, tc.count+1)
			require.Equal(t, tc.total+len(payload), scan.bytes)
			require.Equal(t, "PAYLOAD_TOO_LARGE", scan.file(name, info))
			require.Len(t, scan.files, tc.count+1)
			require.Equal(t, tc.total+len(payload), scan.bytes)
		})
	}
	// 单文件超限仍经公开 RPC，确保错误码透传且不返回半份清单。
	sampleTestFile(t, dir, name, strings.Repeat("a", gitopsconfig.MaxFileBytes+1))
	out, err := srv.SampleGitOpsConfig(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, "PAYLOAD_TOO_LARGE", out.ErrorCode)
	require.Empty(t, out.Files)
}

func TestGitOpsSamplingVelocityExplicitOnly(t *testing.T) {
	srv, root, id := newPermTestServer(t)
	client := lifecycleRPCClient(t, srv)
	sampleTestFile(t, root, "server.properties", "motd=example")
	sampleTestFile(t, root, "velocity.toml", "show-max-players=20")
	req := &workerpb.SampleGitOpsConfigRequest{InstanceUuid: id, AllowlistRevision: gitopsconfig.Revision}
	out, err := client.SampleGitOpsConfig(t.Context(), req)
	require.NoError(t, err)
	require.Empty(t, out.ErrorCode)
	require.Len(t, out.Files, 1)
	require.Equal(t, "server.properties", out.Files[0].Path)
	req.Paths = []string{"velocity.toml"}
	req.IncludeContent = true
	out, err = client.SampleGitOpsConfig(t.Context(), req)
	require.NoError(t, err)
	require.Empty(t, out.ErrorCode)
	require.Len(t, out.Files, 1)
	require.Equal(t, "velocity.toml", out.Files[0].Path)
	req.Paths = []string{"server.properties", "velocity.toml"}
	req.IncludeContent = false
	out, err = client.SampleGitOpsConfig(t.Context(), req)
	require.NoError(t, err)
	require.NotEmpty(t, out.ErrorCode)
}
