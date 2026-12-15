package worldbackup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/proto/workerpb"
)

var (
	repoID      = strings.Repeat("a", 64)
	newID       = strings.Repeat("b", 64)
	prevID      = strings.Repeat("c", 64)
	oldID       = strings.Repeat("d", 64)
	otherID     = strings.Repeat("e", 64)
	untrackedID = strings.Repeat("f", 64)
)

type fixture struct {
	t            *testing.T
	dir, scratch string
	req          *workerpb.CreateWorldBackupRequest
	commands     []string
	forgot       []string
	change       func(string)
	fail         string
	mismatch     bool
	configReads  int
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, dir: t.TempDir(), scratch: t.TempDir(), req: &workerpb.CreateWorldBackupRequest{
		InstanceUuid: uuid.NewString(), RunId: uuid.NewString(), WorldDirs: []string{"自定义"}, PluginDirs: []string{"plugins/X/store"},
		Storage:  &workerpb.StorageBackendSpec{Type: "s3", Endpoint: "test.invalid:9000", Bucket: "backup", Prefix: "base/", AccessKey: "synthetic-access", SecretKey: "synthetic-secret"},
		Password: "synthetic-password", ExpectedRepositoryId: repoID, KeepLast: 2, KnownSnapshotIds: []string{otherID, prevID, oldID, oldID},
	}}
	f.write("自定义/level.dat", "level")
	f.write("自定义/region/a.mca", "region")
	f.write("plugins/X/store/db", "data")
	f.write("plugins/X/config.yml", "skip")
	f.write("server.properties", "skip")
	return f
}

func (f *fixture) write(rel, content string) {
	f.t.Helper()
	p := filepath.Join(f.dir, rel)
	require.NoError(f.t, os.MkdirAll(filepath.Dir(p), 0700))
	require.NoError(f.t, os.WriteFile(p, []byte(content), 0600))
}

func (f *fixture) run(_ context.Context, dir string, env []string, args ...string) ([]byte, error) {
	t := f.t
	t.Helper()
	f.commands = append(f.commands, args[0])
	for _, secret := range []string{f.req.Password, f.req.Storage.AccessKey, f.req.Storage.SecretKey} {
		require.NotContains(t, strings.Join(args, " "), secret)
	}
	require.Contains(t, env, "RESTIC_REPOSITORY=s3:http://test.invalid:9000/backup/base/world-backups/"+f.req.InstanceUuid)
	require.Contains(t, env, "RESTIC_PASSWORD="+f.req.Password)
	require.Contains(t, env, "AWS_ACCESS_KEY_ID="+f.req.Storage.AccessKey)
	require.Contains(t, env, "AWS_SECRET_ACCESS_KEY="+f.req.Storage.SecretKey)
	require.NotContains(t, strings.Join(env, " "), "leaked-value")
	if f.change != nil {
		f.change(args[0])
	}
	if f.fail == args[0] {
		return nil, errors.New("synthetic-secret")
	}
	tag := "jm-instance=" + f.req.InstanceUuid
	switch args[0] {
	case "cat":
		f.configReads++
		require.Contains(t, args, "config")
		id := repoID
		if f.mismatch && f.configReads > 1 {
			id = otherID
		}
		return []byte(`{"id":"` + id + `"}`), nil
	case "backup":
		require.Contains(t, args, tag)
		require.Equal(t, ".", args[len(args)-1])
		require.NotContains(t, dir, f.dir)
		for _, path := range []string{"自定义/level.dat", "自定义/region/a.mca", "plugins/X/store/db"} {
			require.FileExists(t, filepath.Join(dir, path))
		}
		require.NoFileExists(t, filepath.Join(dir, "server.properties"))
		require.NoFileExists(t, filepath.Join(dir, "plugins/X/config.yml"))
		return []byte(`{"message_type":"status"}` + "\n" + `{"message_type":"summary","snapshot_id":"` + newID + `","total_files_processed":3,"total_bytes_processed":15,"data_added":10,"data_added_packed":9}` + "\n"), nil
	case "snapshots":
		var list []map[string]any
		for _, id := range []string{newID, prevID, oldID, otherID, untrackedID} {
			if slices.Contains(f.forgot, id) {
				continue
			}
			tags := []string{tag, "jm-run=" + f.req.RunId}
			if id == otherID {
				tags[0] = "jm-instance=another"
			}
			list = append(list, map[string]any{"id": id, "tags": tags, "hostname": "jm-" + f.req.InstanceUuid})
		}
		return json.Marshal(list)
	case "forget":
		require.GreaterOrEqual(t, f.configReads, 2)
		require.NotContains(t, args, "--prune")
		require.NotContains(t, args, "--keep-last")
		for _, arg := range args {
			if len(arg) == 64 {
				f.forgot = append(f.forgot, arg)
			}
		}
		return nil, nil
	default:
		t.Fatalf("意外命令 %s", args[0])
		return nil, nil
	}
}

