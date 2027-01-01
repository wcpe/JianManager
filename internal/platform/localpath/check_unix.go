//go:build !windows

package localpath

import "os"

func indirect(info os.FileInfo) bool { return info.Mode()&os.ModeSymlink != 0 }
