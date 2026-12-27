package gitops

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 只实现专用只读接口。回退至通用目录或文件接口都会使测试立即失败。
type samplingWorker struct {
	workerpb.WorkerServiceClient
	files      map[string]string
	generation string
	calls      atomic.Int32
	probe      atomic.Int32
	reply      func(context.Context, *workerpb.SampleGitOpsConfigRequest, *workerpb.SampleGitOpsConfigResponse) error
}

func (w *samplingWorker) SampleGitOpsConfig(ctx context.Context, req *workerpb.SampleGitOpsConfigRequest, _ ...grpc.CallOption) (*workerpb.SampleGitOpsConfigResponse, error) {
	w.calls.Add(1)
	if req.InstanceUuid == "" || req.AllowlistRevision != 1 {
		return nil, ErrInvalidRequest
	}
	out := &workerpb.SampleGitOpsConfigResponse{Generation: w.generation}
	if req.GenerationOnly {
		w.probe.Add(1)
	} else {
		for name, text := range w.files {
			if len(req.Paths) != 0 && !slices.Contains(req.Paths, name) {
				continue
			}
			file := &workerpb.GitOpsConfigFile{Path: name, SizeBytes: int64(len(text)), Sha256: importSum(text), ModTime: 123}
			if req.IncludeContent {
				file.Content = []byte(text)
			}
			out.Files = append(out.Files, file)
		}
	}
	if w.reply != nil {
		if err := w.reply(ctx, req, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func samplingFixture(t *testing.T) (*ImportDriftService, model.Instance, *samplingWorker) {
	t.Helper()
	db := importDriftDB(t)
	inst := importInstance(t, db)
	w := &samplingWorker{generation: importSum("generation"), files: map[string]string{importPath: "motd=sample-only"}}
	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest("node-uuid", w)
	return NewImportDriftService(db, nil, pool), inst, w
}

func samplingExpectation(t *testing.T, db *gorm.DB, id uint, name string) model.GitOpsDrift {
	t.Helper()
	row := model.GitOpsDrift{OwnerID: 7, InstanceID: id, Path: name, ExpectedHash: importSum("motd=sample-only"), SourceType: ImportSourceFlatGit, SourceRevision: importCommit, State: DriftStateUnknown, Reason: "not_sampled"}
	require.NoError(t, db.Create(&row).Error)
	return row
}

func samplingResult(t *testing.T, db *gorm.DB, row model.GitOpsDrift) model.GitOpsDrift {
	t.Helper()
	var got model.GitOpsDrift
	require.NoError(t, db.First(&got, row.ID).Error)
	require.Equal(t, row.ExpectedHash, got.ExpectedHash)
	require.Equal(t, row.SourceRevision, got.SourceRevision)
	return got
}

// TestSamplingCollectsOnlyApprovedText 同时校验读取范围、摘要和无正文的历史回查。
func TestSamplingCollectsOnlyApprovedText(t *testing.T) {
	s, inst, w := samplingFixture(t)
	w.files["config/engine/demo.yml"] = "enabled: true"
	w.reply = func(_ context.Context, in *workerpb.SampleGitOpsConfigRequest, _ *workerpb.SampleGitOpsConfigResponse) error {
		require.False(t, in.IncludeContent)
		require.Empty(t, in.Paths)
		require.Equal(t, inst.UUID, in.InstanceUuid)
		return nil
	}
	out, err := s.Collection(t.Context(), 7, []uint{inst.ID}, 1)
	require.NoError(t, err)
	require.Equal(t, "finished", out.State)
	require.True(t, out.Safety["contentOmitted"])
	require.True(t, out.Safety["readOnly"])
	require.Empty(t, out.TaskID)
	require.NotNil(t, out.FinishedAt)
	require.Len(t, out.Snapshots, 2)
	for i, name := range []string{"config/engine/demo.yml", importPath} {
		snap := out.Snapshots[i]
		require.Equal(t, name, snap.Path)
		require.Equal(t, importSum(w.files[name]), snap.SHA256)
		require.Equal(t, DriftStateChecked, snap.Status)
		require.False(t, snap.SampledAt.IsZero())
	}
	history, err := s.GetCollectionScoped(t.Context(), 7, out.ID, func(id uint) bool { return id == inst.ID })
	require.NoError(t, err)
	data, err := json.Marshal(history)
	require.NoError(t, err)
	require.NotContains(t, string(data), "sample-only")
	require.NotContains(t, string(data), "taskId")
	before := w.calls.Load()
	for _, name := range []string{"root.yml", "world/test.yml", "logs/chat.txt", "plugins/foo.yml", "config/archive.jar", "config/.env.yml", "config/secrets/key.yml", "config/world_nether/paper.yml", "config/players/name.json"} {
		_, err := s.readImportInstance(t.Context(), inst.ID, name)
		require.Error(t, err, name)
	}
	require.Equal(t, before, w.calls.Load())
	w.reply = func(_ context.Context, in *workerpb.SampleGitOpsConfigRequest, out *workerpb.SampleGitOpsConfigResponse) error {
		require.True(t, in.IncludeContent)
		require.Equal(t, []string{importPath}, in.Paths)
		out.Files[0].Content[0]++
		return nil
	}
	_, err = s.readImportInstance(t.Context(), inst.ID, importPath)
	require.ErrorIs(t, err, ErrSourceChanged)
}

// TestSamplingFailuresPersistClosedBatch 失败回执应可回查，且不能把先成功的文件当成整批成功。
func TestSamplingFailuresPersistClosedBatch(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*workerpb.SampleGitOpsConfigResponse) error
	}{
		{"无效摘要", func(r *workerpb.SampleGitOpsConfigResponse) error {
			r.Files[0].Sha256 = strings.Repeat("z", 64)
			return nil
		}},
		{"过大", func(r *workerpb.SampleGitOpsConfigResponse) error {
			r.Files[0].SizeBytes = importMaxFileBytes + 1
			return nil
		}},
		{"无代次", func(r *workerpb.SampleGitOpsConfigResponse) error { r.Generation = ""; return nil }},
		{"夹带正文", func(r *workerpb.SampleGitOpsConfigResponse) error {
			r.Files[0].Content = []byte("worker-private-detail")
			return nil
		}},
		{"读取错误", func(r *workerpb.SampleGitOpsConfigResponse) error { r.ErrorCode = "worker-private-detail"; return nil }},
		{"旧节点", func(*workerpb.SampleGitOpsConfigResponse) error {
			return status.Error(codes.Unimplemented, "worker-private-detail")
		}},
		{"超时", func(*workerpb.SampleGitOpsConfigResponse) error { return context.DeadlineExceeded }},
		{"采集变化", func(r *workerpb.SampleGitOpsConfigResponse) error { r.ErrorCode = "SOURCE_CHANGED"; return nil }},
		{"伪造条目", func(r *workerpb.SampleGitOpsConfigResponse) error {
			r.Files[0].Path = "config/../server.properties"
			return nil
		}},
		{"越出清单", func(r *workerpb.SampleGitOpsConfigResponse) error { r.Files[0].Path = "root.yml"; return nil }},
		{"重复条目", func(r *workerpb.SampleGitOpsConfigResponse) error { r.Files = append(r.Files, r.Files[0]); return nil }},
		{"无文件", func(r *workerpb.SampleGitOpsConfigResponse) error { r.Files = nil; return nil }},
		{"文件过多", func(r *workerpb.SampleGitOpsConfigResponse) error {
			for i := 0; i < importMaxFiles; i++ {
				r.Files = append(r.Files, &workerpb.GitOpsConfigFile{Path: fmt.Sprintf("config/%03d.yml", i), Sha256: importSum("")})
			}
			return nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, inst, w := samplingFixture(t)
			w.reply = func(_ context.Context, _ *workerpb.SampleGitOpsConfigRequest, out *workerpb.SampleGitOpsConfigResponse) error {
				return tc.change(out)
			}
			_, err := s.Collection(t.Context(), 7, []uint{inst.ID}, 1)
			require.Error(t, err)
			var row model.GitOpsCollection
			require.NoError(t, s.db.First(&row).Error)
			require.Equal(t, ImportStateFailed, row.State)
			require.NotNil(t, row.FinishedAt)
			require.Empty(t, row.TaskID)
			require.NotEmpty(t, row.ErrorCode)
			out, err := s.GetCollection(t.Context(), 7, row.ID)
			require.NoError(t, err)
			require.Equal(t, row.ErrorCode, out.ErrorCode)
			require.NotEmpty(t, out.Snapshots)
			for _, snap := range out.Snapshots {
				require.Equal(t, DriftStateUnknown, snap.Status)
				require.Empty(t, snap.SHA256)
			}
			data, err := json.Marshal(out)
			require.NoError(t, err)
			require.NotContains(t, string(data), "worker-private-detail")
		})
	}
}

// TestSamplingInvalidHistoricalDigest 旧记录不符合摘要契约时，既不沿用一致结论，也不把异常值当成正文返回。
func TestSamplingInvalidHistoricalDigest(t *testing.T) {
	s, inst, _ := samplingFixture(t)
	out, err := s.Collection(t.Context(), 7, []uint{inst.ID}, 1)
	require.NoError(t, err)
	require.NoError(t, s.db.Model(&model.GitOpsCollectionSnapshot{}).Where("collection_id = ?", out.ID).Update("sha256", "invalid-legacy-value").Error)
	history, err := s.GetCollection(t.Context(), 7, out.ID)
	require.NoError(t, err)
	require.Equal(t, DriftStateUnknown, history.Snapshots[0].Status)
	require.Empty(t, history.Snapshots[0].SHA256)
	row := samplingExpectation(t, s.db, inst.ID, importPath)
	_, err = s.SampleDrift(t.Context(), 7, inst.ID)
	require.NoError(t, err)
	require.NoError(t, s.db.Model(&row).Update("actual_hash", "invalid-legacy-value").Error)
	items, _, err := s.ListDrift(t.Context(), 7, inst.ID, "", "", "")
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, DriftStateUnknown, items[0].State)
	require.Empty(t, items[0].ActualHash)
}

