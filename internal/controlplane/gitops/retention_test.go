package gitops

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// TestGitOpsObservationRetention 模拟已有积压和回到早期版本，保留中的首次观测时间必须稳定。
func TestGitOpsObservationRetention(t *testing.T) {
	const capacity, batch = 4096, 64
	ctx := t.Context()
	db := testDB(t)
	r := repository{db}
	b := binding()
	b.Owner, b.Repo = "Team", "Config"
	source, err := r.save(ctx, b)
	require.NoError(t, err)
	b = source.GitOpsBinding
	first := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second)
	rows := make([]model.GitOpsObservation, capacity+batch+2)
	for i := range rows {
		branch := b.Branch
		if i%2 == 1 {
			branch = "Release/one"
		}
		rows[i] = model.GitOpsObservation{
			Owner: "team", Repo: "config", Branch: branch, BranchDigest: model.IdentityDigest(branch),
			Commit: fmt.Sprintf("%040x", i/2+1), Tree: strings.Repeat("e", 40), ObservedAt: first.Add(time.Duration(i) * time.Second),
		}
	}
	require.NoError(t, db.CreateInBatches(&rows, 100).Error)
	old := revision{rows[0].Commit, rows[0].Tree}
	stale := b
	stale.Revision--
	require.NoError(t, r.succeed(ctx, stale, old))
	observations(t, db, len(rows))
	require.NoError(t, r.succeed(ctx, b, old))
	observations(t, db, len(rows)-batch)
	started, err := r.begin(ctx, b.Revision, "manual")
	require.NoError(t, err)
	require.True(t, started)
	require.NoError(t, r.fail(ctx, b.Revision, errUnavailable, nil))
	observations(t, db, len(rows)-batch)
	require.NoError(t, r.succeed(ctx, b, old))
	observations(t, db, capacity)
	var kept []uint64
	require.NoError(t, db.Model(&model.GitOpsObservation{}).Order("id ASC").Pluck("id", &kept).Error)
	require.Equal(t, rows[0].ID, kept[0])
	require.Equal(t, rows[len(rows)-capacity+1].ID, kept[1])
	require.Equal(t, rows[len(rows)-1].ID, kept[len(kept)-1])
	var pinned model.GitOpsObservation
	require.NoError(t, db.Take(&pinned, rows[0].ID).Error)
	require.True(t, first.Equal(pinned.ObservedAt))

	// 容量满后，新增版本可替换旧的受保护行，淘汰后再见到时重新记时。
	latest := revision{strings.Repeat("f", 40), old.tree}
	require.NoError(t, r.succeed(ctx, b, latest))
	observations(t, db, capacity)
	require.NoError(t, r.succeed(ctx, b, old))
	observations(t, db, capacity)
	var returned model.GitOpsObservation
	require.NoError(t, db.Where("commit_sha = ? AND branch_digest = ?", old.commit, rows[0].BranchDigest).Take(&returned).Error)
	require.Greater(t, returned.ID, rows[len(rows)-1].ID)
	require.True(t, returned.ObservedAt.After(first))
}

// TestGitOpsRetentionRollback 清理失败时本轮成功值和新增观测一起回滚，保留原成功值。
func TestGitOpsRetentionRollback(t *testing.T) {
	db := testDB(t)
	r := repository{db}
	ctx := t.Context()
	src, err := r.save(ctx, binding())
	require.NoError(t, err)
	old := revision{strings.Repeat("e", 40), strings.Repeat("f", 40)}
	require.NoError(t, r.succeed(ctx, src.GitOpsBinding, old))
	// 构造历史积压后再提交新观测，确保发生一次真实裁剪。
	require.NoError(t, db.Exec(`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n < 4095)
		INSERT INTO gitops_observations(owner, repo, branch, branch_digest, commit_sha, tree_sha, observed_at)
		SELECT owner, repo, branch, branch_digest, printf('%040x', n), tree_sha, observed_at FROM gitops_observations, seq`).Error)
	require.NoError(t, db.Exec(`CREATE TRIGGER reject_prune BEFORE DELETE ON gitops_observations BEGIN SELECT RAISE(ABORT, '禁止清理'); END`).Error)
	require.Error(t, r.succeed(ctx, src.GitOpsBinding, revision{strings.Repeat("a", 40), old.tree}))
	current, err := r.source(ctx)
	require.NoError(t, err)
	require.Equal(t, old.commit, current.Commit)
	observations(t, db, 4096)
}
