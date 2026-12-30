package topology

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRuntimeNamespaceAndProjection(t *testing.T) {
	for _, tt := range []struct {
		body  string
		valid bool
	}{
		{`{"namespace":"test","nodes":[],"edges":[]}`, true},
		{`{"namespace":"other","nodes":[],"edges":[]}`, false},
		{`{"namespace":"test"}`, false},
		{`{"namespace":"test","nodes":[{"serverId":"a","role":"bukkit","status":"online"},{"serverId":"a","role":"bukkit","status":"online"}],"edges":[]}`, false},
		{`{"namespace":"test","nodes":[],"edges":[{"source":"a","target":"b"}]}`, false},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.URL.RequestURI() != "/admin/v1/topology?namespace=test" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(tt.body))
		}))
		c, err := NewClient(server.URL, "bk_test", server.Client)
		require.NoError(t, err)
		_, err = c.Runtime(t.Context(), "test")
		server.Close()
		if tt.valid {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, ErrDrift)
		}
	}
}
