package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseInstallCLIArgs(t *testing.T) {
	opts, err := parseInstallCLIArgs([]string{"worker", "--source", "/tmp/assets", "--dir", "/tmp/jm", "--name", "lobby", "--json"})
	require.NoError(t, err)
	assert.Equal(t, InstallWorker, opts.mode)
	assert.Equal(t, "/tmp/assets", opts.source)
	assert.Equal(t, "/tmp/jm", opts.destination)
	assert.Equal(t, "lobby", opts.worker)
	assert.True(t, opts.json)
}

func TestInstallSourceSelection(t *testing.T) {
	root := t.TempDir()
	opts, err := parseInstallCLIArgs([]string{"--dir", root})
	require.NoError(t, err)
	require.True(t, opts.online)
	for _, args := range [][]string{
		{"cp", "worker"}, {"--name", "bad/name"}, {"--online", "--source", root}, {"--source", root, "--version", "v1"}, {"--cp", "panel.example.com:9100"}, {"--ws-port", "-1"}, {"--worker", "first", "--name", "second"},
	} {
		_, err = parseInstallCLIArgs(append(args, "--dir", root))
		require.Error(t, err)
	}
}
func TestParseInstallCLIArgsTLS(t *testing.T) {
	opts, err := parseInstallCLIArgs([]string{"worker", "--source", "/tmp/assets", "--dir", "/tmp/jm", "--cp", "panel.example.test:9100", "--grpc-tls", "--grpc-tls-ca-file", "/tmp/ca.pem", "--grpc-tls-server-name", "panel.example.test"})
	require.NoError(t, err)
	require.True(t, opts.tls.Enabled)
	require.Equal(t, "panel.example.test:9100", opts.tls.ControlPlane)
	require.Equal(t, "/tmp/ca.pem", opts.tls.CAFile)
	require.Equal(t, "panel.example.test", opts.tls.ServerName)
}
