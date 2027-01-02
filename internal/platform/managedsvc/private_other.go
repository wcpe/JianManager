//go:build !windows

package managedsvc

import "os"

// PrivateInput checks the access boundary of a credential file.
func PrivateInput(_ string, info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm()&0077 == 0
}
