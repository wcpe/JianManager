package service

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"gorm.io/gorm"
)

func newBotFreshnessHarness(t *testing.T) (*gorm.DB, *model.Node, *model.Bot, time.Time) {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "fresh.db")
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	require.NoError(t, db.AutoMigrate(
		&model.Node{}, &model.Instance{}, &model.BotStressSession{}, &model.BotLoadBatch{}, &model.Bot{},
	))

	node := &model.Node{Name: "executor", Host: "127.0.0.1", Secret: "secret", Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(node).Error)
	instance := &model.Instance{
		NodeID: node.ID, Name: "target", Type: model.InstanceTypeMinecraftJava,
		ProcessType: model.ProcessTypeDirect, WorkDir: "var/servers/target", StartCommand: "java",
	}
	require.NoError(t, db.Create(instance).Error)
	session := &model.BotStressSession{
		InstanceID: instance.ID, Name: "load", NamePrefix: "load", BotCount: 1,
		Status: model.BotStressSessionRunning,
	}
	require.NoError(t, db.Create(session).Error)
	now := time.Date(2026, 7, 18, 12, 0, 0, 0, time.UTC)
	seen := now.Add(-15 * time.Second)
	executorID := node.ID
	bot := &model.Bot{
		InstanceID: instance.ID, StressSessionID: &session.ID, ExecutorNodeID: &executorID,
		Name: "load-001", Status: model.BotStatusConnected, DesiredState: model.BotDesiredRunning,
		DesiredStateGeneration: 1, ConfigHash: "hash", LastSeenAt: &seen,
	}
	require.NoError(t, db.Create(bot).Error)
	return db, node, bot, now
}

func TestBotFreshnessService_MarkStaleConnectedToDisconnected(t *testing.T) {
	db, _, bot, now := newBotFreshnessHarness(t)
	svc := NewBotFreshnessServiceWithRepository(
		newGormBotFreshnessRepository(db), botFleetTestClock{now: now},
		10*time.Second, 90*time.Second,
	)
	require.NoError(t, svc.Sweep(context.Background()))

	var loaded model.Bot
	require.NoError(t, db.First(&loaded, bot.ID).Error)
	require.Equal(t, model.BotStatusDisconnected, loaded.Status)
	require.Equal(t, botStatusErrorCodeStale, loaded.LastError)
	require.Equal(t, model.BotDesiredRunning, loaded.DesiredState)
}

func TestBotFreshnessService_DoesNotStaleRecentLastSeen(t *testing.T) {
	db, _, bot, now := newBotFreshnessHarness(t)
	recent := now.Add(-3 * time.Second)
	require.NoError(t, db.Model(bot).Update("last_seen_at", recent).Error)

	svc := NewBotFreshnessServiceWithRepository(
		newGormBotFreshnessRepository(db), botFleetTestClock{now: now},
		10*time.Second, 90*time.Second,
	)
	require.NoError(t, svc.Sweep(context.Background()))

	var loaded model.Bot
	require.NoError(t, db.First(&loaded, bot.ID).Error)
	require.Equal(t, model.BotStatusConnected, loaded.Status)
}

func TestBotFreshnessService_RuntimeMissingAfterLongWindow(t *testing.T) {
	db, _, bot, now := newBotFreshnessHarness(t)
	old := now.Add(-100 * time.Second)
	require.NoError(t, db.Model(bot).Updates(map[string]any{
		"status": model.BotStatusDisconnected, "last_seen_at": old, "last_error": botStatusErrorCodeStale,
	}).Error)

	svc := NewBotFreshnessServiceWithRepository(
		newGormBotFreshnessRepository(db), botFleetTestClock{now: now},
		10*time.Second, 90*time.Second,
	)
	require.NoError(t, svc.Sweep(context.Background()))

	var loaded model.Bot
	require.NoError(t, db.First(&loaded, bot.ID).Error)
	require.Equal(t, model.BotStatusError, loaded.Status)
	require.Equal(t, botStatusErrorCodeMissing, loaded.LastError)
}

