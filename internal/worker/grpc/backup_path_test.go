package grpc

import (
	"archive/tar"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/wcpe/JianManager/proto/workerpb"
)

// TestBackupPathRoundTrip 校验路径经过两次回执转换仍能正确增量打包并按原始字节还原。
func TestBackupPathRoundTrip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 文件系统不能创建任意字节文件名")
	}
	work, restore, archives := t.TempDir(), t.TempDir(), t.TempDir()
	now := time.Unix(1_700_000_000, 0)
	first := "data/\xfe.txt"
	second := "data/\xff.txt"
	long := strings.Repeat("a", 110) + "/\xfd.bin"
	// 合法文件名可与编码后的文字相似，清单不得覆盖任一项。
	literal := "raw/" + base64.RawURLEncoding.EncodeToString([]byte(first))
	entries := map[string]string{first: "one", second: "two", long: "long", literal: "literal", "data/中文.txt": "utf8"}
	for name, body := range entries {
		writeFile(t, work, name, body, now)
	}
	full := filepath.Join(archives, "base.tar.gz")
	manifest, count, _, checksum, err := writeBackupArchive(full, work, nil, false)
	require.NoError(t, err)
	require.NoError(t, verifyBackupChecksum(full, checksum))
	require.EqualValues(t, len(entries), count)
	// 模拟 Worker 回执、面板持久化、下次增量请求。
	wire, err := proto.Marshal(&workerpb.CreateBackupResponse{Success: true, Manifest: manifest})
	require.NoError(t, err)
	var reply workerpb.CreateBackupResponse
	require.NoError(t, proto.Unmarshal(wire, &reply))
	saved, err := json.Marshal(reply.Manifest)
	require.NoError(t, err)
	var next workerpb.CreateBackupRequest
	require.NoError(t, json.Unmarshal(saved, &next.BaseManifest))
	_, err = proto.Marshal(&next)
	require.NoError(t, err)
	base := manifestMap(next.BaseManifest)
	require.Len(t, base, len(entries))
	require.Contains(t, base, literal)
	require.Contains(t, base, "data/中文.txt")
	for _, raw := range []string{first, second, long} {
		require.Contains(t, base, "./raw/"+base64.RawURLEncoding.EncodeToString([]byte(raw)))
	}
	entries[first] = "changed"
	writeFile(t, work, first, entries[first], now.Add(time.Minute))
	delta := filepath.Join(archives, "delta.tar.gz")
	updates, packed, _, _, err := writeBackupArchive(delta, work, base, true)
	require.NoError(t, err)
	require.EqualValues(t, 1, packed)
	require.Len(t, updates, len(entries))
	restored, err := restoreBackupChain([]string{full, delta}, restore, false)
	require.NoError(t, err)
	require.EqualValues(t, len(entries)+1, restored)
	for name, body := range entries {
		got, err := os.ReadFile(filepath.Join(restore, filepath.FromSlash(name)))
		require.NoError(t, err)
		require.Equal(t, body, string(got))
	}
}

// TestBackupArchiveError 保证路径错误可通过协议传递且不泄露文件名。
func TestBackupArchiveError(t *testing.T) {
	err := &os.PathError{Op: "open", Path: "raw-\xfe.txt", Err: os.ErrPermission}
	message := backupArchiveError(err)
	require.Equal(t, os.ErrPermission.Error(), message)
	_, marshalErr := proto.Marshal(&workerpb.CreateBackupResponse{Error: message})
	require.NoError(t, marshalErr)
}

// 不在磁盘创建非法文件名，使任意测试主机都能构造来自其他系统的归档。
func archiveWithPaths(t *testing.T, names ...string) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "files.tar.gz")
	out, err := os.Create(name)
	require.NoError(t, err)
	gz := gzip.NewWriter(out)
	tw := tar.NewWriter(gz)
	for _, item := range names {
		body := []byte("replacement")
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: item, Mode: 0o600, Size: int64(len(body)), Typeflag: tar.TypeReg, Format: tar.FormatGNU}))
		_, err = tw.Write(body)
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	require.NoError(t, out.Close())
	return name
}

// TestBackupRestorePreflight 验证后续条目或增量无法按原名还原时，完整链都未写入。
func TestBackupRestorePreflight(t *testing.T) {
	full := archiveWithPaths(t, "existing.txt", "new/file.txt")
	for _, tc := range []struct {
		name    string
		chain   []string
		failure string
	}{
		{"late-entry", []string{archiveWithPaths(t, "existing.txt", "new/file.txt", "bad-\xff.txt")}, "UTF-8"},
		{"late-delta", []string{full, archiveWithPaths(t, "other.txt", "bad-\xff.txt")}, "UTF-8"},
		{"outside", []string{full, archiveWithPaths(t, "../not-local.txt")}, "越界"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := t.TempDir()
			file := filepath.Join(target, "existing.txt")
			require.NoError(t, os.WriteFile(file, []byte("original"), 0o600))
			count, err := restoreBackupChain(tc.chain, target, true)
			require.ErrorContains(t, err, tc.failure)
			require.Zero(t, count)
			got, err := os.ReadFile(file)
			require.NoError(t, err)
			require.Equal(t, "original", string(got))
			files, err := os.ReadDir(target)
			require.NoError(t, err)
			require.Len(t, files, 1)
		})
	}
}
