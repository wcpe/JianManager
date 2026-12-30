package main

import (
	"errors"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestImportRechecksOldServiceBeforeStart(t *testing.T) {
	root := t.TempDir()
	m := &jmctlManifest{ImportedFrom: t.TempDir()}
	was := legacyServiceCheck
	t.Cleanup(func() { legacyServiceCheck = was })
	legacyServiceCheck = func(string) error { return errors.New("active") }
	require.ErrorIs(t, checkImportedOrigin(root, m), errRefused)
	m.ImportedFrom = root
	require.ErrorIs(t, checkImportedOrigin(root, m), errRefused)
	m.ImportedFrom = ""
	require.NoError(t, checkImportedOrigin(root, m))
	require.Equal(t, "default", localImportedName("旧节点"))
	require.Equal(t, "lobby", localImportedName("Lobby"))
}
