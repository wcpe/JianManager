package jdk

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

// 在给定阶段停住请求，等待用户或看门狗主动取消。测试用虚拟时钟推进。
type pausedDownload struct {
	body bool
	stop context.CancelFunc
}

func (p pausedDownload) RoundTrip(req *http.Request) (*http.Response, error) {
	if p.stop != nil {
		p.stop()
	}
	if !p.body {
		<-req.Context().Done()
		return nil, req.Context().Err()
	}
	body := io.MultiReader(bytes.NewReader(make([]byte, 1024)), stalledReader{req.Context()})
	return &http.Response{StatusCode: http.StatusOK, Request: req, ContentLength: 4096, Body: io.NopCloser(body)}, nil
}

type stalledReader struct{ ctx context.Context }

func (r stalledReader) Read([]byte) (int, error) {
	<-r.ctx.Done()
	return 0, r.ctx.Err()
}

func TestDownload_StallCancelClassifiedAsNetwork(t *testing.T) {
	for _, tc := range []struct {
		name string
		body bool
	}{{"等待响应头", false}, {"收到部分响应体", true}} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := &http.Client{Transport: pausedDownload{body: tc.body}}
				var progress []int
				record := func(percent int, _ string) { progress = append(progress, percent) }
				err := downloadAndExtractStallParams(t.Context(), client, "https://jdk.example.test", "", record, downloadStallTimeout, stallCheckInterval)
				var stall *downloadStallError
				require.ErrorAs(t, err, &stall)
				require.Equal(t, downloadStallTimeout, stall.after)
				require.ErrorIs(t, err, context.Canceled)
				require.True(t, isNetworkError(err))
				require.EqualError(t, err, "下载停滞已中断：连续 "+downloadStallTimeout.String()+" 无字节进展，疑似下载流被掐断/代理断流: "+context.Canceled.Error()+networkHint)
				if tc.body {
					require.Equal(t, []int{25}, progress)
				} else {
					require.Empty(t, progress)
				}
			})
		})
	}
}

func TestDownload_CancelBeforeHeaders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		client := &http.Client{Transport: pausedDownload{stop: cancel}}
		err := downloadAndExtractStallParams(ctx, client, "https://jdk.example.test", "", nil, downloadStallTimeout, stallCheckInterval)
		require.ErrorIs(t, err, context.Canceled)
		require.False(t, isNetworkError(err))
		var requestErr *url.Error
		require.ErrorAs(t, err, &requestErr)
		require.EqualError(t, err, "下载失败: "+requestErr.Error())
	})
}

// 用真实连接收到第一段内容后主动取消，不靠等待猜测请求是否已建立。
func TestDownload_UserCancelNotMisclassified(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "4096")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(make([]byte, 1024))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var progress int
	stop := func(percent int, _ string) {
		progress = percent
		cancel()
	}
	err := downloadAndExtractStallParams(ctx, srv.Client(), srv.URL, t.TempDir(), stop,
		downloadStallTimeout, stallCheckInterval)
	require.Greater(t, progress, 0)
	require.False(t, isNetworkError(err))
	require.ErrorIs(t, err, context.Canceled)
	require.EqualError(t, err, "写入临时文件失败: "+context.Canceled.Error())
}

func TestDownload_CancelSourceLookup(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client := &http.Client{Transport: pausedDownload{stop: cancel}}
	_, err := foojayFetch(ctx, client, "https://jdk.example.test")
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, isNetworkError(err))
	var requestErr *url.Error
	require.ErrorAs(t, err, &requestErr)
	require.EqualError(t, err, "foojay 查询失败: "+requestErr.Error())
}

// 元数据请求没有归档进度，使用独立上限，任务本身的更短时限仍优先。
func TestMetadataLookupBudget(t *testing.T) {
	for _, tc := range []struct {
		vendor          string
		budget, elapsed time.Duration
	}{
		{"Zulu", 2 * downloadStallTimeout, downloadStallTimeout},
		{"Liberica", 2 * downloadStallTimeout, downloadStallTimeout},
		{"Temurin", time.Second, time.Second},
	} {
		t.Run(tc.vendor, func(t *testing.T) {
			t.Setenv("JIANMANAGER_JDK_FOOJAY_BASE", "https://jdk.example.test")
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), tc.budget)
				defer cancel()
				client := &http.Client{Transport: pausedDownload{}}
				version := ""
				if tc.vendor == "Temurin" {
					version = "21.0.1"
				}
				started := time.Now()
				_, err := buildDownloadURLV(ctx, client, tc.vendor, 21, version, "x64", "https://mirror.example.test")
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.Equal(t, tc.elapsed, time.Since(started))
			})
		})
	}
}
