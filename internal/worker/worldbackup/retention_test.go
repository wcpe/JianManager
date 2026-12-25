package worldbackup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/proto/workerpb"
)

// 让替身遵循过滤参数，防止把标签筛选后看不到的快照误当成已删除。
func (f *fixture) backupWithInventory(change func(int, []snapshot) []snapshot) *workerpb.CreateWorldBackupResponse {
	f.t.Helper()
	reads := 0
	return create(context.Background(), f.req, f.dir, f.scratch, func() error { return nil }, func(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
		data, err := f.run(ctx, dir, env, args...)
		if err != nil || args[0] != "snapshots" {
			return data, err
		}
		var list []snapshot
		require.NoError(f.t, json.Unmarshal(data, &list))
		reads++
		list = change(reads, list)
		if slices.Contains(args, "--host") || slices.Contains(args, "--tag") {
			list = slices.DeleteFunc(list, func(s snapshot) bool {
				return s.Host != "jm-"+f.req.InstanceUuid || !slices.Contains(s.Tags, "jm-instance="+f.req.InstanceUuid)
			})
		}
		return json.Marshal(list)
	})
}

func TestWorldBackupReconcilesMissingBeforeCountingKeepLast(t *testing.T) {
	missing := strings.Repeat("0", 64)
	for _, mismatch := range []bool{false, true} {
		f := setup(t)
		f.mismatch = mismatch
		f.req.KnownSnapshotIds = []string{missing, missing, otherID, prevID, oldID}
		res := f.backupWithInventory(func(_ int, list []snapshot) []snapshot {
			for i := range list {
				if list[i].ID == prevID {
					list[i].Host = "elsewhere"
				}
			}
			return list
		})
		require.True(t, res.Success)
		require.Empty(t, f.forgot)
		require.Equal(t, 1, countCommands(f.commands, "snapshots"))
		if mismatch {
			require.Equal(t, "failed", res.Retention)
			require.Empty(t, res.RemovedSnapshotIds)
		} else {
			require.Equal(t, "succeeded", res.Retention)
			require.Equal(t, []string{missing}, res.RemovedSnapshotIds)
		}
	}
}

func TestWorldBackupRetentionNeedsCompleteInventory(t *testing.T) {
	for _, change := range []string{"标签变化", "新快照运行标签变化", "身份变化", "清单截断", "重复标识", "不合法标识"} {
		t.Run(change, func(t *testing.T) {
			f := setup(t)
			res := f.backupWithInventory(func(n int, list []snapshot) []snapshot {
				if n == 1 {
					return list
				}
				switch change {
				case "标签变化":
					return append(list, snapshot{ID: oldID, Host: list[0].Host, Tags: []string{"other"}})
				case "新快照运行标签变化":
					list[0].Tags = list[0].Tags[:1]
				case "身份变化":
					f.mismatch = true
				case "清单截断":
					return nil
				case "重复标识":
					return append(list, list[0])
				case "不合法标识":
					return append(list, snapshot{ID: "short"})
				}
				return list
			})
			require.True(t, res.Success)
			require.Equal(t, "failed", res.Retention)
			require.Empty(t, res.RemovedSnapshotIds)
		})
	}
}

func TestWorldBackupRetentionRejectsAmbiguousProof(t *testing.T) {
	for _, scenario := range []string{"重复清单", "重复新快照", "标签冲突"} {
		t.Run(scenario, func(t *testing.T) {
			f := setup(t)
			if scenario == "重复新快照" {
				f.req.KnownSnapshotIds = append(f.req.KnownSnapshotIds, newID)
			}
			res := f.backupWithInventory(func(_ int, list []snapshot) []snapshot {
				switch scenario {
				case "重复清单":
					return append(list, list[1])
				case "标签冲突":
					list[2].Tags = append(list[2].Tags, "jm-instance=another")
				}
				return list
			})
			require.Empty(t, f.forgot)
			require.Empty(t, res.RemovedSnapshotIds)
			if scenario != "标签冲突" {
				require.False(t, res.Success)
			}
		})
	}
}

func TestWorldBackupRetentionCombinesBatchChecks(t *testing.T) {
	f := setup(t)
	f.req.KnownSnapshotIds = []string{prevID}
	for i := 1; i <= 130; i++ {
		f.req.KnownSnapshotIds = append(f.req.KnownSnapshotIds, fmt.Sprintf("%064x", i))
	}
	res := f.backupWithInventory(func(_ int, list []snapshot) []snapshot {
		for _, id := range f.req.KnownSnapshotIds[1:] {
			if !slices.Contains(f.forgot, id) {
				list = append(list, snapshot{ID: id, Host: list[0].Host, Tags: list[0].Tags})
			}
		}
		return list
	})
	require.Equal(t, "succeeded", res.Retention)
	require.Equal(t, f.req.KnownSnapshotIds[1:], f.forgot)
	require.Equal(t, f.forgot, res.RemovedSnapshotIds)
	require.Equal(t, 2, countCommands(f.commands, "snapshots"))
}

func TestWorldBackupRetentionPartialFailure(t *testing.T) {
	f := setup(t)
	missing := strings.Repeat("0", 64)
	f.req.KnownSnapshotIds = []string{missing, prevID, oldID}
	f.req.KeepLast = 1
	res := create(context.Background(), f.req, f.dir, f.scratch, func() error { return nil }, func(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
		if args[0] == "forget" {
			f.forgot = append(f.forgot, oldID)
			return nil, errors.New("部分移除失败")
		}
		return f.run(ctx, dir, env, args...)
	})
	require.True(t, res.Success)
	require.Equal(t, "failed", res.Retention)
	require.ElementsMatch(t, []string{missing, oldID}, res.RemovedSnapshotIds)
}

func countCommands(commands []string, op string) int {
	n := 0
	for _, command := range commands {
		if command == op {
			n++
		}
	}
	return n
}
