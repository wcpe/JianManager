package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// TestProvisionFailure_EntersDamagedWithSpec 搭建下载失败 → 实例进 DAMAGED、原因写「搭建未完成」、
// 搭建参数存 ProvisionSpec 供重建。
func TestProvisionFailure_EntersDamagedWithSpec(t *testing.T) {
	svc, taskSvc, node, done := newProvisionServerHarness(t, &failingDownloadWorker{})
	defer done()

	inst, taskID, err := svc.ProvisionServerAsync(context.Background(), ProvisionServerRequest{
		NodeID: node.ID, Name: "dmg", CoreType: "spongevanilla", MCVersion: "1.21.1", MemoryMb: 1024,
	}, 1)
	require.NoError(t, err)
	waitTaskTerminal(t, taskSvc, taskID)

	var got model.Instance
	require.NoError(t, svc.db.First(&got, inst.ID).Error)
	assert.Equal(t, model.InstanceStatusDamaged, got.Status, "搭建失败应进损毁态（非静默 STOPPED）")
	assert.Contains(t, got.StatusReason, "搭建未完成")
	assert.NotEmpty(t, got.ProvisionSpec, "搭建参数应存 ProvisionSpec 供重建复用")
}

// TestRebuildInstance_Guards 重建守卫：非损毁 / 损毁但无参数 分别拒绝。
func TestRebuildInstance_Guards(t *testing.T) {
	svc, _, node, done := newProvisionServerHarness(t, &fakeProvisionWorker{})
	defer done()

	stopped := &model.Instance{NodeID: node.ID, Name: "s", Type: model.InstanceTypeMinecraftJava, ProcessType: model.ProcessTypeDaemon, StartCommand: "x", Status: model.InstanceStatusStopped}
	require.NoError(t, svc.db.Create(stopped).Error)
	_, err := svc.RebuildInstance(context.Background(), stopped.ID, 1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "仅损毁", "非损毁实例不可重建")

	dmg := &model.Instance{NodeID: node.ID, Name: "d", Type: model.InstanceTypeMinecraftJava, ProcessType: model.ProcessTypeDaemon, StartCommand: "x", Status: model.InstanceStatusDamaged}
	require.NoError(t, svc.db.Create(dmg).Error)
	_, err = svc.RebuildInstance(context.Background(), dmg.ID, 1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "无可复用的搭建参数", "损毁但无参数不可重建")
}

// TestRebuildInstance_Succeeds 损毁实例换好 worker 后重建 → 复用参数重跑搭建成功 → STOPPED。
func TestRebuildInstance_Succeeds(t *testing.T) {
	svc, taskSvc, node, done := newProvisionServerHarness(t, &failingDownloadWorker{})
	defer done()

	// 先用下载失败 worker 造损毁。
	inst, taskID, err := svc.ProvisionServerAsync(context.Background(), ProvisionServerRequest{
		NodeID: node.ID, Name: "rb", CoreType: "spongevanilla", MCVersion: "1.21.1", MemoryMb: 1024,
	}, 1)
	require.NoError(t, err)
	waitTaskTerminal(t, taskSvc, taskID)
	var dmg model.Instance
	require.NoError(t, svc.db.First(&dmg, inst.ID).Error)
	require.Equal(t, model.InstanceStatusDamaged, dmg.Status)

	// 换成功 worker → 重建复用已存参数（无需重填）。
	svc.pool.SetWorkerClientForTest(node.UUID, &fakeProvisionWorker{})
	rbTaskID, err := svc.RebuildInstance(context.Background(), inst.ID, 1)
	require.NoError(t, err)
	waitTaskTerminal(t, taskSvc, rbTaskID)

	var rebuilt model.Instance
	require.NoError(t, svc.db.First(&rebuilt, inst.ID).Error)
	assert.Equal(t, model.InstanceStatusStopped, rebuilt.Status, "重建成功应回 STOPPED 可启动")
	assert.Empty(t, rebuilt.StatusReason, "重建成功应清空失败原因")
}

// TestStart_RejectsDamaged 损毁实例不可直接启动：Start 返回 *PreflightError，状态保持 DAMAGED。
func TestStart_RejectsDamaged(t *testing.T) {
	svc, _, _, inst := newPreflightFixture(t)
	require.NoError(t, svc.db.Model(inst).Update("status", model.InstanceStatusDamaged).Error)

	err := svc.Start(inst.ID)
	var pfErr *PreflightError
	require.ErrorAs(t, err, &pfErr)
	assert.Contains(t, pfErr.Reason, "损毁")

	got, err := svc.GetByID(inst.ID)
	require.NoError(t, err)
	assert.Equal(t, model.InstanceStatusDamaged, got.Status, "损毁实例启动被拦，状态不变")
}

