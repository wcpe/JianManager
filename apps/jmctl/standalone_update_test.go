package main

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestStandaloneUpdateDoesNotUpgradeDeployment(t *testing.T) {
	t.Setenv("JIANMANAGER_CLI_SOURCE", "npm")
	require.Equal(t, 4, runCLI([]string{"self-update", "--check", "--json"}))
	require.Equal(t, 0, runCLI([]string{"self-update", "--help"}))
	require.Equal(t, 2, runCLI([]string{"self-update", "--source", t.TempDir()}))
}
