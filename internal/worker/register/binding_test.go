package register

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/platform/grpctransport"
)

func TestBindingRoundTripAndValidate(t *testing.T) {
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.pem")
	require.NoError(t, os.WriteFile(ca, testCAPEM(t), 0o600))
	cfg := grpctransport.ClientTLS{Enabled: true, CAFile: ca, ServerName: "panel.example.test"}
	binding, err := NewBinding("Panel.Example.Test:9100", cfg)
	require.NoError(t, err)
	require.Equal(t, "panel.example.test:9100", binding.ControlPlane)
	require.NotEmpty(t, binding.CAFingerprint)
	require.NoError(t, SaveBinding(dir, binding))
	loaded, err := LoadBinding(dir)
	require.NoError(t, err)
	require.NotNil(t, loaded)
	require.NoError(t, loaded.ValidateCurrent("panel.example.test:9100", cfg))
	require.Error(t, loaded.ValidateCurrent("other.example.test:9100", cfg))
}

func TestBindingRejectsTLSCAChange(t *testing.T) {
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.pem")
	require.NoError(t, os.WriteFile(ca, testCAPEM(t), 0o600))
	cfg := grpctransport.ClientTLS{Enabled: true, CAFile: ca, ServerName: "panel.example.test"}
	binding, err := NewBinding("panel.example.test:9100", cfg)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(ca, append(testCAPEM(t), []byte("changed")...), 0o600))
	require.Error(t, binding.ValidateCurrent("panel.example.test:9100", cfg))
}

func testCAPEM(t *testing.T) []byte {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer server.Close()
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
}