// 纯服重建不能在核心装好后改为强装探针。首次安装和重建沿用同一份策略。
func TestRebuildInstanceHonorsProbeOptOut(t *testing.T) {
	svc, tasks, node, done := newProvisionServerHarness(t, &failingDownloadWorker{})
	defer done()
	disabled := false
	inst, job, err := svc.ProvisionServerAsync(context.Background(), ProvisionServerRequest{
		NodeID: node.ID, Name: "no-probe", CoreType: "spongevanilla", MCVersion: "1.21.1", MemoryMb: 512,
		InstallProbe: &disabled,
	}, 1)
	require.NoError(t, err)
	require.Equal(t, model.TaskStateFailed, waitTaskTerminal(t, tasks, job).State)
	worker := &fakeProvisionWorker{}
	svc.pool.SetWorkerClientForTest(node.UUID, worker)
	rebuild, err := svc.RebuildInstance(context.Background(), inst.ID, 1)
	require.NoError(t, err)
	result := waitTaskTerminal(t, tasks, rebuild)
	require.Equal(t, model.TaskStateSucceeded, result.State, result.Error)
	require.True(t, worker.probe == nil, "纯服重建不应下发探针")
	var current model.Instance
	require.NoError(t, svc.db.First(&current, inst.ID).Error)
	require.Equal(t, model.InstanceStatusStopped, current.Status)
	require.Empty(t, current.StatusReason)
}

func TestRebuildInstanceRejectsConflictingWork(t *testing.T) {
	svc, tasks, node, done := newProvisionServerHarness(t, &failingDownloadWorker{})
	defer done()
	inst, job, err := svc.ProvisionServerAsync(context.Background(), ProvisionServerRequest{
		NodeID: node.ID, Name: "work", CoreType: "spongevanilla", MCVersion: "1.21.1", MemoryMb: 512,
	}, 1)
	require.NoError(t, err)
	waitTaskTerminal(t, tasks, job)
	active := model.Task{TaskID: "in-progress", NodeID: node.ID, InstanceID: inst.ID, Kind: model.TaskKindProvision, State: model.TaskStateRunning}
	require.NoError(t, svc.db.Create(&active).Error)
	rebuild, err := svc.RebuildInstance(context.Background(), inst.ID, 1)
	if rebuild != "" {
		waitTaskTerminal(t, tasks, rebuild)
	}
	require.ErrorIs(t, err, ErrProvisionInFlight)
	require.Empty(t, rebuild)
	require.ErrorIs(t, svc.instance.Delete(inst.ID), ErrProvisionInFlight)
	var remaining model.Instance
	require.NoError(t, svc.db.First(&remaining, inst.ID).Error)
}

func TestRecoverInterruptedProvisionsKeepsSettledRecords(t *testing.T) {
	svc, _, node, done := newProvisionServerHarness(t, &fakeProvisionWorker{})
	defer done()
	var interrupted uint
	for _, item := range []struct {
		name   string
		state  model.InstanceStatus
		reason string
	}{
		{"setup", model.InstanceStatusStopped, "搭建中：下载"},
		{"retry", model.InstanceStatusDamaged, "重建中：下载"},
		{"settled", model.InstanceStatusStopped, ""},
		{"running", model.InstanceStatusRunning, ""},
	} {
		inst := model.Instance{NodeID: node.ID, Name: item.name, Status: item.state, StatusReason: item.reason, ProvisionSpec: "{}"}
		require.NoError(t, svc.db.Create(&inst).Error)
		if item.name == "retry" {
			interrupted = inst.ID
		}
	}
	require.NoError(t, svc.db.Create(&model.Task{TaskID: "lost", NodeID: node.ID, InstanceID: interrupted, Kind: model.TaskKindProvision, State: model.TaskStateRunning}).Error)
	for range 2 {
		require.NoError(t, RecoverInterruptedProvisions(svc.db))
	}
	var items []model.Instance
	require.NoError(t, svc.db.Order("id").Find(&items).Error)
	require.Len(t, items, 4)
	require.Equal(t, model.InstanceStatusDamaged, items[0].Status)
	require.Contains(t, items[1].StatusReason, "面板重启")
	require.Equal(t, model.InstanceStatusStopped, items[2].Status)
	require.Empty(t, items[2].StatusReason)
	require.Equal(t, model.InstanceStatusRunning, items[3].Status)
	require.NoError(t, ensureProvisionIdle(svc.db, interrupted))
	var task model.Task
	require.NoError(t, svc.db.Where("task_id = ?", "lost").First(&task).Error)
	require.Equal(t, model.TaskStateFailed, task.State)
}