func (f *fixture) backup() *workerpb.CreateWorldBackupResponse {
	f.t.Helper()
	got := create(context.Background(), f.req, f.dir, f.scratch, func() error { return nil }, f.run)
	items, err := os.ReadDir(f.scratch)
	require.NoError(f.t, err)
	require.Empty(f.t, items)
	require.NotContains(f.t, got.String(), "synthetic")
	return got
}

func TestWorldBackupCollectsOnlyRequestedPathsAndForgetsKnownOldSnapshots(t *testing.T) {
	t.Setenv("RESTIC_PASSWORD_FILE", "leaked-value")
	t.Setenv("AWS_SESSION_TOKEN", "leaked-value")
	f := setup(t)
	got := f.backup()
	require.True(t, got.Success, "%v", got)
	require.Equal(t, repoID, got.RepositoryId)
	require.Equal(t, newID, got.SnapshotId)
	require.Equal(t, int64(3), got.FileCount)
	require.Equal(t, int64(15), got.TotalBytes)
	require.Equal(t, int64(9), got.AddedBytes)
	require.Equal(t, "succeeded", got.Retention)
	require.Equal(t, []string{oldID}, got.RemovedSnapshotIds)
	require.Equal(t, []string{oldID}, f.forgot)
	f = setup(t)
	f.req.KeepLast = 0
	f.req.ExpectedRepositoryId = ""
	f.req.KnownSnapshotIds = nil
	got = f.backup()
	require.True(t, got.Success)
	require.Equal(t, "skipped", got.Retention)
	require.NotContains(t, f.commands, "forget")
}

func TestWorldBackupFailureAndRetentionBoundaries(t *testing.T) {
	for _, tc := range []struct{ fail, code string }{
		{"cat", "REPOSITORY_UNAVAILABLE"}, {"backup", "UPLOAD_FAILED"}, {"snapshots", "UPLOAD_FAILED"}, {"forget", "RETENTION_FAILED"}, {"changed", "RETENTION_FAILED"},
	} {
		t.Run(tc.fail, func(t *testing.T) {
			f := setup(t)
			f.fail, f.mismatch = tc.fail, tc.fail == "changed"
			got := f.backup()
			require.Equal(t, tc.code, got.ErrorCode)
			if tc.code == "RETENTION_FAILED" {
				require.True(t, got.Success)
				require.Equal(t, newID, got.SnapshotId)
				require.Equal(t, "failed", got.Retention)
			} else {
				require.False(t, got.Success)
				require.Empty(t, got.SnapshotId)
			}
			require.Empty(t, f.forgot)
			if tc.fail != "forget" {
				require.NotContains(t, f.commands, "forget")
			}
		})
	}
	for _, id := range []string{otherID, "short", strings.ToUpper(repoID)} {
		f := setup(t)
		f.req.ExpectedRepositoryId = id
		require.Equal(t, "REPOSITORY_MISMATCH", f.backup().ErrorCode)
		require.NotContains(t, f.commands, "backup")
	}
}

