// Package localpath validates existing paths without trusting spelling alone.
package localpath

import (
	"os"
	"path/filepath"
)

// Direct accepts a Windows short name or case alias only when it refers to
// the same object and no component is a link or other reparse point.
func Direct(name string) bool {
	if !filepath.IsAbs(name) || filepath.Clean(name) != name {
		return false
	}
	for p := name; p != filepath.Dir(p); p = filepath.Dir(p) {
		info, e := os.Lstat(p)
		if e != nil || indirect(info) {
			return false
		}
	}
	resolved, e := filepath.EvalSymlinks(name)
	if e != nil {
		return false
	}
	a, e := os.Stat(name)
	if e != nil {
		return false
	}
	b, e := os.Stat(resolved)
	return e == nil && os.SameFile(a, b)
}
