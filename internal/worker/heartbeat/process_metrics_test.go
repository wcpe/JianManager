package heartbeat

import (
	"context"
	"errors"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestSanitizeCommandSummary_RedactsAndTruncates(t *testing.T) {
	got := sanitizeCommandSummary([]string{
		"java",
		"-Ddb.password=hunter2",
		"--token",
		"abcd",
		"-jar",
		"server.jar",
	})

	require.NotContains(t, got, "hunter2")
	require.NotContains(t, got, "abcd")
	require.Contains(t, got, "-Ddb.password=***")
	require.Contains(t, got, "--token ***")
}

func TestTopProcessSamples_SortsByCPUThenMemory(t *testing.T) {
	samples := []*workerpb.ProcessMetricSample{
		{Pid: 1, CpuPercent: 10, RssBytes: 100},
		{Pid: 2, CpuPercent: 30, RssBytes: 20},
		{Pid: 3, CpuPercent: 30, RssBytes: 200},
	}

	got := topProcessSamples(samples, 2)

	require.Len(t, got, 2)
	require.Equal(t, int32(3), got[0].Pid)
	require.Equal(t, int32(2), got[1].Pid)
}

func TestProcessIOBytesPerSec_ComputesDeltaRate(t *testing.T) {
	readBps, writeBps := processIOBytesPerSec(
		processIOState{readBytes: 1000, writeBytes: 2000, sampledAt: 1_000},
		processIOState{readBytes: 2500, writeBytes: 2600, sampledAt: 2_500},
	)

	require.Equal(t, uint64(1000), readBps)
	require.Equal(t, uint64(400), writeBps)
}

func TestProcessIOBytesPerSec_HandlesCounterReset(t *testing.T) {
	readBps, writeBps := processIOBytesPerSec(
		processIOState{readBytes: 1000, writeBytes: 2000, sampledAt: 1_000},
		processIOState{readBytes: 900, writeBytes: 1900, sampledAt: 2_000},
	)

	require.Zero(t, readBps)
	require.Zero(t, writeBps)
}

// memTreeNode 是 processTreeNodes 的内存树实现，不启动任何真实进程。
type memTreeNode struct {
	id        int32
	createdMs int64
	createErr error
	kids      []*memTreeNode
}

func (n *memTreeNode) pid() int32 { return n.id }

func (n *memTreeNode) children(ctx context.Context) ([]treeNode, error) {
	out := make([]treeNode, 0, len(n.kids))
	for _, kid := range n.kids {
		out = append(out, kid)
	}
	return out, nil
}

func (n *memTreeNode) createTimeMs(ctx context.Context) (int64, error) {
	// 错误与时戳同时返回：唯有如此「读不出即不信任」分支才独立决定剔除——
	// 若错误时返回零值，删掉错误检查后时间比较同样会剪枝，测试锁不住错误处理。
	return n.createdMs, n.createErr
}

func treePIDs(nodes []treeNode) []int32 {
	out := make([]int32, 0, len(nodes))
	for _, node := range nodes {
		out = append(out, node.pid())
	}
	return out
}

func TestProcessTreeNodes_PrunesPhantomBranch(t *testing.T) {
	// 根 1（创建 1000）→ 真子 2（创建 1500）→ 孙 3（创建 2000）；
	// 幻影 4 挂在根下但创建时间远早于根（模拟陈旧 ParentProcessID 复用），其孙 5 同族。
	root := &memTreeNode{id: 1, createdMs: 60000}
	real := &memTreeNode{id: 2, createdMs: 61000}
	grand := &memTreeNode{id: 3, createdMs: 62000}
	real.kids = []*memTreeNode{grand}
	phantom := &memTreeNode{id: 4, createdMs: 5000}
	phantomGrand := &memTreeNode{id: 5, createdMs: 6000}
	phantom.kids = []*memTreeNode{phantomGrand}
	root.kids = []*memTreeNode{real, phantom}

	got := treePIDs(processTreeNodes(context.Background(), root, 128))

	require.Equal(t, []int32{1, 2, 3}, got, "幻影整支（含其孙）不得进入心跳进程样本")
}

func TestProcessTreeNodes_KeepsRealChildWithinClockSkew(t *testing.T) {
	// 容器内逐进程开机基准估算噪声可致真实父子边倒挂约 1 秒：Linux 余量内不得误剪。
	// Windows 零余量（内核精确时钟无此噪声），同输入按幻影剪除——两种断言都是正确语义。
	root := &memTreeNode{id: 1, createdMs: 2000}
	child := &memTreeNode{id: 2, createdMs: 1050} // 比父早 950ms
	root.kids = []*memTreeNode{child}

	got := treePIDs(processTreeNodes(context.Background(), root, 128))

	if runtime.GOOS == "windows" {
		require.Equal(t, []int32{1}, got, "Windows 零余量：任何倒挂即幻影")
	} else {
		require.Equal(t, []int32{1, 2}, got, "Linux 余量内的测量噪声倒挂不得误剪真实后代")
	}
}

func TestProcessTreeNodes_DropsChildWithUnreadableCreateTime(t *testing.T) {
	// 读取失败走错误分支而非零值时间戳：子节点注入非空错误，
	// 其时间戳本身即使远晚于父（不会触发幻影比较）也必须被「读不出即不信任」剪除。
	root := &memTreeNode{id: 1, createdMs: 100000}
	child := &memTreeNode{id: 2, createdMs: 200000, createErr: errors.New("拒绝访问")}
	root.kids = []*memTreeNode{child}

	got := treePIDs(processTreeNodes(context.Background(), root, 128))

	require.Equal(t, []int32{1}, got)
}

func TestProcessTreeNodes_RootUnreadableFailsClosed(t *testing.T) {
	// 根创建时间读不出：归属基准缺失，所有子边不信任，只留根本身。
	root := &memTreeNode{id: 1, createErr: errors.New("拒绝访问")}
	child := &memTreeNode{id: 2, createdMs: 200000}
	root.kids = []*memTreeNode{child}

	got := treePIDs(processTreeNodes(context.Background(), root, 128))

	require.Equal(t, []int32{1}, got)
}