// TestSamplingTargetLedgerAtomic 核验所有实例后，批次与目标必须同一事务写入。
func TestSamplingTargetLedgerAtomic(t *testing.T) {
	s, inst, w := samplingFixture(t)
	ids := []uint{inst.ID, 999}
	_, err := s.Collection(t.Context(), 7, ids, 1)
	require.ErrorIs(t, err, ErrNotFound)
	checkImportCount(t, s.db, 0, &model.GitOpsCollection{}, &model.GitOpsCollectionTarget{})
	require.Zero(t, w.calls.Load())
	other := model.Instance{ID: 999, NodeID: inst.NodeID, Name: "other"}
	require.NoError(t, s.db.Create(&other).Error)
	require.NoError(t, s.db.Exec("CREATE TRIGGER reject_target BEFORE INSERT ON gitops_collection_targets WHEN NEW.instance_id = 999 BEGIN SELECT RAISE(ABORT, 'target'); END").Error)
	_, err = s.Collection(t.Context(), 7, ids, 1)
	require.Error(t, err)
	checkImportCount(t, s.db, 0, &model.GitOpsCollection{}, &model.GitOpsCollectionTarget{})
	require.Zero(t, w.calls.Load())
	require.NoError(t, s.db.Exec("DROP TRIGGER reject_target").Error)
	s.pool.Disconnect("node-uuid")
	_, err = s.Collection(t.Context(), 7, ids, 1)
	require.ErrorIs(t, err, ErrWorkerUnavailable)
	var row model.GitOpsCollection
	require.NoError(t, s.db.First(&row).Error)
	require.Equal(t, joinIDs(ids), row.InstanceIDs)
	require.Equal(t, ImportStateFailed, row.State)
	checkImportCount(t, s.db, 2, &model.GitOpsCollectionTarget{}, &model.GitOpsCollectionSnapshot{})
}

