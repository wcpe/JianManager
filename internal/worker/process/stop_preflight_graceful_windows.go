package process

import (
	"context"
	"slices"
	"unsafe"

	"golang.org/x/sys/windows"
)

// cmd.exe 退出未必会带走游戏进程。只采集父子 PID，过程中任何枚举失败都拒绝停机。
func managedChildPIDs(ctx context.Context, root int) ([]int, bool) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, false
	}
	defer windows.CloseHandle(snapshot)
	children := make(map[int][]int)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	err = windows.Process32First(snapshot, &entry)
	for err == nil {
		if ctx.Err() != nil {
			return nil, false
		}
		parent := int(entry.ParentProcessID)
		children[parent] = append(children[parent], int(entry.ProcessID))
		err = windows.Process32Next(snapshot, &entry)
	}
	if err != windows.ERROR_NO_MORE_FILES {
		return nil, false
	}
	tree := []int{root}
	seen := map[int]bool{root: true}
	for i := 0; i < len(tree); i++ {
		for _, pid := range children[tree[i]] {
			if seen[pid] {
				return nil, false
			}
			seen[pid] = true
			tree = append(tree, pid)
		}
	}
	slices.Sort(tree[1:])
	return tree[1:], true
}
