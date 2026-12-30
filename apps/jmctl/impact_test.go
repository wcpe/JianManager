package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseImpactCLIArgs(t *testing.T) {
	opts, err := parseImpactCLIArgs([]string{"--evidence", "-", "--json"})
	require.NoError(t, err)
	require.Equal(t, "-", opts.evidence)
	require.True(t, opts.json)
}

func TestParseImpactCLIArgsRejectsUnknown(t *testing.T) {
	_, err := parseImpactCLIArgs([]string{"--unknown"})
	require.Error(t, err)
}
