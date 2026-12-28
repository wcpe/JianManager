package grpc

import (
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
)

// TestEvidenceReconcileDispatcher_PerNodeSingleFlightF10：同节点在飞时的重复派发被跳过，
// 不同节点互不影响。
func TestEvidenceReconcileDispatcher_PerNodeSingleFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := NewEvidenceReconcileDispatcher()
		release := make(chan struct{})
		done := make(chan struct{}, 4)
		var calls int32
		task := func() {
			atomic.AddInt32(&calls, 1)
			done <- struct{}{}
			<-release
		}

		d.Dispatch("n1", task) // 执行
		<-done
		d.Dispatch("n1", task) // 同节点在飞 → 跳过
		d.Dispatch("n2", task) // 不同节点 → 执行
		<-done
		synctest.Wait()
		require.Equal(t, int32(2), atomic.LoadInt32(&calls), "同节点单飞，异节点不受影响")
		close(release)

		synctest.Wait()
		require.Empty(t, d.inflight)
		// 在飞清空后，同一节点应能发起下一次任务。
		d.Dispatch("n1", func() { atomic.AddInt32(&calls, 1) })
		synctest.Wait()
		require.Equal(t, int32(3), atomic.LoadInt32(&calls))
		require.Empty(t, d.inflight)
	})
}

// TestEvidenceReconcileDispatcher_Noop 空节点、空任务和未装配的派发器均不执行回调。
func TestEvidenceReconcileDispatcher_Noop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := NewEvidenceReconcileDispatcher()
		var calls atomic.Int32
		task := func() { calls.Add(1) }
		d.Dispatch("", task)
		d.Dispatch("n", nil)
		var nilD *evidenceReconcileDispatcher
		nilD.Dispatch("n", task)
		synctest.Wait()
		require.Zero(t, calls.Load())
		require.Empty(t, d.inflight)
	})
}
