package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateTLSInstallDisabled(t *testing.T) {
	result, err := ValidateTLSInstall(TLSInstallOptions{}, false)
	require.NoError(t, err)
	require.False(t, result.Enabled)
}

func TestValidateTLSInstallRequiresServerMaterial(t *testing.T) {
	_, err := ValidateTLSInstall(TLSInstallOptions{Enabled: true}, true)
	require.Error(t, err)
	require.Contains(t, err.Error(), "cert_file")
}

func TestValidateTLSInstallRejectsUnreadableCA(t *testing.T) {
	_, err := ValidateTLSInstall(TLSInstallOptions{Enabled: true, CAFile: filepath.Join(t.TempDir(), "missing.pem")}, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "TLS CA")
}

func TestValidateTLSInstallBuildsBindingWithoutSecrets(t *testing.T) {
	ca := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(ca, []byte("not-a-certificate"), 0o600))
	_, err := ValidateTLSInstall(TLSInstallOptions{Enabled: true, ControlPlane: "panel.example.test:9100", CAFile: ca, ServerName: "panel.example.test"}, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "ca_file")
}

func TestValidateTLSInstallBuildsBindingWithSystemRoots(t *testing.T) {
	result, err := ValidateTLSInstall(TLSInstallOptions{Enabled: true, ControlPlane: "panel.example.test:9100", ServerName: "panel.example.test"}, false)
	require.NoError(t, err)
	require.NotNil(t, result.Binding)
	require.Equal(t, "panel.example.test:9100", result.Binding.ControlPlane)
	require.True(t, result.Binding.TLSEnabled)
}