func TestBotFreshnessService_StoppedDesiredNotStaled(t *testing.T) {
	db, _, bot, now := newBotFreshnessHarness(t)
	require.NoError(t, db.Model(bot).Update("desired_state", model.BotDesiredStopped).Error)

	svc := NewBotFreshnessServiceWithRepository(
		newGormBotFreshnessRepository(db), botFleetTestClock{now: now},
		10*time.Second, 90*time.Second,
	)
	require.NoError(t, svc.Sweep(context.Background()))

	var loaded model.Bot
	require.NoError(t, db.First(&loaded, bot.ID).Error)
	require.Equal(t, model.BotStatusConnected, loaded.Status)
}

func TestBotFreshnessService_MarkNodeOfflineAggregates(t *testing.T) {
	db, node, bot, now := newBotFreshnessHarness(t)
	svc := NewBotFreshnessServiceWithRepository(
		newGormBotFreshnessRepository(db), botFleetTestClock{now: now},
		10*time.Second, 90*time.Second,
	)
	require.NoError(t, svc.MarkNodeOffline(context.Background(), node.ID))

	var loaded model.Bot
	require.NoError(t, db.First(&loaded, bot.ID).Error)
	require.Equal(t, model.BotStatusDisconnected, loaded.Status)
	require.Equal(t, botStatusErrorCodeOffline, loaded.LastError)
}

func TestBotFreshnessSweeper_StopReleasesGoroutine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, _, _, now := newBotFreshnessHarness(t)
		svc := NewBotFreshnessServiceWithRepository(
			newGormBotFreshnessRepository(db), botFleetTestClock{now: now},
			10*time.Second, 90*time.Second,
		)
		sweeper := &BotFreshnessSweeper{service: svc, interval: 50 * time.Millisecond}
		sweeper.Start()
		sweeper.Start() // 幂等
		synctest.Wait()
		time.Sleep(sweeper.interval)
		synctest.Wait()
		done := make(chan struct{})
		go func() {
			sweeper.Stop()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("Stop 未在时限内返回")
		}
	})
}

func TestFleetFreshnessAllowsPeriodicReportAndRepairsConnectedCount(t *testing.T) {
	h := newBotFleetRuntimeHarness(t)
	ctx := t.Context()
	require.NoError(t, h.db.Model(h.bot).Update("desired_state", model.BotDesiredRunning).Error)
	seq := int64(0)
	connect := func() {
		seq++
		snapshot := h.snapshot(3, 1, seq, "connected")
		_, err := h.service.Ingest(ctx, h.node.ID, snapshot)
		require.NoError(t, err)
		require.Equal(t, model.BotStatusConnected, h.reload(t).Status)
		require.Equal(t, 1, h.reloadBatch(t).ConnectedCount)
	}
	sweep := func(elapsed time.Duration) {
		svc := NewBotFreshnessService(h.db, botFleetTestClock{now: h.now.Add(elapsed)})
		require.NoError(t, svc.Sweep(ctx))
	}
	connect()
	for range 6 {
		sweep(10*time.Second + 250*time.Millisecond)
		require.Equal(t, model.BotStatusConnected, h.reload(t).Status, "正常的 10 秒上报不能被定时巡检断开")
		h.now = h.now.Add(11 * time.Second)
		connect()
	}
	sweep(31 * time.Second)
	require.Equal(t, model.BotStatusDisconnected, h.reload(t).Status)
	require.Zero(t, h.reloadBatch(t).ConnectedCount)
	h.now = h.now.Add(32 * time.Second)
	connect()
	fresh := NewBotFreshnessService(h.db, botFleetTestClock{now: h.now})
	require.NoError(t, fresh.MarkNodeOffline(ctx, h.node.ID))
	require.Zero(t, h.reloadBatch(t).ConnectedCount)
	h.now = h.now.Add(time.Second)
	connect()
	repo := newGormBotFreshnessRepository(h.db)
	n, err := repo.MarkRuntimeMissing(ctx, h.now.Add(100*time.Second), 90*time.Second)
	require.NoError(t, err)
	require.Zero(t, n, "节点离线时不能把其上的机器人判成运行时缺失")
	require.Equal(t, 1, h.reloadBatch(t).ConnectedCount)
	require.NoError(t, h.db.Model(h.node).Update("status", model.NodeStatusOnline).Error)
	n, err = repo.MarkRuntimeMissing(ctx, h.now.Add(100*time.Second), 90*time.Second)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.Zero(t, h.reloadBatch(t).ConnectedCount)
}