// TestSamplingDoesNotHidePersistenceErrors 固定数据库拒绝路径，避免只在内存里返回成功。
func TestSamplingDoesNotHidePersistenceErrors(t *testing.T) {
	s, inst, _ := samplingFixture(t)
	require.NoError(t, s.db.Exec("CREATE TRIGGER reject_snapshot BEFORE INSERT ON gitops_collection_snapshots BEGIN SELECT RAISE(ABORT, 'snapshot'); END").Error)
	_, err := s.Collection(t.Context(), 7, []uint{inst.ID}, 1)
	require.Error(t, err)
	var batch model.GitOpsCollection
	require.NoError(t, s.db.First(&batch).Error)
	require.Equal(t, ImportStateFailed, batch.State)
	require.Equal(t, string(ErrInternal), batch.ErrorCode)
	samplingExpectation(t, s.db, inst.ID, importPath)
	require.NoError(t, s.db.Exec("CREATE TRIGGER reject_sample BEFORE UPDATE ON gitops_drift BEGIN SELECT RAISE(ABORT, 'sample'); END").Error)
	_, err = s.SampleDrift(t.Context(), 7, inst.ID)
	require.Error(t, err)
}

// TestSamplingExclusiveCancel 对同一实例的批量采集和手动采样共享执行权，取消之后必须可重新取得。
func TestSamplingExclusiveCancel(t *testing.T) {
	s, inst, w := samplingFixture(t)
	samplingExpectation(t, s.db, inst.ID, importPath)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var once atomic.Bool
	entered := make(chan struct{})
	w.reply = func(ctx context.Context, _ *workerpb.SampleGitOpsConfigRequest, _ *workerpb.SampleGitOpsConfigResponse) error {
		if once.CompareAndSwap(false, true) {
			close(entered)
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	done := make(chan error, 1)
	go func() { _, err := s.Collection(ctx, 7, []uint{inst.ID}, 1); done <- err }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("未开始读取")
	}
	_, err := s.Collection(t.Context(), 8, []uint{inst.ID}, 1)
	require.ErrorIs(t, err, ErrCollectionInProgress)
	_, err = s.SampleDrift(t.Context(), 7, inst.ID)
	require.ErrorIs(t, err, ErrCollectionInProgress)
	cancel()
	select {
	case err = <-done:
		require.Error(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("取消后未退出")
	}
	var row model.GitOpsCollection
	require.NoError(t, s.db.First(&row).Error)
	require.Equal(t, ImportStateFailed, row.State)
	require.NotNil(t, row.FinishedAt)
	_, err = s.Collection(t.Context(), 7, []uint{inst.ID}, 1)
	require.NoError(t, err)
}
