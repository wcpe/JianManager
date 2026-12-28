package jdk

import (
	"context"
	"errors"
	"fmt"
	"net"

	"testing"
)

func TestIsNetworkError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"TLS 握手超时", errors.New(`Get "https://x": net/http: TLS handshake timeout`), true},
		{"i/o timeout", fmt.Errorf("dial: %w", errors.New("read tcp: i/o timeout")), true},
		{"连接被拒", errors.New("dial tcp 192.0.2.1:443: connect: connection refused"), true},
		{"DNS 失败", &net.DNSError{Err: "no such host", Name: "x"}, true},
		{"context 超时", context.DeadlineExceeded, true},
		{"强制停止取消", context.Canceled, false},
		{"归档损坏(本地类)", errors.New("已下载但未找到 bin/java，JDK 可能不完整"), false},
		{"目标已存在(本地类)", errors.New("目标目录已存在: /x"), false},
		{"nil", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := isNetworkError(c.err); got != c.want {
				t.Fatalf("isNetworkError(%v)=%v want %v", c.err, got, c.want)
			}
		})
	}
}

func TestAnnotateDownloadError(t *testing.T) {
	original := errors.New("下载失败: net/http: TLS handshake timeout")
	annotated := annotateDownloadError(original)
	if !errors.Is(annotated, original) || annotated.Error() != original.Error()+networkHint {
		t.Fatalf("应保留原错误并追加网络引导: %v", annotated)
	}
	for _, err := range []error{nil, errors.New("已下载但未找到 bin/java"), fmt.Errorf("查询已停止: %w", context.Canceled), &downloadStallError{}} {
		if got := annotateDownloadError(err); got != err {
			t.Fatalf("本地错误、取消或已带引导的错误不应被改写: %v", got)
		}
	}
}
