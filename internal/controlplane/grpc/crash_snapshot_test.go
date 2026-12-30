package grpc_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// newCrashSnapshotHandler 建 handler + 一个已注册节点及其上的一个实例（用例基座）。
func newCrashSnapshotHandler(t *testing.T) (*cpgrpc.ControlPlaneHandler, *gorm.DB, *model.Node, *model.Instance) {
	t.Helper()
	h, db, _ := newIdentityRegisterHandler(t)
	require.NoError(t, db.AutoMigrate(&model.Instance{}, &model.InstanceCrashSnapshot{}, &model.InstanceCrashStat{}))

	node := &model.Node{Name: "n1", Host: "10.0.0.1", Secret: "sec-1"}
	require.NoError(t, db.Create(node).Error)
	inst := &model.Instance{
		NodeID: node.ID, Name: "smp", Type: model.InstanceTypeGeneric,
		Role: model.InstanceRoleUniversal, ProcessType: model.ProcessTypeDirect,
		StartCommand: "java -jar s.jar",
	}
	require.NoError(t, db.Create(inst).Error)
	return h, db, node, inst
}

// crashCtx 直调 handler 时模拟「拦截器已认证」：把节点身份写入上下文。
func crashCtx(node *model.Node) context.Context {
	return cpgrpc.WithNodeIdentity(context.Background(), &cpgrpc.NodeIdentity{
		NodeID: node.ID, UUID: node.UUID, Name: node.Name,
	})
}

// crashReq 构造一条合法上报请求。
func crashReq(node *model.Node, inst *model.Instance, occurredAt time.Time, exitCode int32) *workerpb.ReportCrashSnapshotRequest {
	return &workerpb.ReportCrashSnapshotRequest{
		NodeUuid:         node.UUID,
		NodeSecret:       node.Secret,
		InstanceUuid:     inst.UUID,
		OccurredAtUnixMs: occurredAt.UnixMilli(),
		ExitCode:         exitCode,
		Signal:           "killed",
		DurationMs:       2500,
		TailOutput:       "Error: boom\n",
	}
}

// TestReportCrashSnapshot_Persists 上报落库：字段一一对应。
func TestReportCrashSnapshot_Persists(t *testing.T) {
	h, db, node, inst := newCrashSnapshotHandler(t)
	occurred := time.Now().Truncate(time.Millisecond)

	_, err := h.ReportCrashSnapshot(crashCtx(node), crashReq(node, inst, occurred, 1))
	require.NoError(t, err)

	var snaps []model.InstanceCrashSnapshot
	require.NoError(t, db.Where("instance_id = ?", inst.ID).Find(&snaps).Error)
	require.Len(t, snaps, 1)
	assert.Equal(t, 1, snaps[0].ExitCode)
	assert.Equal(t, "killed", snaps[0].Signal)
	assert.Equal(t, int64(2500), snaps[0].DurationMs)
	assert.Equal(t, "Error: boom\n", snaps[0].TailOutput)
	assert.Equal(t, occurred.UnixMilli(), snaps[0].OccurredAt.UnixMilli())
}

// TestReportCrashSnapshot_PrunesToFive 连崩 6 次只留最近 5 条（K=5 滚动修剪，spec §5）。
func TestReportCrashSnapshot_PrunesToFive(t *testing.T) {
	h, db, node, inst := newCrashSnapshotHandler(t)
	base := time.Now().Add(-time.Hour).Truncate(time.Millisecond)

	for i := 0; i < 6; i++ {
		_, err := h.ReportCrashSnapshot(crashCtx(node), crashReq(node, inst, base.Add(time.Duration(i)*time.Minute), int32(i)))
		require.NoError(t, err)
	}

	var snaps []model.InstanceCrashSnapshot
	require.NoError(t, db.Where("instance_id = ?", inst.ID).Order("occurred_at ASC").Find(&snaps).Error)
	require.Len(t, snaps, 5, "第 6 次上报后应只保留最近 5 条")
	// 最旧一条（exitCode=0，即第 1 次）被滚动删除，留下第 2~6 次。
	assert.Equal(t, 1, snaps[0].ExitCode, "最旧的第 1 条应被修剪")
	assert.Equal(t, 5, snaps[4].ExitCode)
}

