package gitops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

type mockTransport func(*http.Request) (*http.Response, error)

func (m mockTransport) RoundTrip(r *http.Request) (*http.Response, error) { return m(r) }

func response(status int, payload string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(payload))}
}

func version(branch, digit string) *http.Response {
	return response(200, fmt.Sprintf(`{"name":%q,"commit":{"sha":%q,"commit":{"tree":{"sha":%q}}}}`, branch, strings.Repeat(digit, 40), strings.Repeat("e", 40)))
}

func binding() model.GitOpsBinding {
	return model.GitOpsBinding{Owner: "team", Repo: "config", Branch: "release/one", Enabled: true, PollSeconds: 30}
}

func testDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "gitops.db")), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	require.NoError(t, db.AutoMigrate(&model.GitOpsSource{}, &model.GitOpsObservation{}))
	return db
}

func start(db *gorm.DB, fn mockTransport) *Service {
	return New(db, func() *http.Client { return &http.Client{Transport: fn} })
}

func assertState(t *testing.T, s *Service, state string) *model.GitOpsSource {
	t.Helper()
	var out *model.GitOpsSource
	require.Eventually(t, func() bool {
		src, err := s.Source(t.Context())
		if err == nil && src != nil && src.State == state {
			out = src
			return true
		}
		return false
	}, 3*time.Second, 5*time.Millisecond, "期望状态 %s", state)
	return out
}

func observations(t *testing.T, db *gorm.DB, count int) {
	t.Helper()
	var n int64
	require.NoError(t, db.Model(&model.GitOpsObservation{}).Count(&n).Error)
	require.EqualValues(t, count, n)
}

// TestGitOpsCoalescing 并发手动请求只能排队一次，同一提交的反复检查不得增加观测。
func TestGitOpsCoalescing(t *testing.T) {
	db := testDB(t)
	var calls atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	s := start(db, func(r *http.Request) (*http.Response, error) {
		if calls.Add(1) == 1 {
			close(entered)
			select {
			case <-release:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		}
		return version("release/one", "a"), nil
	})
	defer s.Close()
	ctx := t.Context()
	got, err := s.Source(ctx)
	require.NoError(t, err)
	require.Nil(t, got)
	require.ErrorIs(t, s.Sync(ctx), ErrNotFound)
	first, err := s.Save(ctx, binding())
	require.NoError(t, err)
	require.EqualValues(t, 1, first.Revision)
	require.Equal(t, "pending", first.State)
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("绑定后没有自动检查")
	}
	_, err = s.Save(ctx, binding())
	require.ErrorIs(t, err, ErrSourceChanged)
	var tasks sync.WaitGroup
	for range 20 {
		tasks.Go(func() {
			if err := s.Sync(ctx); err != nil {
				t.Errorf("手动同步失败 %v", err)
			}
		})
	}
	tasks.Wait()
	require.EqualValues(t, 1, calls.Load())
	require.Equal(t, "binding", assertState(t, s, "syncing").Trigger)
	close(release)
	require.Eventually(t, func() bool { return calls.Load() >= 2 }, 3*time.Second, time.Millisecond)
	src := assertState(t, s, "ready")
	require.Equal(t, "manual", src.Trigger)
	require.Equal(t, strings.Repeat("a", 40), src.Commit)
	require.Equal(t, strings.Repeat("e", 40), src.Tree)
	require.NotNil(t, src.LastSuccessAt)
	require.NotNil(t, src.LastAttemptAt)
	require.EqualValues(t, 2, calls.Load())
	observations(t, db, 1)
}

// TestGitOpsBranchChangeAndFailure 检查失败保留最后的成功值，换分支后旧结果失效。
func TestGitOpsBranchChangeAndFailure(t *testing.T) {
	db := testDB(t)
	var calls atomic.Int32
	oldRequest, release := make(chan struct{}), make(chan struct{})
	s := start(db, func(r *http.Request) (*http.Response, error) {
		switch calls.Add(1) {
		case 1:
			return version("release/one", "a"), nil
		case 2:
			return nil, errors.New("模拟断网")
		case 3:
			close(oldRequest)
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return version("release/one", "b"), nil
		default:
			return version("Release/two", "c"), nil
		}
	})
	defer s.Close()
	ctx := t.Context()
	_, err := s.Save(ctx, binding())
	require.NoError(t, err)
	one := assertState(t, s, "ready")
	require.NoError(t, s.Sync(ctx))
	failed := assertState(t, s, "error")
	require.Equal(t, "GITHUB_UNAVAILABLE", failed.LastErrorCode)
	require.Equal(t, one.Commit, failed.Commit)
	require.Equal(t, one.Tree, failed.Tree)
	require.Equal(t, one.LastSuccessAt, failed.LastSuccessAt)
	require.NoError(t, s.Sync(ctx))
	select {
	case <-oldRequest:
	case <-time.After(2 * time.Second):
		t.Fatal("没有发起上游请求")
	}
	b := one.GitOpsBinding
	b.Branch = "Release/two"
	two, err := s.Save(ctx, b)
	require.NoError(t, err)
	require.Empty(t, two.Commit)
	require.Empty(t, two.Tree)
	require.Nil(t, two.LastSuccessAt)
	require.Nil(t, two.LastAttemptAt)
	_, err = s.Save(ctx, b)
	require.ErrorIs(t, err, ErrSourceChanged)
	close(release)
	next := assertState(t, s, "ready")
	require.EqualValues(t, 2, next.Revision)
	require.Equal(t, strings.Repeat("c", 40), next.Commit)
	observations(t, db, 2)
	b = next.GitOpsBinding
	b.Enabled = false
	stopped, err := s.Save(ctx, b)
	require.NoError(t, err)
	require.Equal(t, "disabled", stopped.State)
	require.ErrorIs(t, s.Sync(ctx), ErrSourceDisabled)
	require.Equal(t, next.Commit, stopped.Commit)
	b = stopped.GitOpsBinding
	b.Enabled = true
	b.Repo = "different"
	rebound, err := s.Save(ctx, b)
	require.NoError(t, err)
	require.Nil(t, rebound.LastSuccessAt)
	require.Empty(t, rebound.Commit)
	assertState(t, s, "ready")
	observations(t, db, 3)
}

