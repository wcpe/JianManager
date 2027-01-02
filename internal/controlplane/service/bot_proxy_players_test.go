package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
	"google.golang.org/grpc"
)

type proxyResourceClient struct {
	workerpb.WorkerServiceClient
	calls   int
	request *workerpb.GetInstanceResourceSnapshotRequest
	reply   *workerpb.GetInstanceResourceSnapshotResponse
	err     error
}

func (f *proxyResourceClient) GetInstanceResourceSnapshot(_ context.Context, req *workerpb.GetInstanceResourceSnapshotRequest, _ ...grpc.CallOption) (*workerpb.GetInstanceResourceSnapshotResponse, error) {
	f.calls++
	f.request = req
	return f.reply, f.err
}

// 同一个测试会话里只有 1 人已连接。代理总人数允许包含其他玩家，不能从机器人数量推导。
func TestBotLoadMetricSamplerProxyPlayerSources(t *testing.T) {
	for _, tt := range []struct {
		name   string
		kind   model.InstanceKind
		role   model.InstanceRole
		live   *int32
		last   *int64
		expect *int64
		source string
		ask    bool
		rpcErr error
	}{
		{"legacy role", model.InstanceKindPlugin, model.InstanceRoleProxy, new(int32(24)), new(int64(23)), new(int64(24)), "proxy_live", true, nil},
		{"new kind", model.InstanceKindProxy, "", new(int32(11)), nil, new(int64(11)), "proxy_live", true, nil},
		{"real zero", model.InstanceKindProxy, model.InstanceRoleProxy, new(int32(0)), new(int64(24)), new(int64(0)), "proxy_live", true, nil},
		{"old worker", model.InstanceKindProxy, model.InstanceRoleProxy, nil, new(int64(8)), new(int64(8)), "heartbeat", true, nil},
		{"failed rpc", model.InstanceKindProxy, model.InstanceRoleProxy, nil, new(int64(6)), nil, "", true, context.DeadlineExceeded},
		{"stale heartbeat", model.InstanceKindProxy, model.InstanceRoleProxy, nil, new(int64(20)), nil, "", true, nil},
		{"recent heartbeat", model.InstanceKindProxy, model.InstanceRoleProxy, nil, new(int64(24)), new(int64(24)), "heartbeat", true, nil},
		{"no measurement", model.InstanceKindProxy, model.InstanceRoleProxy, nil, nil, nil, "", true, nil},
		{"invalid sample", model.InstanceKindProxy, model.InstanceRoleProxy, new(int32(-1)), nil, nil, "", true, nil},
		{"backend", model.InstanceKindPlugin, model.InstanceRoleBackend, new(int32(77)), new(int64(3)), new(int64(3)), "", false, nil},
		{"binary", model.InstanceKindBinary, "", nil, nil, nil, "", false, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db := openMetricSamplerDB(t)
			sess, node := seedMetricSession(t, db)
			require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", sess.InstanceID).Updates(map[string]any{"kind": tt.kind, "role": tt.role}).Error)
			now := time.Date(2026, 7, 25, 3, 0, 7, 0, time.UTC)
			last := now.Add(-15 * time.Second)
			if tt.name == "recent heartbeat" {
				last = now.Add(-time.Second)
			}
			if tt.last != nil {
				insertSamplerMetric(t, db, node.UUID, "inst-metric", model.MetricScopeInstance, model.MetricInstPlayersOnline, last, float64(*tt.last))
			}
			client := &proxyResourceClient{reply: &workerpb.GetInstanceResourceSnapshotResponse{ProxyPlayersSupported: tt.ask && tt.name != "old worker", OnlinePlayers: tt.live, OnlinePlayersObservedAtUnixMs: now.UnixMilli(), RssAvailable: true, ProcessRssBytes: 123}, err: tt.rpcErr}
			pool := cpgrpc.NewClientPool()
			pool.SetWorkerClientForTest(node.UUID, client)
			sampler := NewBotLoadMetricSampler(db, botFleetTestClock{now: now})
			sampler.SetTargetResourceProvider(NewGRPCBotLoadTargetResourceProvider(pool))
			require.NoError(t, sampler.SampleSession(t.Context(), sess.ID))
			require.Equal(t, 1, client.calls)
			require.Equal(t, tt.ask, client.request.IncludeProxyPlayers)
			require.True(t, client.request.OmitWorkDir)
			require.Equal(t, "inst-metric", client.request.InstanceUuid)
			var row model.BotLoadMetricSample
			require.NoError(t, db.Where("stress_session_id = ?", sess.ID).First(&row).Error)
			require.NotNil(t, row.TargetLegacyJSON)
			var payload struct {
				Players  *int64                      `json:"onlinePlayers"`
				Resource botLoadTargetResourceMetric `json:"targetResource"`
			}
			require.NoError(t, json.Unmarshal([]byte(*row.TargetLegacyJSON), &payload))
			require.Equal(t, tt.expect, payload.Players)
			require.Equal(t, tt.expect, payload.Resource.OnlinePlayers)
			require.Equal(t, tt.source, payload.Resource.OnlinePlayersSource)
			switch tt.source {
			case "proxy_live":
				require.Equal(t, &now, payload.Resource.OnlinePlayersObservedAt)
			case "heartbeat":
				require.Equal(t, &last, payload.Resource.OnlinePlayersObservedAt)
			default:
				require.Nil(t, payload.Resource.OnlinePlayersObservedAt)
			}
			if tt.expect == nil {
				reason := "onlinePlayers:METRIC_UNAVAILABLE"
				if tt.last != nil {
					reason = "onlinePlayers:METRIC_STALE"
				}
				require.Contains(t, payload.Resource.Unavailable, reason)
			} else {
				require.NotContains(t, *row.TargetLegacyJSON, "onlinePlayers:")
			}
			if tt.rpcErr == nil {
				require.EqualValues(t, 123, *payload.Resource.ProcessRSSBytes)
			}
		})
	}
}

