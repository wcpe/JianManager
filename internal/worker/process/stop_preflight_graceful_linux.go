package process

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// 每个线程都可能 fork。仅看主线程会把子线程派生的游戏进程漏掉。
func managedChildPIDs(ctx context.Context, root int) ([]int, bool) {
	tree := []int{root}
	seen := map[int]bool{root: true}
	for i := 0; i < len(tree); i++ {
		path := filepath.Join("/proc", strconv.Itoa(tree[i]), "task")
		threads, err := os.ReadDir(path)
		if err != nil || len(threads) == 0 {
			return nil, false
		}
		for _, thread := range threads {
			if ctx.Err() != nil {
				return nil, false
			}
			data, err := os.ReadFile(filepath.Join(path, thread.Name(), "children"))
			if err != nil {
				return nil, false
			}
			for _, s := range strings.Fields(string(data)) {
				pid, err := strconv.Atoi(s)
				if err != nil || pid <= 0 || seen[pid] {
					return nil, false
				}
				seen[pid] = true
				tree = append(tree, pid)
			}
		}
	}
	slices.Sort(tree[1:])
	return tree[1:], true
}
