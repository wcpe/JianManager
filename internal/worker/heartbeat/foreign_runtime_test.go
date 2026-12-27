package heartbeat

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/proto/workerpb"
	"google.golang.org/protobuf/proto"
)

// adoptStateProvider 是只提供实例快照的最小桩。
type adoptStateProvider struct{ states []process.InstanceSnapshot }

func (p adoptStateProvider) GetAllInstanceStates() []process.InstanceSnapshot { return p.states }

// 经真实 protobuf 编解码校验心跳。旧 Worker 缺省快照与明确的未知事实须可区分。
func TestLifecycleHeartbeatRoundTrip(t *testing.T) {
	facts := &workerpb.InstanceLifecycle{
		Business: "exited", Wrapper: "running", Connected: true, AutoRestart: false,
		CheckedAtMs: 1235, ConfirmedAtMs: 1234, InFlight: true, PendingReason: "停止中", CircuitReason: "达到阈值",
	}
	h := New("", "node", "", time.Minute, adoptStateProvider{states: []process.InstanceSnapshot{
		{UUID: "tripped", State: "CRASHED", Lifecycle: facts},
		{UUID: "legacy", State: "STOPPED"},
	}})
	request, _ := h.buildHeartbeatRequest()
	data, err := proto.Marshal(request)
	require.NoError(t, err)
	var decoded workerpb.HeartbeatRequest
	require.NoError(t, proto.Unmarshal(data, &decoded))
	require.Len(t, decoded.Instances, 2)
	require.Equal(t, "tripped", decoded.Instances[0].InstanceUuid)
	require.True(t, proto.Equal(facts, decoded.Instances[0].Lifecycle))
	require.Nil(t, decoded.Instances[1].Lifecycle)
}

// TestBuildHeartbeatRequest_CarriesForeignRuntime：孤儿扫描观测到的运行态漂移
// （实例目录下的外来活进程）必须经心跳上报的 foreign_pid/foreign_cmdline 传给 CP——
// 否则 CP 的 runtime_drift_* 永远是 0，面板无从提示接管。
func TestBuildHeartbeatRequest_CarriesForeignRuntime(t *testing.T) {
	h := New("127.0.0.1:1", "node-adopt", "secret", time.Minute, adoptStateProvider{
		states: []process.InstanceSnapshot{
			{UUID: "drift", State: "STOPPED", ForeignPID: 4321, ForeignCmdline: "java -jar server.jar"},
			{UUID: "clean", State: "RUNNING", PID: 111},
		},
	})

	req, _ := h.buildHeartbeatRequest()
	require.Len(t, req.Instances, 2)

	byUUID := map[string]int{}
	for i, s := range req.Instances {
		byUUID[s.InstanceUuid] = i
	}
	drift := req.Instances[byUUID["drift"]]
	assert.Equal(t, int32(4321), drift.ForeignPid)
	assert.Equal(t, "java -jar server.jar", drift.ForeignCmdline)

	// 无漂移实例保持零值（老 CP 与新 CP 都按 0=无漂移处理）。
	clean := req.Instances[byUUID["clean"]]
	assert.Zero(t, clean.ForeignPid)
	assert.Empty(t, clean.ForeignCmdline)
}