// TestGitOpsPolling 用虚拟时钟验证漏通知补齐、限流等待、失败退避和停用。
func TestGitOpsPolling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := testDB(t)
		var calls atomic.Int32
		fn := func(*http.Request) (*http.Response, error) {
			switch calls.Add(1) {
			case 1:
				return version("release/one", "a"), nil
			case 2:
				return version("release/one", "b"), nil
			case 3:
				r := response(429, "限流")
				r.Header.Set("Retry-After", "180")
				return r, nil
			case 4:
				return response(503, "暂不可用"), nil
			default:
				return version("release/one", "c"), nil
			}
		}
		s := start(db, fn)
		defer func() { s.Close() }()
		advance := func(d time.Duration, want int32) {
			time.Sleep(d)
			synctest.Wait()
			require.Equal(t, want, calls.Load())
		}
		advance(2*time.Hour, 0)
		_, err := s.Save(t.Context(), binding())
		require.NoError(t, err)
		advance(0, 1)
		advance(29*time.Second, 1)
		advance(time.Second, 2)
		src, err := s.Source(t.Context())
		require.NoError(t, err)
		require.Equal(t, "poll", src.Trigger)
		require.Equal(t, strings.Repeat("b", 40), src.Commit)
		advance(30*time.Second, 3)
		limited, err := s.Source(t.Context())
		require.NoError(t, err)
		require.NotNil(t, limited.RetryAt)
		require.True(t, limited.RetryAt.Equal(time.Now().Add(180*time.Second)))
		s.Close()
		s = start(db, fn)
		advance(0, 3)
		restored, err := s.Source(t.Context())
		require.NoError(t, err)
		require.Equal(t, limited, restored)
		require.NoError(t, s.Sync(t.Context()))
		advance(179*time.Second, 3)
		advance(time.Second, 4)
		retried, err := s.Source(t.Context())
		require.NoError(t, err)
		require.Equal(t, "manual", retried.Trigger)
		require.Nil(t, retried.RetryAt)
		advance(30*time.Second, 4)
		advance(30*time.Second, 5)
		advance(30*time.Second, 6)
		b := src.GitOpsBinding
		b.Enabled = false
		_, err = s.Save(t.Context(), b)
		require.NoError(t, err)
		advance(2*time.Hour, 6)
		observations(t, db, 3)
	})
}

// TestGitOpsRestart 中断时取消请求，重启后重新读取绑定，分支删除时保留旧版本。
func TestGitOpsRestart(t *testing.T) {
	db := testDB(t)
	begun := make(chan struct{})
	s := start(db, func(r *http.Request) (*http.Response, error) {
		close(begun)
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	_, err := s.Save(t.Context(), binding())
	require.NoError(t, err)
	select {
	case <-begun:
	case <-time.After(2 * time.Second):
		t.Fatal("未开始同步")
	}
	s.Close()
	observations(t, db, 0)
	var calls atomic.Int32
	s = start(db, func(r *http.Request) (*http.Response, error) {
		if calls.Add(1) == 1 {
			return version("release/one", "9"), nil
		}
		return response(404, "已删除"), nil
	})
	defer func() { s.Close() }()
	one := assertState(t, s, "ready")
	require.Equal(t, "poll", one.Trigger)
	require.NoError(t, s.Sync(context.Background()))
	failed := assertState(t, s, "error")
	require.Equal(t, "BRANCH_NOT_FOUND", failed.LastErrorCode)
	require.Equal(t, "manual", failed.Trigger)
	require.Equal(t, one.Commit, failed.Commit)
	s.Close()
	// 重启的首次读取是新的轮询。历史手动检查的访问原因不能沿用到新请求上。
	s = start(db, func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return version("release/one", "9"), nil
	})
	restored := assertState(t, s, "ready")
	require.Equal(t, "poll", restored.Trigger)
	require.Equal(t, one.Commit, restored.Commit)
	require.EqualValues(t, 3, calls.Load())
	observations(t, db, 1)
}