func TestWorldBackupRejectsSourceChangesAndLinks(t *testing.T) {
	for _, change := range []string{"same-size", "added", "removed", "upload", "upload-same-size"} {
		t.Run(change, func(t *testing.T) {
			f := setup(t)
			f.change = func(op string) {
				if change == "upload" && op == "backup" {
					f.write("自定义/region/b.mca", "new")
				}
				if change == "upload-same-size" && op != "backup" || change != "upload-same-size" && op != "cat" {
					return
				}
				switch change {
				case "same-size", "upload-same-size":
					p := filepath.Join(f.dir, "plugins/X/store/db")
					info, err := os.Stat(p)
					require.NoError(t, err)
					f.write("plugins/X/store/db", "edit")
					require.NoError(t, os.Chtimes(p, info.ModTime(), info.ModTime()))
				case "added":
					f.write("自定义/region/b.mca", "new")
				case "removed":
					require.NoError(t, os.Remove(filepath.Join(f.dir, "自定义/region/a.mca")))
				}
			}
			require.Equal(t, "SOURCE_CHANGED", f.backup().ErrorCode)
			require.NotContains(t, f.commands, "forget")
			if strings.HasPrefix(change, "upload") {
				require.Contains(t, f.commands, "backup")
			} else {
				require.NotContains(t, f.commands, "backup")
			}
		})
	}
	for _, path := range []string{"自定义", "自定义/region", "自定义/level.dat", "plugins", "plugins/X", "plugins/X/store/db"} {
		f := setup(t)
		orig := filepath.Join(f.dir, path)
		target := filepath.Join(t.TempDir(), "target")
		require.NoError(t, os.Rename(orig, target))
		if err := os.Symlink(target, orig); err != nil {
			t.Skip("当前环境无链接权限")
		}
		require.Equal(t, "INVALID_PATH", f.backup().ErrorCode, path)
		require.Empty(t, f.commands)
	}
	f := setup(t)
	require.NoError(t, os.Remove(filepath.Join(f.dir, "自定义/level.dat")))
	require.Equal(t, "INVALID_PATH", f.backup().ErrorCode)
	require.Empty(t, f.commands)
}

func TestWorldBackupDetectsStagedChangesBeforeUpload(t *testing.T) {
	f := setup(t)
	run := func(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
		if args[0] == "cat" {
			p := filepath.Join(dir, "plugins/X/store/db")
			info, err := os.Stat(p)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(p, []byte("edit"), 0600))
			require.NoError(t, os.Chtimes(p, info.ModTime(), info.ModTime()))
		}
		return f.run(ctx, dir, env, args...)
	}
	res := create(t.Context(), f.req, f.dir, f.scratch, func() error { return nil }, run)
	require.Equal(t, "SOURCE_CHANGED", res.ErrorCode)
	require.NotContains(t, f.commands, "backup")
	require.NotContains(t, f.commands, "forget")
}

func TestWorldBackupRejectsBadStorageAndInterruptedCollection(t *testing.T) {
	for _, mutate := range []func(*workerpb.CreateWorldBackupRequest){
		func(r *workerpb.CreateWorldBackupRequest) { r.Storage.Prefix = "temp/../x" },
		func(r *workerpb.CreateWorldBackupRequest) { r.Storage.Endpoint = "user:pass@host" },
		func(r *workerpb.CreateWorldBackupRequest) { r.Storage.Bucket = "a/b" },
		func(r *workerpb.CreateWorldBackupRequest) { r.Storage.Type = "local" },
		func(r *workerpb.CreateWorldBackupRequest) { r.InstanceUuid = "../else" },
		func(r *workerpb.CreateWorldBackupRequest) { r.Storage.AccessKey = "" },
		func(r *workerpb.CreateWorldBackupRequest) { r.Password = "" },
	} {
		f := setup(t)
		mutate(f.req)
		require.False(t, f.backup().Success)
		require.Empty(t, f.commands)
	}
	f := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got := create(ctx, f.req, f.dir, f.scratch, func() error { return nil }, f.run)
	require.Equal(t, "INTERRUPTED", got.ErrorCode)
	require.Equal(t, "INSUFFICIENT_SPACE", failureCode(&os.PathError{Err: syscall.ENOSPC}, "INTERNAL_ERROR"))
}
