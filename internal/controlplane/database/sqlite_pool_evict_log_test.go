package database

import (
	"context"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/testutil/logcapture"
)

// TestEvictLogRateLimited 守护 CP-9：驱逐计数逐次累加，但 Error 级告警按窗口频控。
//
// 修复前毒化连接被 database/sql 反复 putConn/重试时，每次回池都打一条 unconditional
// slog.Error ⇒ 压力下刷屏。计数语义不变（累计真源），告警首条必打、窗口内合并、超窗再打。
func TestEvictLogRateLimited(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		capture := logcapture.New(slog.LevelError)
		g := &sqliteTxGuard{logger: slog.New(capture)}
		require.True(t, g.logEvictionRateLimited("first", "stage", stagePoolPut))
		for range 50 {
			require.False(t, g.logEvictionRateLimited("burst", "stage", stagePoolPut))
		}
		time.Sleep(evictLogMinInterval - time.Nanosecond)
		require.False(t, g.logEvictionRateLimited("before"))
		require.Len(t, capture.Records(), 1)
		time.Sleep(time.Nanosecond)
		require.True(t, g.logEvictionRateLimited("after", "stage", stageSessionReset))
		rows := capture.Records()
		require.Len(t, rows, 2)
		require.EqualValues(t, stageSessionReset, logcapture.Attrs(rows[1])["stage"])
	})
}

// TestGuardConnEvictedCountingUnchanged 守护 CP-9 的另一半：频控只影响打印，
// evictedConns 计数仍逐次累加（它是累计真源，必须精确）。
func TestGuardConnEvictedCountingUnchanged(t *testing.T) {
	capture := logcapture.New(slog.LevelError)
	g := &sqliteTxGuard{logger: slog.New(capture)}
	c := &guardConn{guard: g}
	c.txOpen.Store(true)

	// 连续 5 次毒化回池（模拟反复 putConn/重试）。
	for i := 0; i < 5; i++ {
		require.False(t, c.IsValid())
	}
	require.Equal(t, int64(5), g.evictedConns.Load(), "计数必须逐次累加，不得因频控丢失")
	require.Zero(t, g.dirtyRollbacks.Load(), "回池路径不应推进 dirty 回滚计数（那是 ResetSession 的职责）")

	// ResetSession 入口同样计数。
	require.Error(t, c.ResetSession(context.Background()))
	require.Equal(t, int64(6), g.evictedConns.Load())

	// 计数全量保留的前提下，Error 级日志仍被频控住。
	require.Len(t, capture.Records(), 1, "计数保留与频控必须同时成立")
}
