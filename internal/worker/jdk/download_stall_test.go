package jdk

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestWatchStall_CancelsOnNoProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		defer close(done)
		go watchStall(cancel, &progressWriter{}, downloadStallTimeout, stallCheckInterval, done)
		synctest.Wait()
		time.Sleep(downloadStallTimeout - time.Nanosecond)
		require.NoError(t, ctx.Err())
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		require.ErrorIs(t, ctx.Err(), context.Canceled)
	})
}

func TestWatchStall_NoCancelWhileProgressing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pw := &progressWriter{}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		defer close(done)
		go watchStall(cancel, pw, downloadStallTimeout, stallCheckInterval, done)
		synctest.Wait()
		// 用虚拟时钟跨过三个停滞周期，每次采样前都有新字节。
		for elapsed := time.Duration(0); elapsed < 3*downloadStallTimeout; elapsed += stallCheckInterval {
			pw.written.Add(1024)
			time.Sleep(stallCheckInterval)
			synctest.Wait()
			require.NoError(t, ctx.Err())
		}
		// 后续确实停滞时，计时从最后一次有进度的采样重新开始。
		time.Sleep(downloadStallTimeout - time.Nanosecond)
		require.NoError(t, ctx.Err())
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		require.ErrorIs(t, ctx.Err(), context.Canceled)
	})
}
