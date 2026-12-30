//go:build !linux && !windows

package managedsvc

import "os"

func botPathChecker() func(string, os.FileInfo, bool) bool {
	return func(string, os.FileInfo, bool) bool { return false }
}
