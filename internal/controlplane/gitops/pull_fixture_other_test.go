//go:build !windows

package gitops

import "testing"

func privateMirrorFixture(t *testing.T) string { return t.TempDir() }
