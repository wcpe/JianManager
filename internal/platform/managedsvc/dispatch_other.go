//go:build !windows

package managedsvc

import "context"

func dispatch(_ context.Context, _ context.CancelFunc, _ string, run func() int) int {
	return run()
}