// TestReportCrashSnapshot_AuthRejects 认证与归属校验：
// 无身份上下文 Unauthenticated（节点/secret 校验见 node_auth_test.go 的拦截器用例）、
// 他人实例 PermissionDenied、实例不存在 NotFound。
func TestReportCrashSnapshot_AuthRejects(t *testing.T) {
	h, db, node, inst := newCrashSnapshotHandler(t)

	// 无身份上下文（未经拦截器认证）。
	_, err := h.ReportCrashSnapshot(context.Background(), &workerpb.ReportCrashSnapshotRequest{InstanceUuid: inst.UUID})
	assert.Equal(t, codes.Unauthenticated, status.Code(err))

	// 实例不存在。
	req := crashReq(node, inst, time.Now(), 1)
	req.InstanceUuid = "no-such-instance"
	_, err = h.ReportCrashSnapshot(crashCtx(node), req)
	assert.Equal(t, codes.NotFound, status.Code(err))

	// 实例属于另一节点：节点只能上报自己的实例。
	other := &model.Node{Name: "n2", Host: "10.0.0.2", Secret: "sec-2"}
	require.NoError(t, db.Create(other).Error)
	req = crashReq(other, inst, time.Now(), 1)
	_, err = h.ReportCrashSnapshot(crashCtx(other), req)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))

	// 全部被拒后不应有任何落库。
	var count int64
	require.NoError(t, db.Model(&model.InstanceCrashSnapshot{}).Count(&count).Error)
	assert.Zero(t, count)
}

// TestReportCrashSnapshot_ClassifiesAndStats 入库时同步分类并 upsert 统计（§2.2）。
func TestReportCrashSnapshot_ClassifiesAndStats(t *testing.T) {
	h, db, node, inst := newCrashSnapshotHandler(t)
	req := crashReq(node, inst, time.Now(), 1)
	req.Signal = ""
	req.TailOutput = "java.lang.OutOfMemoryError: Java heap space\n\tat a.B.c(B.java:1)"

	_, err := h.ReportCrashSnapshot(crashCtx(node), req)
	require.NoError(t, err)

	var snap model.InstanceCrashSnapshot
	require.NoError(t, db.Where("instance_id = ?", inst.ID).First(&snap).Error)
	assert.Equal(t, "oom", snap.RootCause)
	assert.NotEmpty(t, snap.Signature)
	assert.NotEmpty(t, snap.Evidence)
	assert.GreaterOrEqual(t, snap.Confidence, 0.7)

	var stat model.InstanceCrashStat
	require.NoError(t, db.Where("instance_id = ?", inst.ID).First(&stat).Error)
	assert.Equal(t, 1, stat.Count)
	assert.Equal(t, "oom", stat.RootCause)
	assert.Equal(t, snap.Signature, stat.Signature)
}

