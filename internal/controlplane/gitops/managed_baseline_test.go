package gitops

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestManagedBaselineTransition(t *testing.T) {
	for _, scenario := range []string{"success", "rewritten", "mismatch", "semantic-race", "stale-semantic", "other-user", "stale", "offline", "drift", "generation", "disk-race", "restart", "new-head", "missing", "busy", "desk", "entry-changed", "transaction", "production"} {
		t.Run(scenario, func(t *testing.T) {
			backend := scenario == "rewritten" || scenario == "mismatch" || scenario == "semantic-race" || scenario == "stale-semantic"
			role, platform := "proxy", "velocity"
			if backend {
				role, platform = "backend", "paper"
			}
			svc, ctx, in, git, root := instanceGitFixture(t, role)
			env := "test"
			if scenario == "production" {
				env = "prod"
			}
			in.Environment = env
			db := svc.db
			require.NoError(t, db.AutoMigrate(&model.DeliveryBatch{}, &model.DeliveryTarget{}, &model.ReleaseOperation{}))
			require.NoError(t, db.Model(&model.Instance{}).Where("id=?", in.InstanceID).Update("tags", `["environment:`+env+`","namespace:`+env+`","platform:`+platform+`"]`).Error)
			name := "velocity.toml"
			if backend {
				name = "server.properties"
			}
			nextRoot := strings.ReplaceAll(root, "sandbox", env)
			files := advancingReader{nextRoot + "instance.yaml": strings.ReplaceAll(git[root+"instance.yaml"], "sandbox", env), nextRoot + "files/" + name: git[root+"files/"+name]}
			svc.WithGitReader(files)
			live := files[nextRoot+"files/"+name]
			w := &samplingWorker{generation: importSum("generation"), files: map[string]string{name: live}}
			svc.pool.SetWorkerClientForTest("node-uuid", w)
			prepare := func() (uint, uint) {
				preview, e := svc.PreviewImport(ctx, 7, in)
				require.NoError(t, e)
				require.Len(t, preview.Entries, 1)
				entry := preview.Entries[0].ID
				_, e = svc.Confirm(ctx, 7, preview.ID, preview.Revision, []ImportSelection{{EntryID: entry, Selected: true}})
				require.NoError(t, e)
				return preview.ID, entry
			}
			b, id := prepare()
			prev, e := svc.AdoptManagedFile(ctx, 7, in.InstanceID, b, id, in.Revision)
			require.NoError(t, e)
			prior := ManagedFileBaseline{ID: prev.ID, EntryID: prev.EntryID, Commit: prev.SourceCommit, Hash: prev.ExpectedHash}
			in.Revision = strings.Repeat("c", 40)
			require.NoError(t, db.Model(&model.GitOpsSource{}).Where("id=1").Updates(map[string]any{"commit_sha": in.Revision, "tree_sha": strings.Repeat("d", 40), "state": "ready"}).Error)
			files[nextRoot+"files/"+name] = "show-max-players=51"
			if backend {
				files[nextRoot+"files/"+name] = "motd=next"
				live = "# generated\nmotd=local\n"
				if scenario == "mismatch" {
					live = "motd=modified"
				}
				w.files[name] = live
			}
			b, id = prepare()
			_, e = svc.AdoptManagedFile(ctx, 7, in.InstanceID, b, id, in.Revision)
			require.ErrorIs(t, e, ErrSourceChanged)
			actor := uint(7)
			switch scenario {
			case "stale":
				prior.EntryID++
			case "other-user":
				actor = 8
			case "drift":
				w.files[name] = "show-max-players=49"
			case "offline":
				svc.pool.Disconnect("node-uuid")
			case "missing":
				delete(w.files, name)
			case "desk":
				require.NoError(t, db.Create(&model.ReleaseOperation{InstanceID: in.InstanceID, State: "running"}).Error)
			case "busy":
				batch := model.DeliveryBatch{State: model.DeliveryBatchApplying}
				require.NoError(t, db.Create(&batch).Error)
				require.NoError(t, db.Create(&model.DeliveryTarget{BatchID: batch.ID, TargetID: in.InstanceID}).Error)
			case "transaction":
				require.NoError(t, db.Exec("CREATE TRIGGER refuse_refresh BEFORE UPDATE ON gitops_drift BEGIN SELECT RAISE(ABORT,'refuse'); END").Error)
			}
			w.calls.Store(0)
			w.reply = func(_ context.Context, req *workerpb.SampleGitOpsConfigRequest, resp *workerpb.SampleGitOpsConfigResponse) error {
				require.False(t, req.IncludeContent)
				if backend {
					resp.Files[0].SemanticSha256 = gitopsconfig.SemanticDigest(name, live)
					if w.calls.Load() > 1 && scenario == "semantic-race" {
						resp.Files[0].SemanticSha256 = ""
					}
					if w.calls.Load() > 1 && scenario == "stale-semantic" {
						return db.Model(&model.GitOpsDrift{}).Where("owner_id=0").Update("expected_semantic_hash", "").Error
					}
				}
				if w.calls.Load() == 1 {
					return nil
				}
				switch scenario {
				case "disk-race":
					resp.Files[0].Sha256 = importSum("concurrent")
				case "generation":
					resp.Generation = importSum("changed")
				case "restart":
					return db.Model(&model.Instance{}).Where("id=?", in.InstanceID).Update("lifecycle_revision", 19).Error
				case "new-head":
					return db.Model(&model.GitOpsSource{}).Where("id=1").Update("commit_sha", strings.Repeat("e", 40)).Error
				case "entry-changed":
					return db.Model(&model.GitOpsImportEntry{}).Where("id=?", id).Update("selected", false).Error
				}
				return nil
			}
			refresh := func() (ManagedFileResponse, error) {
				return svc.RefreshManagedFile(ctx, actor, in.InstanceID, b, id, in.Revision, prior)
			}
			next, e := refresh()
			want := prev
			if scenario == "success" || scenario == "rewritten" {
				require.NoError(t, e)
				require.Equal(t, prev.ID, next.ID)
				require.Equal(t, in.Revision, next.SourceCommit)
				require.Equal(t, importSum(files[nextRoot+"files/"+name]), next.ExpectedHash)
				require.Equal(t, live, w.files[name])
				_, e = refresh()
				require.ErrorIs(t, e, ErrSourceChanged)
				want = next
			} else if scenario == "transaction" {
				require.ErrorContains(t, e, "refuse")
			} else if scenario == "production" {
				require.ErrorIs(t, e, ErrInvalidRequest)
			} else if scenario == "offline" || scenario == "other-user" {
				require.Error(t, e)
			} else {
				require.ErrorIs(t, e, ErrSourceChanged)
			}
			got, e := svc.ListManagedFiles(ctx, in.InstanceID)
			require.NoError(t, e)
			require.Len(t, got, 1)
			require.Equal(t, want.ID, got[0].ID)
			require.Equal(t, want.EntryID, got[0].EntryID)
			require.Equal(t, want.ExpectedHash, got[0].ExpectedHash)
			var drift model.GitOpsDrift
			require.NoError(t, db.Where("owner_id=0").First(&drift).Error)
			require.Equal(t, want.SourceCommit, drift.SourceRevision)
			require.Equal(t, want.ExpectedHash, drift.ExpectedHash)
			require.Equal(t, DriftStateUnknown, drift.State)
		})
	}
}
