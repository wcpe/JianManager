package httpclient

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
)

func TestEgressRechecksPooledRequests(t *testing.T) {
	var calls atomic.Int32
	var deny, local atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(204) }))
	defer srv.Close()
	guard := NewGuard(GuardOptions{AllowInsecure: true, AllowPrivate: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}, Denied: deny.Load, LocalOnly: local.Load})
	client := guard.Client()
	defer client.CloseIdleConnections()
	for _, stopped := range []bool{false, true, false} {
		deny.Store(stopped)
		res, e := client.Get(srv.URL)
		if stopped {
			if !errors.Is(e, ErrBlockedTarget) {
				t.Fatal("reused connection was not denied")
			}
			continue
		}
		if e != nil {
			t.Fatal(e)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
		local.Store(true)
		if _, e = guard.ValidateBaseURL("https://service.example.test"); !errors.Is(e, ErrBlockedTarget) {
			t.Fatal("external service admitted")
		}
	}
	if calls.Load() != 2 {
		t.Fatal("unexpected delivery count")
	}
}
