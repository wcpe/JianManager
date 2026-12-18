package service

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/proto/workerpb"
)

// TestWorldBackupDispatchClosedChannelIsNodeOffline 锁定隧道库在通道关闭时返回的
// 普通错误（非 gRPC status）必须归类为节点离线，而不是内部错误：
// 重连交叠窗口内旧通道可能刚关闭，任务失败原因应提示节点不可达。
func TestWorldBackupDispatchClosedChannelIsNodeOffline(t *testing.T) {
	f := newWorldFixture(t)
	f.save(t)
	f.worker(func(context.Context, *workerpb.CreateWorldBackupRequest) (*workerpb.CreateWorldBackupResponse, error) {
		return nil, errors.New("channel is closed")
	})

	run := f.run(t)
	require.Equal(t, "NODE_OFFLINE", run.ErrorCode)
	require.Equal(t, "failed", run.State)
}