func TestFleetCountsMatchSessionAfterDuplicateHistory(t *testing.T) {
	h := newBotFleetRuntimeHarness(t)
	require.NoError(t, h.db.Model(h.bot).Update("status", model.BotStatusConnected).Error)
	require.NoError(t, h.db.Model(h.batch).Update("connected_count", 72).Error)
	s := &BotStressSessionService{db: h.db}
	check := func(expected int) {
		counts, err := s.countBots(h.session.ID)
		require.NoError(t, err)
		view, err := s.enrichBotLoadView(&BotStressSessionView{Counts: counts}, h.session)
		require.NoError(t, err)
		require.Len(t, view.Batches, 1)
		require.EqualValues(t, expected, view.Counts.ByStatus[string(model.BotStatusConnected)])
		require.Equal(t, expected, view.Batches[0].ConnectedCount)
	}
	check(1)
	require.NoError(t, h.db.Model(h.bot).Update("status", model.BotStatusStopped).Error)
	check(0)
}

func TestFleetCountsStayConsistentAcrossExpiryAndResume(t *testing.T) {
	h := newBotFleetRuntimeHarness(t)
	ctx := t.Context()
	require.NoError(t, h.db.Model(h.bot).Update("desired_state", model.BotDesiredRunning).Error)
	for seq := int64(1); seq <= 6; seq++ {
		_, err := h.service.Ingest(ctx, h.node.ID, h.snapshot(3, 1, seq, "connected"))
		require.NoError(t, err)
		require.Equal(t, 1, h.reloadBatch(t).ConnectedCount)
		h.now = h.now.Add(32 * time.Second)
		require.NoError(t, NewBotFreshnessService(h.db, botFleetTestClock{now: h.now}).Sweep(ctx))
		require.Equal(t, model.BotStatusDisconnected, h.reload(t).Status)
		require.Zero(t, h.reloadBatch(t).ConnectedCount)
	}
}

func TestFleetFreshnessRecountsOnlyAffectedBatches(t *testing.T) {
	h := newBotFleetRuntimeHarness(t)
	old := h.now.Add(-30 * time.Second)
	var bots []model.Bot
	for i := 0; i < 11; i++ {
		batch := model.BotLoadBatch{
			StressSessionID: h.session.ID, ExecutorNodeID: h.node.ID, Ordinal: i + 2, PlannedCount: 50,
			ConnectedCount: 50, IdempotencyKey: fmt.Sprintf("fresh-%d", i), State: model.BotLoadBatchRunning, ConnectStartAt: old,
		}
		require.NoError(t, h.db.Create(&batch).Error)
		for j := range 50 {
			b := model.Bot{InstanceID: h.bot.InstanceID, StressSessionID: &h.session.ID, LoadBatchID: &batch.ID, ExecutorNodeID: &h.node.ID, Name: fmt.Sprintf("fresh-%d-%d", i, j), Status: model.BotStatusConnected, DesiredState: model.BotDesiredRunning, LastSeenAt: &old}
			if i == 10 {
				// 该批次是上一次巡检处理过的，不能因为错误码相同再次被重写。
				b.Status = model.BotStatusDisconnected
				b.LastError = botStatusErrorCodeStale
			}
			bots = append(bots, b)
		}
	}
	require.NoError(t, h.db.CreateInBatches(bots, 20).Error)
	svc := NewBotFreshnessService(h.db, botFleetTestClock{now: h.now})
	require.NoError(t, svc.Sweep(t.Context()))
	var counts []int
	require.NoError(t, h.db.Model(&model.BotLoadBatch{}).Where("ordinal >= ?", 2).Order("ordinal").Pluck("connected_count", &counts).Error)
	require.Len(t, counts, 11)
	require.Equal(t, make([]int, 10), counts[:10])
	require.Equal(t, 50, counts[10])
}
