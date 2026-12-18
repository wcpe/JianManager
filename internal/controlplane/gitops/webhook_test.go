package gitops

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

// TestGitOpsDeliveryConcurrent 同一修订并发首次投递只能有一次登记成功。
func TestGitOpsDeliveryConcurrent(t *testing.T) {
	var window deliveryWindow
	var wg sync.WaitGroup
	var accepted atomic.Int32
	for range 64 {
		wg.Go(func() {
			if window.first(1, "concurrent") {
				accepted.Add(1)
			}
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, accepted.Load())
	require.True(t, window.first(2, "concurrent"))
	require.False(t, window.first(1, "concurrent"))
}

// TestGitOpsDeliveryCapacity 容量满时只淘汰最早登记的投递，重复投递不延长保留期。
func TestGitOpsDeliveryCapacity(t *testing.T) {
	var window deliveryWindow
	for id := range 4096 {
		require.True(t, window.first(1, strconv.Itoa(id)))
	}
	require.False(t, window.first(1, "0"))
	require.True(t, window.first(1, "4096"))
	require.False(t, window.first(1, "1"))
	require.False(t, window.first(1, "4096"))
	require.True(t, window.first(1, "0"))
	require.Len(t, window.seen, 4096)
	require.Len(t, window.queue, 4096)
}

// TestGitOpsDeliveryWake 覆盖在途和结束后的重投、更新绑定、到期和漏送后的轮询。
func TestGitOpsDeliveryWake(t *testing.T) {
	const key = "synthetic-signing-key"
	const payload = `{"repository":{"full_name":"TEAM/config"},"ref":"refs/heads/release/one"}`
	b := binding()
	b.WebhookEnv = "JM_GITOPS_WEBHOOK_TEST"
	b.PollSeconds = 3600
	t.Setenv(b.WebhookEnv, key)
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(payload))
	signature := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		db := testDB(t)
		var calls atomic.Int32
		blocked := make(chan struct{})
		s := start(db, func(req *http.Request) (*http.Response, error) {
			switch calls.Add(1) {
			case 2:
				select {
				case <-blocked:
				case <-req.Context().Done():
					return nil, req.Context().Err()
				}
			case 3:
				return version(b.Branch, "b"), nil
			}
			return version(b.Branch, "a"), nil
		})
		defer s.Close()
		post := func(delivery string) {
			ok, err := s.Webhook(ctx, "push", signature, delivery, strings.NewReader(payload))
			if err != nil || !ok {
				t.Errorf("有效投递未受理，结果 %v，错误 %v", ok, err)
			}
		}
		src, err := s.Save(ctx, b)
		require.NoError(t, err)
		synctest.Wait()
		require.EqualValues(t, 1, calls.Load())
		post("first")
		synctest.Wait()
		require.EqualValues(t, 2, calls.Load())
		var wg sync.WaitGroup
		for range 24 {
			wg.Go(func() { post("first") })
		}
		wg.Wait()
		close(blocked)
		synctest.Wait()
		require.EqualValues(t, 2, calls.Load())
		post("first")
		synctest.Wait()
		require.EqualValues(t, 2, calls.Load())
		time.Sleep(time.Hour)
		synctest.Wait()
		polled, err := s.Source(ctx)
		require.NoError(t, err)
		require.Equal(t, "poll", polled.Trigger)
		require.Equal(t, strings.Repeat("b", 40), polled.Commit)
		post("second")
		synctest.Wait()
		require.EqualValues(t, 4, calls.Load())
		_, err = s.Save(ctx, src.GitOpsBinding)
		require.NoError(t, err)
		synctest.Wait()
		post("first")
		synctest.Wait()
		require.EqualValues(t, 6, calls.Load())
		time.Sleep(24*time.Hour - time.Second)
		synctest.Wait()
		before := calls.Load()
		post("first")
		synctest.Wait()
		require.Equal(t, before, calls.Load())
		time.Sleep(time.Second)
		synctest.Wait()
		before = calls.Load()
		post("first")
		synctest.Wait()
		require.Equal(t, before+1, calls.Load())
	})
}