func TestBotLoadMetricSamplerProxySharedOnlyWithinOneTick(t *testing.T) {
	db := openMetricSamplerDB(t)
	sess, node := seedMetricSession(t, db)
	require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", sess.InstanceID).Update("role", model.InstanceRoleProxy).Error)
	second := &model.BotStressSession{InstanceID: sess.InstanceID, UUID: "second", Name: "second", NamePrefix: "second", BotCount: 1, Status: model.BotStressSessionRunning}
	require.NoError(t, db.Create(second).Error)
	start := time.Date(2026, 7, 25, 4, 1, 0, 0, time.UTC)
	client := &proxyResourceClient{}
	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest(node.UUID, client)
	sampler := NewBotLoadMetricSampler(db, botFleetTestClock{now: start})
	sampler.SetTargetResourceProvider(NewGRPCBotLoadTargetResourceProvider(pool))
	for index, n := range []int32{23, 24, 0} {
		now := start.Add(time.Duration(index) * botLoadMetricSampleInterval)
		sampler.clock = botFleetTestClock{now: now}
		client.reply = &workerpb.GetInstanceResourceSnapshotResponse{OnlinePlayers: &n, OnlinePlayersObservedAtUnixMs: now.UnixMilli()}
		sampler.sampleActive(t.Context())
		require.Equal(t, index+1, client.calls)
		var both []model.BotLoadMetricSample
		require.NoError(t, db.Where("sampled_at = ?", now).Find(&both).Error)
		require.Len(t, both, 2)
		for _, row := range both {
			var got struct {
				Players *int32 `json:"onlinePlayers"`
			}
			require.NoError(t, json.Unmarshal([]byte(*row.TargetLegacyJSON), &got))
			require.Equal(t, &n, got.Players)
		}
	}
}