// TestReportCrashSnapshot_TrendSurvivesPrune 趋势不受 K=5 裁剪影响（spec §4 验收 ④）。
func TestReportCrashSnapshot_TrendSurvivesPrune(t *testing.T) {
	// 崩溃统计按 UTC 自然日聚合。固定输入，覆盖裁剪恰好删掉前一天全部快照的情况。
	for _, tc := range []struct {
		name  string
		start time.Time
		want  map[string]int
	}{
		{"同一天", time.Date(2024, time.February, 29, 12, 0, 0, 0, time.UTC), map[string]int{"2024-02-29": 7}},
		{"跨午夜", time.Date(2024, time.February, 29, 23, 58, 0, 0, time.UTC), map[string]int{"2024-02-29": 2, "2024-03-01": 5}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, db, node, inst := newCrashSnapshotHandler(t)
			for i := 0; i < 7; i++ {
				req := crashReq(node, inst, tc.start.Add(time.Duration(i)*time.Minute), 1)
				req.Signal = ""
				req.TailOutput = "java.net.BindException: Address already in use"
				_, err := h.ReportCrashSnapshot(crashCtx(node), req)
				require.NoError(t, err)
			}

			var snaps []model.InstanceCrashSnapshot
			require.NoError(t, db.Where("instance_id = ?", inst.ID).Order("occurred_at ASC").Find(&snaps).Error)
			require.Len(t, snaps, 5, "快照仍按 K=5 裁剪")
			for i, snap := range snaps {
				assert.Equal(t, tc.start.Add(time.Duration(i+2)*time.Minute).UnixMilli(), snap.OccurredAt.UnixMilli())
			}

			var stats []model.InstanceCrashStat
			require.NoError(t, db.Where("instance_id = ?", inst.ID).Find(&stats).Error)
			require.Len(t, stats, len(tc.want))
			counts := make(map[string]int, len(stats))
			for _, stat := range stats {
				assert.Equal(t, "port_in_use", stat.RootCause)
				counts[stat.BucketDay] = stat.Count
			}
			assert.Equal(t, tc.want, counts, "每日统计应完整保留全部 7 次上报")
		})
	}
}

// TestReportCrashSnapshot_ClassifyFailureStillPersists m-8：分类/统计失败不得阻断崩溃现场落库。
//
// 缺陷现场：分类与统计在同一事务内且任一失败即 return → 事务回滚，现场（tail_output）
// 一起丢失并返回 Internal。崩溃现场稀缺且不可重放，为了趋势统计的一张表丢掉原始证据代价过大。
//
// 修复后的正确行为（比「整体降级为 unknown」更保守）：
//   - 上报成功（现场完整落库）；
//   - **分类结果照常写入**（分类是纯函数，不会失败）；
//   - 仅趋势统计未计入，可由 Reclassify 幂等补跑。
//
// 注入方式：删除统计表，使统计 upsert 失败。
func TestReportCrashSnapshot_ClassifyFailureStillPersists(t *testing.T) {
	h, db, node, inst := newCrashSnapshotHandler(t)
	require.NoError(t, db.Migrator().DropTable(&model.InstanceCrashStat{}))

	req := crashReq(node, inst, time.Now().Truncate(time.Millisecond), 1)
	req.TailOutput = "java.lang.OutOfMemoryError: Java heap space"
	_, err := h.ReportCrashSnapshot(crashCtx(node), req)
	require.NoError(t, err, "统计失败不得让上报整体失败（现场必须留下）")

	var snap model.InstanceCrashSnapshot
	require.NoError(t, db.Where("instance_id = ?", inst.ID).First(&snap).Error)
	assert.Equal(t, "java.lang.OutOfMemoryError: Java heap space", snap.TailOutput, "原始现场必须完整保留")
	assert.Equal(t, "oom", snap.RootCause, "分类是纯函数，其结果必须被保留（不该一并降级）")
	assert.NotEmpty(t, snap.Evidence, "证据行必须落库")
	assert.Greater(t, snap.Confidence, 0.0, "置信度必须落库")
}

func TestReportCrashSnapshotCgroupEvidence(t *testing.T) {
	h, db, node, inst := newCrashSnapshotHandler(t)
	req := crashReq(node, inst, time.Now(), -1)
	req.Signal = "killed"
	req.TailOutput = "[JM] cgroup v2 Out of memory，范围=实例，oom_kill=0→2，实例峰值=83886080 字节，硬限=83886080 字节"
	_, err := h.ReportCrashSnapshot(crashCtx(node), req)
	require.NoError(t, err)
	var snap model.InstanceCrashSnapshot
	require.NoError(t, db.Where("instance_id = ?", inst.ID).First(&snap).Error)
	require.Equal(t, "oom", snap.RootCause)
	require.GreaterOrEqual(t, snap.Confidence, 0.9)
	require.Contains(t, snap.Evidence, "oom_kill")
	var stat model.InstanceCrashStat
	require.NoError(t, db.Where("instance_id = ?", inst.ID).First(&stat).Error)
	require.Equal(t, 1, stat.Count)
}
