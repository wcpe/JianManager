package service

import (
	"context"
	"maps"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// cacheHitProvisionWorker 核心缓存命中的 worker 替身：记录请求并回 cache_hit。
type cacheHitProvisionWorker struct {
	fakeProvisionWorker
	download *workerpb.DownloadCoreRequest
}

func (f *cacheHitProvisionWorker) DownloadCore(_ context.Context, in *workerpb.DownloadCoreRequest, _ ...grpc.CallOption) (*workerpb.DownloadCoreResponse, error) {
	f.download = in
	return &workerpb.DownloadCoreResponse{Success: true, Size: 47 << 20, CacheHit: true}, nil
}

// TestProvisionServerAsync_CacheHitStage 缓存命中链路：
// ① DownloadCore 请求携带组合缓存键成分（CoreType/McVersion/Build，latest 已在 CP 解析为具体构建）；
// ② worker 回 cache_hit 时任务 stage 轨迹出现「缓存命中」文案（与「下载」区分）。
func TestProvisionServerAsync_CacheHitStage(t *testing.T) {
	worker := &cacheHitProvisionWorker{}
	svc, taskSvc, node, done := newProvisionServerHarness(t, worker)
	defer done()
	stages := observeTaskStages(t, taskSvc)

	_, taskID, err := svc.ProvisionServerAsync(context.Background(), ProvisionServerRequest{
		NodeID: node.ID, Name: "cache-hit", CoreType: "spongevanilla", MCVersion: "1.21.1", MemoryMb: 1024,
	}, 1)
	require.NoError(t, err)

	task := waitTaskTerminal(t, taskSvc, taskID)
	require.Equal(t, model.TaskStateSucceeded, task.State)

	// ① 组合键成分已下发（假源仅有 1.21.1-12.0.4-RC2665 → build 2665）。
	require.NotNil(t, worker.download)
	require.Equal(t, "spongevanilla", worker.download.CoreType)
	require.Equal(t, "1.21.1", worker.download.McVersion)
	require.Equal(t, int32(2665), worker.download.Build)

	require.Equal(t, stageCoreCached, stages()[60])

}

// TestProvisionServerAsync_DownloadStage 未命中链路（对照）：worker 未回 cache_hit 时
// stage 轨迹是「下载核心…下载完成」，不得出现「缓存命中」。
func TestProvisionServerAsync_DownloadStage(t *testing.T) {
	svc, taskSvc, node, done := newProvisionServerHarness(t, &fakeProvisionWorker{})
	defer done()
	stages := observeTaskStages(t, taskSvc)

	_, taskID, err := svc.ProvisionServerAsync(context.Background(), ProvisionServerRequest{
		NodeID: node.ID, Name: "cache-miss", CoreType: "spongevanilla", MCVersion: "1.21.1", MemoryMb: 1024,
	}, 1)
	require.NoError(t, err)

	task := waitTaskTerminal(t, taskSvc, taskID)
	require.Equal(t, model.TaskStateSucceeded, task.State)

	progress := stages()
	require.NotEmpty(t, progress[10])
	require.Equal(t, stageCoreDownloaded, progress[60])
}

// 只观察当前用例独享的 GORM 实例。捕获发送给任务中心的进度和状态值，
// 不读取 TaskLog、不匹配日志文本，也不触碰全局回调。
func observeTaskStages(t *testing.T, tasks *TaskService) func() map[int]string {
	t.Helper()
	var mu sync.Mutex
	stages := make(map[int]string)
	require.NoError(t, tasks.db.Callback().Update().After("gorm:update").Register("test:task_progress", func(tx *gorm.DB) {
		if tx.Error != nil || tx.RowsAffected == 0 {
			return
		}
		if _, ok := tx.Statement.Model.(*model.Task); !ok {
			return
		}
		values, ok := tx.Statement.Dest.(map[string]any)
		if !ok {
			return
		}
		progress, ok := values["progress"].(int)
		detail, isStage := values["detail"].(string)
		if ok && isStage {
			mu.Lock()
			stages[progress] = detail
			mu.Unlock()
		}
	}))
	return func() map[int]string {
		mu.Lock()
		defer mu.Unlock()
		return maps.Clone(stages)
	}
}
