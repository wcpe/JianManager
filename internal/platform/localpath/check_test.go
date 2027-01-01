package localpath

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDirectRequiresAnExistingUnlinkedPath(t *testing.T) {
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	child := filepath.Join(root, "data")
	if e = os.Mkdir(child, 0700); e != nil {
		t.Fatal(e)
	}
	if !Direct(child) || Direct(filepath.Join(root, "missing")) || Direct("relative") {
		t.Fatal("invalid direct path result")
	}
	link := filepath.Join(root, "linked")
	if os.Symlink(child, link) == nil && Direct(link) {
		t.Fatal("symlink accepted")
	}
}
