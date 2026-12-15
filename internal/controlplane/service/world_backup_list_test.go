package service

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/proto/workerpb"
)

// worldRunJSON 只解码任务链接可见性所需字段，直接校验响应 JSON 的实际形状。
type worldRunJSON struct {
	TaskID    string `json:"taskId"`
	CreatedBy uint   `json:"createdBy"`
}

func decodeWorldRunPage(t *testing.T, page *WorldBackupRunPage) []worldRunJSON {
	t.Helper()
	raw, err := json.Marshal(page)
	require.NoError(t, err)
	var body struct {
		Items []worldRunJSON `json:"items"`
	}
	require.NoError(t, json.Unmarshal(raw, &body))
	return body.Items
}

// TestWorldBackupListRunsCarriesCreator 历史行的任务链接需要按发起人收敛：
// 非管理员只能查看自己发起的任务，因此响应条目必须带出对应任务的 createdBy，
// 且不影响既有分页与倒序。
func TestWorldBackupListRunsCarriesCreator(t *testing.T) {
	f := newWorldFixture(t)
	f.save(t)
	var calls atomic.Int32
	f.worker(func(context.Context, *workerpb.CreateWorldBackupRequest) (*workerpb.CreateWorldBackupResponse, error) {
		return worldReceipt(int(calls.Add(1))), nil
	})
	first, err := f.svc.Run(f.inst.ID, 42)
	require.NoError(t, err)
	firstRun := f.wait(t, first.TaskID)
	second, err := f.svc.Run(f.inst.ID, 99)
	require.NoError(t, err)
	secondRun := f.wait(t, second.TaskID)

	page, err := f.svc.ListRuns(f.inst.ID, 1, 10)
	require.NoError(t, err)
	require.Equal(t, int64(2), page.Total)
	items := decodeWorldRunPage(t, page)
	require.Len(t, items, 2)
	require.Equal(t, secondRun.TaskID, items[0].TaskID)
	require.EqualValues(t, 99, items[0].CreatedBy)
	require.Equal(t, firstRun.TaskID, items[1].TaskID)
	require.EqualValues(t, 42, items[1].CreatedBy)

	older, err := f.svc.ListRuns(f.inst.ID, 2, 1)
	require.NoError(t, err)
	olderItems := decodeWorldRunPage(t, older)
	require.Len(t, olderItems, 1)
	require.Equal(t, firstRun.TaskID, olderItems[0].TaskID)
	require.EqualValues(t, 42, olderItems[0].CreatedBy)
}
