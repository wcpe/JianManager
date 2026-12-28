package logcoord

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	workerquery "github.com/wcpe/JianManager/internal/worker/logs/query"
)

type cursorWorker struct {
	// noStreamWorker 提供 stream 三方法的「未实现」实现（接口扩展时不用逐个改 fake）。
	noStreamWorker
	id     string
	target string
	items  []Event
}

func (w *cursorWorker) OpenView(context.Context, WorkerSearchRequest) (*WorkerSearchResponse, error) {
	return &WorkerSearchResponse{ViewID: "wv-" + w.id, Targets: []WorkerTargetResult{{TargetID: w.target, State: CoverageSuccess, CatalogGeneration: "1"}}}, nil
}

func (w *cursorWorker) Search(_ context.Context, req WorkerSearchRequest) (*WorkerSearchResponse, error) {
	items := append([]Event(nil), w.items...)
	SortEventsInPlace(items)
	if req.Cursor != "" {
		cursor, err := workerquery.DecodeCursor(req.Cursor)
		if err != nil {
			return nil, err
		}
		boundary := SortKey{EventTimeUTC: MustParseRFC3339(cursor.SortKey.EventTimeUTC), LogSourceID: cursor.SortKey.LogSourceID,
			SourceGeneration: cursor.SortKey.SourceGeneration, RecordStart: cursor.SortKey.RecordStart,
			RecordEnd: cursor.SortKey.RecordEnd, EventID: cursor.SortKey.EventID}
		filtered := items[:0]
		for _, item := range items {
			if item.SortKey().Compare(boundary) > 0 {
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}
	limit := req.Budget.Limit
	exhausted := true
	if limit > 0 && len(items) > limit {
		items = items[:limit]
		exhausted = false
	}
	return &WorkerSearchResponse{ViewID: firstNonEmpty(req.ViewID, "wv-"+w.id), Items: items, Exhausted: exhausted,
		NextCursor: "worker-next", Targets: []WorkerTargetResult{{TargetID: w.target, State: CoverageSuccess, CatalogGeneration: "1"}},
		Quality: exactQuality}, nil
}

func (w *cursorWorker) Tail(ctx context.Context, req WorkerSearchRequest, _ string) (*WorkerSearchResponse, error) {
	return w.Search(ctx, req)
}

func (w *cursorWorker) Fields(_ context.Context, req WorkerSearchRequest) (*WorkerFieldsResponse, error) {
	return &WorkerFieldsResponse{ViewID: req.ViewID, Fields: []string{"level", "stream"},
		Targets: []WorkerTargetResult{{TargetID: w.target, State: CoverageSuccess, CatalogGeneration: "1"}}}, nil
}

func (w *cursorWorker) Stats(context.Context, WorkerSearchRequest, []string, string) (*WorkerStatsResponse, error) {
	return nil, nil
}

func (w *cursorWorker) Facets(context.Context, WorkerSearchRequest, []string, uint32) (*WorkerFacetsResponse, error) {
	return nil, nil
}

func TestCoverageFromReadiness_ExecutionFailureIsNotSuccess(t *testing.T) {
	target := TargetInfo{ID: "node:1", WorkerID: "worker-1", Readiness: ReadyOnline}
	for _, reason := range []string{
		"worker_error", "search_failed", "stats_failed", "facets_failed",
		"empty_worker_response", "target_missing_in_worker_response", "fanout_budget_exceeded",
	} {
		got := CoverageFromReadiness(target, []string{reason})
		assert.Equal(t, CoveragePartial, got.State, reason)
	}
}

// TestCoverageFromReadiness_WorkerViewFailedIsNotReady 锁定 B-1：
// 本地 Query View 建立失败属于「该 Worker 的数据整体不可查询」，归 NotReady
// 而非 Partial。该原因还必须能被 normalizeCoverageReason 识别，否则它会同时
// 绕过「状态降级」与「原因兜底」两条路径，使目标停留 success、coverage 误判
// complete=true，导出据此放行，用户拿到「成功」附件却静默缺整个 Worker 的日志。
func TestCoverageFromReadiness_WorkerViewFailedIsNotReady(t *testing.T) {
	target := TargetInfo{ID: "node:1", WorkerID: "worker-1", Readiness: ReadyOnline}
	got := CoverageFromReadiness(target, []string{"worker_view_failed", "log query service disabled on this worker"})
	assert.Equal(t, CoverageNotReady, got.State, "view 失败必须降级，不得停留 success")
	assert.NotEqual(t, CoverageSuccess, got.State)
	// 原因必须被归一为契约枚举，不能落进 default 分支被静默丢弃。
	assert.Equal(t, "ENGINE_NOT_READY", normalizeCoverageReason("worker_view_failed"))

	cov := BuildCoverage([]TargetInfo{target}, map[string]TargetCoverage{target.ID: got}, false, nil, EnumExhausted)
	assert.False(t, cov.Complete, "view 失败时 coverage 绝不允许 complete=true")
	assert.Contains(t, cov.PartialReasons, "ENGINE_NOT_READY")
}

// TestSearchWorkerViewFailureNotSilentComplete 锁定 B-1 的端到端后果：
// 一个 Worker 正常、另一个 Worker 的 view 建立失败时，响应不得宣称 complete。
func TestSearchWorkerViewFailureNotSilentComplete(t *testing.T) {
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: "inst:1", WorkerID: "w1", Readiness: ReadyOnline},
		{ID: "inst:2", WorkerID: "w2", Readiness: ReadyOnline},
	}}
	w1 := &fakeWorker{workerID: "w1",
		searchItems:  []Event{mkEvent("e1", "inst:1/stdout", "g1", 1, "2026-09-20T12:00:00Z", "INFO", "ok")},
		searchTarget: []WorkerTargetResult{successTarget("inst:1", "w1", "1", "1")}}
	w2 := &fakeWorker{workerID: "w2",
		searchTarget: []WorkerTargetResult{successTarget("inst:2", "w2", "1", "1")},
		openViewFail: "log query service disabled on this worker"}
	dialer := newFakeDialer()
	dialer.clients["w1"] = w1
	dialer.clients["w2"] = w2
	coord := New(resolver, dialer)

	res, err := coord.Search(context.Background(), Query{
		AuthorizedTargetIDs: []string{"inst:1", "inst:2"},
		PrincipalKey:        "user:1|role:10|targets:test",
		Budget:              QueryBudget{Limit: 100},
	})
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.False(t, res.Coverage.Complete, "存在 view 失败的 Worker 时不得宣称 complete")
	assert.NotEmpty(t, res.Coverage.PartialReasons)
	// 失败 Worker 的目标必须显式标记，不得静默丢弃。
	var found bool
	for _, tc := range res.Coverage.Targets {
		if tc.TargetID == "inst:2" {
			found = true
			assert.NotEqual(t, CoverageSuccess, tc.State, "view 失败的目标不得为 success")
			assert.Contains(t, tc.Reasons, "worker_view_failed")
		}
	}
	assert.True(t, found, "失败 Worker 的目标必须出现在 coverage 中")
	// 仅正常 Worker 的事件可返回。
	for _, item := range res.Items {
		assert.Equal(t, "inst:1", item.TargetID)
	}
}

// TestExportBlocksWhenWorkerViewFailed 直接编码用户可见后果：view 失败时
// 不得下发「成功」附件（否则用户会拿到静默缺整个 Worker 的导出）。
func TestExportBlocksWhenWorkerViewFailed(t *testing.T) {
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: "inst:1", WorkerID: "w1", Readiness: ReadyOnline},
		{ID: "inst:2", WorkerID: "w2", Readiness: ReadyOnline},
	}}
	w1 := &fakeWorker{workerID: "w1",
		searchItems:  []Event{mkEvent("e1", "inst:1/stdout", "g1", 1, "2026-09-20T12:00:00Z", "INFO", "ok")},
		searchTarget: []WorkerTargetResult{successTarget("inst:1", "w1", "1", "1")}}
	w2 := &fakeWorker{workerID: "w2",
		searchTarget: []WorkerTargetResult{successTarget("inst:2", "w2", "1", "1")},
		openViewFail: "log query service disabled on this worker"}
	dialer := newFakeDialer()
	dialer.clients["w1"] = w1
	dialer.clients["w2"] = w2
	coord := New(resolver, dialer)

	res, err := coord.Export(context.Background(), Query{
		AuthorizedTargetIDs: []string{"inst:1", "inst:2"},
		PrincipalKey:        "user:1|role:10|targets:test",
		Budget:              QueryBudget{Limit: 100},
	})
	require.NoError(t, err)
	assert.True(t, res.ExportIncomplete, "view 失败必须使导出判定为不完整")
	assert.Nil(t, res.Artifact, "覆盖不完整时不得下发成功附件")
	assert.Contains(t, res.IncompleteReasons, "coverage_incomplete")
}

func TestSortKeyCompareOrder(t *testing.T) {
	newer := SortKey{EventTimeUTC: time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC), LogSourceID: "a", EventID: "1"}
	older := SortKey{EventTimeUTC: time.Date(2026, 9, 20, 11, 0, 0, 0, time.UTC), LogSourceID: "z", EventID: "9"}
	// event_time DESC → newer first
	assert.Negative(t, newer.Compare(older))
	assert.Positive(t, older.Compare(newer))

	// same time: log_source_id ASC
	a := SortKey{EventTimeUTC: newer.EventTimeUTC, LogSourceID: "a", EventID: "2"}
	b := SortKey{EventTimeUTC: newer.EventTimeUTC, LogSourceID: "b", EventID: "1"}
	assert.Negative(t, a.Compare(b))

	// same source: record_start DESC
	s1 := SortKey{EventTimeUTC: newer.EventTimeUTC, LogSourceID: "a", RecordStart: 20, EventID: "x"}
	s2 := SortKey{EventTimeUTC: newer.EventTimeUTC, LogSourceID: "a", RecordStart: 10, EventID: "y"}
	assert.Negative(t, s1.Compare(s2))
}

func TestCoordinatorBindsWorkerLocalViewBeforeSearch(t *testing.T) {
	worker := &fakeWorker{workerID: "w1", searchTarget: []WorkerTargetResult{{TargetID: "inst:1", State: CoverageSuccess}}}
	dialer := newFakeDialer()
	dialer.clients["w1"] = worker
	coord := New(&fakeTargetResolver{targets: []TargetInfo{{ID: "inst:1", WorkerID: "w1", Readiness: ReadyOnline}}}, dialer)

	resp, err := coord.Search(context.Background(), Query{
		AuthorizedTargetIDs: []string{"inst:1"},
		PrincipalKey:        "user:1|role:test|targets:inst:1",
		Budget:              QueryBudget{Limit: 10},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, 1, worker.openViewCalls)
	assert.Equal(t, "worker-view-w1", worker.lastSearchView)
	assert.NotEqual(t, resp.View.ViewID, worker.lastSearchView)
}

func TestCoordinatorFansOutWorkersConcurrently(t *testing.T) {
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: "node:1", WorkerID: "w1", Readiness: ReadyOnline},
		{ID: "node:2", WorkerID: "w2", Readiness: ReadyOnline},
	}}
	dialer := newFakeDialer()
	for i, workerID := range []string{"w1", "w2"} {
		targetID := fmt.Sprintf("node:%d", i+1)
		dialer.clients[workerID] = &fakeWorker{workerID: workerID, searchDelay: 150 * time.Millisecond,
			searchTarget: []WorkerTargetResult{{TargetID: targetID, State: CoverageSuccess}}}
	}
	coord := New(resolver, dialer)
	started := time.Now()
	resp, err := coord.Search(context.Background(), Query{AuthorizedTargetIDs: []string{"node:1", "node:2"},
		PrincipalKey: "principal", Budget: QueryBudget{Limit: 10}})
	require.NoError(t, err)
	require.True(t, resp.Coverage.Complete)
	require.Less(t, time.Since(started), 275*time.Millisecond, "two 150ms workers must not be queried serially")
}

func TestCoordinatorPreservesArchiveMissingCoverageOnWorkerError(t *testing.T) {
	worker := &fakeWorker{workerID: "w1", searchErr: "no authoritative ranges; coverage partial",
		searchTarget: []WorkerTargetResult{{TargetID: "node:1", State: CoverageArchiveMissing, Reasons: []string{"ARCHIVE_NOT_RESTORED", "REHYDRATE_FAILED"}}}}
	dialer := newFakeDialer()
	dialer.clients["w1"] = worker
	coord := New(&fakeTargetResolver{targets: []TargetInfo{{ID: "node:1", WorkerID: "w1", Readiness: ReadyOnline}}}, dialer)
	resp, err := coord.Search(context.Background(), Query{AuthorizedTargetIDs: []string{"node:1"}, Budget: QueryBudget{Limit: 10}})
	require.NoError(t, err)
	require.False(t, resp.Coverage.Complete)
	require.Len(t, resp.Coverage.Targets, 1)
	require.Equal(t, CoverageArchiveMissing, resp.Coverage.Targets[0].State)
	require.Contains(t, resp.Coverage.Targets[0].Reasons, "ARCHIVE_NOT_RESTORED")
	require.Contains(t, resp.Coverage.PartialReasons, "REHYDRATE_FAILED")
	require.Contains(t, resp.Coverage.PartialReasons, "ARCHIVE_MISSING")
}

func TestCoordinatorRejectsWorkerGenerationDriftWithinView(t *testing.T) {
	worker := &fakeWorker{workerID: "w1", searchItems: []Event{mkEvent("e1", "s", "g", 1, "2026-09-20T12:00:00Z", "INFO", "x")}, searchTarget: []WorkerTargetResult{
		{TargetID: "inst:1", State: CoverageSuccess, CatalogGeneration: "1"},
	}}
	dialer := newFakeDialer()
	dialer.clients["w1"] = worker
	coord := New(&fakeTargetResolver{targets: []TargetInfo{{ID: "inst:1", WorkerID: "w1", Readiness: ReadyOnline}}}, dialer)
	first, err := coord.Search(context.Background(), Query{AuthorizedTargetIDs: []string{"inst:1"}, PrincipalKey: "principal",
		Budget: QueryBudget{Limit: 10}})
	require.NoError(t, err)
	require.Equal(t, "1", first.View.WorkerCatalogGenerations["inst:1"])
	worker.mu.Lock()
	worker.searchTarget[0].CatalogGeneration = "2"
	worker.mu.Unlock()
	_, err = coord.Search(context.Background(), Query{AuthorizedTargetIDs: []string{"inst:1"}, PrincipalKey: "principal", ViewID: first.View.ViewID,
		Budget: QueryBudget{Limit: 10}})
	require.ErrorIs(t, err, ErrViewReuseMismatch)
}

func TestHistoricalHolderUsesPhysicalWorkerTargetAndDistinctCoverageID(t *testing.T) {
	current := &fakeWorker{workerID: "current", searchTarget: []WorkerTargetResult{{TargetID: "inst:1", State: CoverageSuccess}}}
	historical := &fakeWorker{workerID: "old", searchItems: []Event{mkEvent("old-e", "inst:1", "old-g", 1, "2026-09-20T12:00:00Z", "INFO", "old")},
		searchTarget: []WorkerTargetResult{{TargetID: "inst:1", State: CoverageSuccess}}}
	dialer := newFakeDialer()
	dialer.clients["current"] = current
	dialer.clients["old"] = historical
	coord := New(&fakeTargetResolver{targets: []TargetInfo{
		{ID: "inst:1", AuthorizationID: "inst:1", WorkerID: "current", Readiness: ReadyOnline},
		{ID: "holder:7", AuthorizationID: "inst:1", WorkerTargetID: "inst:1", WorkerID: "old", Readiness: ReadyOnline, HistoricalHolder: true},
	}}, dialer)
	resp, err := coord.Search(context.Background(), Query{AuthorizedTargetIDs: []string{"inst:1"}, PrincipalKey: "principal", Budget: QueryBudget{Limit: 10}})
	require.NoError(t, err)
	require.Equal(t, []string{"inst:1"}, historical.lastOpenTargets)
	require.Equal(t, []string{"inst:1"}, historical.lastSearchTargets)
	require.Len(t, resp.Items, 1)
	byID := map[string]TargetCoverage{}
	for _, target := range resp.Coverage.Targets {
		byID[target.TargetID] = target
	}
	require.Contains(t, byID, "inst:1")
	require.Contains(t, byID, "holder:7")
	require.True(t, byID["holder:7"].HistoricalHolder)
}

func TestSearchTwoWorkersMergeStableOrder(t *testing.T) {
	t1, t2 := "inst-a", "inst-b"
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: t1, WorkerID: "w1", Readiness: ReadyOnline},
		{ID: t2, WorkerID: "w2", Readiness: ReadyOnline},
	}}

	// 交错时间线：必须按 event_time DESC 全局合并。
	w1 := &fakeWorker{
		workerID: "w1",
		searchItems: []Event{
			mkEvent("e1", "src-a", "g1", 100, "2026-09-20T12:00:00Z", "INFO", "w1-mid"),
			mkEvent("e0", "src-a", "g1", 50, "2026-09-20T11:00:00Z", "INFO", "w1-old"),
		},
		searchTarget: []WorkerTargetResult{successTarget(t1, "w1", "src-a/g1:100", "7")},
	}
	w2 := &fakeWorker{
		workerID: "w2",
		searchItems: []Event{
			mkEvent("e3", "src-b", "g1", 200, "2026-09-20T13:00:00Z", "ERROR", "w2-new"),
			mkEvent("e2", "src-b", "g1", 90, "2026-09-20T12:30:00Z", "WARN", "w2-mid"),
		},
		searchTarget: []WorkerTargetResult{successTarget(t2, "w2", "src-b/g1:200", "3")},
	}
	dialer := newFakeDialer()
	dialer.clients["w1"] = w1
	dialer.clients["w2"] = w2
	coord := New(resolver, dialer)

	resp, err := coord.Search(context.Background(), Query{
		AuthorizedTargetIDs: []string{t1, t2},
		PrincipalKey:        "user:1|role:10|targets:test",
		FromUTC:             "2026-09-20T00:00:00Z",
		ToUTC:               "2026-09-21T00:00:00Z",
		Budget:              QueryBudget{Limit: 100},
	})
	require.NoError(t, err)
	require.Len(t, resp.Items, 4)

	gotIDs := make([]string, 0, 4)
	for _, ev := range resp.Items {
		gotIDs = append(gotIDs, ev.EventID)
	}
	assert.Equal(t, []string{"e3", "e2", "e1", "e0"}, gotIDs, "k-way merge must follow composite sort key")

	assert.True(t, resp.Coverage.Complete)
	assert.Empty(t, resp.Coverage.PartialReasons)
	require.Len(t, resp.Coverage.Targets, 2)
	assert.Equal(t, OrderVersion, resp.View.OrderVersion)
	assert.ElementsMatch(t, []string{t1, t2}, resp.View.TargetIDs)
}

func TestSearchBudgetCapsTotalRows(t *testing.T) {
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: "a", WorkerID: "w1", Readiness: ReadyOnline},
		{ID: "b", WorkerID: "w2", Readiness: ReadyOnline},
	}}
	w1 := &fakeWorker{
		workerID:    "w1",
		searchItems: []Event{mkEvent("e1", "s", "g", 1, "2026-09-20T12:00:00Z", "I", "1")},
		searchTarget: []WorkerTargetResult{
			successTarget("a", "w1", "1", "1"),
		},
	}
	w2 := &fakeWorker{
		workerID: "w2",
		searchItems: []Event{
			mkEvent("e3", "s2", "g", 3, "2026-09-20T14:00:00Z", "I", "3"),
			mkEvent("e2", "s2", "g", 2, "2026-09-20T13:00:00Z", "I", "2"),
		},
		searchTarget: []WorkerTargetResult{
			successTarget("b", "w2", "2", "1"),
		},
	}
	dialer := newFakeDialer()
	dialer.clients["w1"] = w1
	dialer.clients["w2"] = w2
	coord := New(resolver, dialer)

	resp, err := coord.Search(context.Background(), Query{
		AuthorizedTargetIDs: []string{"a", "b"},
		PrincipalKey:        "user:1|role:10|targets:test",
		Budget:              QueryBudget{Limit: 2},
	})
	require.NoError(t, err)
	assert.Len(t, resp.Items, 2)
	assert.False(t, resp.BudgetCut, "page size is not a resource-budget cut")
	assert.False(t, resp.Exhausted)
	assert.NotEmpty(t, resp.NextCursor)
	// 页大小只限本页行数，不改变覆盖判定：目标都成功时 coverage 仍 complete。
	assert.True(t, resp.Coverage.Complete)
}

func TestFederationCursorPaginatesAcrossWorkersWithoutCoverageDowngrade(t *testing.T) {
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: "node:1", WorkerID: "w1", Readiness: ReadyOnline},
		{ID: "node:2", WorkerID: "w2", Readiness: ReadyOnline},
	}}
	dialer := newFakeDialer()
	dialer.clients["w1"] = &cursorWorker{id: "w1", target: "node:1", items: []Event{
		mkEvent("e4", "node:1", "g1", 4, "2026-09-20T14:00:00Z", "I", "4"),
		mkEvent("e2", "node:1", "g1", 2, "2026-09-20T12:00:00Z", "I", "2"),
	}}
	dialer.clients["w2"] = &cursorWorker{id: "w2", target: "node:2", items: []Event{
		mkEvent("e3", "node:2", "g1", 3, "2026-09-20T13:00:00Z", "I", "3"),
		mkEvent("e1", "node:2", "g1", 1, "2026-09-20T11:00:00Z", "I", "1"),
	}}
	coord := New(resolver, dialer)
	base := Query{AuthorizedTargetIDs: []string{"node:1", "node:2"}, PrincipalKey: "principal", Budget: QueryBudget{Limit: 2}}
	first, err := coord.Search(context.Background(), base)
	require.NoError(t, err)
	require.Equal(t, []string{"e4", "e3"}, []string{first.Items[0].EventID, first.Items[1].EventID})
	require.True(t, first.Coverage.Complete)
	require.False(t, first.BudgetCut)
	require.NotEmpty(t, first.NextCursor)

	base.Cursor = first.NextCursor
	second, err := coord.Search(context.Background(), base)
	require.NoError(t, err)
	require.Equal(t, []string{"e2", "e1"}, []string{second.Items[0].EventID, second.Items[1].EventID})
	require.True(t, second.Coverage.Complete)
	require.True(t, second.Exhausted)
	require.Empty(t, second.NextCursor)
}

func TestSearchOneOfflineYieldsPartialCoverage(t *testing.T) {
	online, offline := "inst-on", "inst-off"
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: online, WorkerID: "w-on", Readiness: ReadyOnline},
		{ID: offline, WorkerID: "w-off", Readiness: ReadyOffline, HistoricalHolder: true},
	}}
	wOn := &fakeWorker{
		workerID:    "w-on",
		searchItems: []Event{mkEvent("e1", "s-on", "g", 1, "2026-09-20T12:00:00Z", "I", "ok")},
		searchTarget: []WorkerTargetResult{
			successTarget(online, "w-on", "s-on/g:1", "1"),
		},
	}
	dialer := newFakeDialer()
	dialer.clients["w-on"] = wOn
	dialer.fail["w-off"] = errors.New("tunnel closed")

	coord := New(resolver, dialer)
	resp, err := coord.Search(context.Background(), Query{
		AuthorizedTargetIDs: []string{online, offline},
		PrincipalKey:        "user:1|role:10|targets:test",
		Budget:              QueryBudget{Limit: 50},
	})
	require.NoError(t, err)

	assert.False(t, resp.Coverage.Complete, "offline target must not yield false complete")
	require.Len(t, resp.Coverage.Targets, 2)

	byID := map[string]TargetCoverage{}
	for _, tc := range resp.Coverage.Targets {
		byID[tc.TargetID] = tc
	}
	assert.Equal(t, CoverageSuccess, byID[online].State)
	assert.Equal(t, CoverageOffline, byID[offline].State)
	assert.NotEmpty(t, resp.Coverage.PartialReasons)
	assert.True(t, byID[offline].HistoricalHolder)
	// 在线目标的事件仍返回；离线目标不得被静默丢弃成 complete。
	require.Len(t, resp.Items, 1)
	assert.Equal(t, online, resp.Items[0].TargetID)
}

func TestSearchOfflineWithoutDialStillRecorded(t *testing.T) {
	// 离线目标仍尝试 dial（可能刚恢复）；失败时 coverage 记 offline。
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: "t-off", WorkerID: "w-off", Readiness: ReadyOffline},
	}}
	dialer := newFakeDialer()
	dialer.fail["w-off"] = errors.New("node unreachable")
	coord := New(resolver, dialer)

	resp, err := coord.Search(context.Background(), Query{
		AuthorizedTargetIDs: []string{"t-off"},
		PrincipalKey:        "user:1|role:10|targets:test",
		Budget:              QueryBudget{Limit: 10},
	})
	require.NoError(t, err)
	assert.False(t, resp.Coverage.Complete)
	require.Len(t, resp.Coverage.Targets, 1)
	assert.Equal(t, CoverageOffline, resp.Coverage.Targets[0].State)
	assert.Empty(t, resp.Items)
}

func TestSearchExplicitOnlineOnlyShrinksSet(t *testing.T) {
	on, off := "t-on", "t-off"
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: on, WorkerID: "w-on", Readiness: ReadyOnline},
		{ID: off, WorkerID: "w-off", Readiness: ReadyOffline},
	}}
	wOn := &fakeWorker{
		workerID:    "w-on",
		searchItems: []Event{mkEvent("e1", "s", "g", 1, "2026-09-20T12:00:00Z", "I", "x")},
		searchTarget: []WorkerTargetResult{
			successTarget(on, "w-on", "1", "1"),
		},
	}
	dialer := newFakeDialer()
	dialer.clients["w-on"] = wOn
	// w-off 不注册：online_only 下不应被 dial
	coord := New(resolver, dialer)

	resp, err := coord.Search(context.Background(), Query{
		AuthorizedTargetIDs: []string{on, off},
		PrincipalKey:        "user:1|role:10|targets:test",
		OnlineOnly:          true,
		Budget:              QueryBudget{Limit: 10},
	})
	require.NoError(t, err)

	// 扇出收缩：只 dial 在线 worker
	assert.Equal(t, 2, dialer.callCount("w-on"), "one call creates the Worker view and one executes Search")
	assert.Equal(t, 0, dialer.callCount("w-off"))

	// view 目标集合收缩
	assert.Equal(t, []string{on}, resp.View.TargetIDs)
	assert.True(t, resp.View.OnlineOnly)

	// coverage 仍记录被排除的离线目标，complete 不得为 true（禁止假完整）
	require.Len(t, resp.Coverage.Targets, 2)
	byID := map[string]TargetCoverage{}
	for _, tc := range resp.Coverage.Targets {
		byID[tc.TargetID] = tc
	}
	assert.Equal(t, CoverageSuccess, byID[on].State)
	assert.Equal(t, CoverageOffline, byID[off].State)
	assert.False(t, resp.Coverage.Complete)
	found := false
	for _, r := range byID[off].Reasons {
		if r == "online_only_excluded" {
			found = true
		}
	}
	assert.True(t, found, "excluded target must carry online_only_excluded reason")
}

func TestStatsWeightedAvgMerge(t *testing.T) {
	a, b := "t-a", "t-b"
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: a, WorkerID: "w1", Readiness: ReadyOnline},
		{ID: b, WorkerID: "w2", Readiness: ReadyOnline},
	}}
	// w1: count=2 sum=10 avg=5 ; w2: count=4 sum=20 avg=5 → merged avg should be 30/6=5
	// 更能证明加权：w1 count=2 sum=2 (avg=1), w2 count=6 sum=30 (avg=5) → weighted avg=32/8=4
	// 简单平均会得到 (1+5)/2=3，错误。
	w1 := &fakeWorker{
		workerID: "w1",
		statsPoints: []WorkerStatsPoint{{
			Dimensions:    map[string]string{"level": "INFO"},
			TimeBucketUTC: "2026-09-20T12:00:00Z",
			Agg:           StatsAggregate{Count: 2, Sum: 2, Min: 0.5, Max: 1.5, HasMinMax: true},
		}},
		statsTargets: []WorkerTargetResult{successTarget(a, "w1", "1", "1")},
	}
	w2 := &fakeWorker{
		workerID: "w2",
		statsPoints: []WorkerStatsPoint{{
			Dimensions:    map[string]string{"level": "INFO"},
			TimeBucketUTC: "2026-09-20T12:00:00Z",
			Agg:           StatsAggregate{Count: 6, Sum: 30, Min: 2, Max: 9, HasMinMax: true},
		}},
		statsTargets: []WorkerTargetResult{successTarget(b, "w2", "1", "1")},
	}
	dialer := newFakeDialer()
	dialer.clients["w1"] = w1
	dialer.clients["w2"] = w2
	coord := New(resolver, dialer)

	resp, err := coord.Stats(context.Background(), StatsQuery{
		Query: Query{
			AuthorizedTargetIDs: []string{a, b},
			PrincipalKey:        "user:1|role:10|targets:test",
			Budget:              QueryBudget{Limit: 100},
		},
		GroupBy:     []string{"level"},
		TimeBucket:  "1m",
		MetricField: "duration_ms",
	})
	require.NoError(t, err)
	require.Len(t, resp.Points, 1)
	p := resp.Points[0]
	assert.Equal(t, uint64(8), p.Agg.Count)
	assert.InDelta(t, 32.0, p.Agg.Sum, 1e-9)
	assert.InDelta(t, 4.0, p.Agg.Avg(), 1e-9, "avg must be weighted sum/count, not mean-of-avgs")
	assert.InDelta(t, 0.5, p.Agg.Min, 1e-9)
	assert.InDelta(t, 9.0, p.Agg.Max, 1e-9)
	assert.Equal(t, "2026-09-20T12:00:00Z", p.TimeBucketUTC)
	assert.True(t, resp.Coverage.Complete)
}

func TestStatsBucketAbsoluteUTC(t *testing.T) {
	start, err := BucketStartRFC3339("2026-09-20T12:03:47Z", "5m")
	require.NoError(t, err)
	assert.Equal(t, "2026-09-20T12:00:00Z", start)

	start, err = BucketStartRFC3339("2026-09-20T12:59:01Z", "1h")
	require.NoError(t, err)
	assert.Equal(t, "2026-09-20T12:00:00Z", start)

	// epoch-aligned 5m
	d, err := ParseBucketDuration("5m")
	require.NoError(t, err)
	got := BucketStartUTC(time.Date(2026, 9, 20, 12, 7, 0, 0, time.UTC), d)
	assert.Equal(t, time.Date(2026, 9, 20, 12, 5, 0, 0, time.UTC), got)
}

func TestFacetsControlledMergeExactHighCardinalityTruncates(t *testing.T) {
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: "t1", WorkerID: "w1", Readiness: ReadyOnline},
		{ID: "t2", WorkerID: "w2", Readiness: ReadyOnline},
	}}
	w1 := &fakeWorker{
		workerID: "w1",
		facets: []WorkerFacetDimension{
			{Dimension: "level", Values: []FacetValue{{Value: "INFO", Count: 3}, {Value: "ERROR", Count: 1}}},
			{Dimension: "request_id", Values: []FacetValue{{Value: "r1", Count: 1}}, Truncated: true, TruncatedCount: 50},
		},
		facetTargets: []WorkerTargetResult{successTarget("t1", "w1", "1", "1")},
	}
	w2 := &fakeWorker{
		workerID: "w2",
		facets: []WorkerFacetDimension{
			{Dimension: "level", Values: []FacetValue{{Value: "INFO", Count: 2}, {Value: "WARN", Count: 4}}},
			{Dimension: "request_id", Values: []FacetValue{{Value: "r2", Count: 2}}, Truncated: true, TruncatedCount: 30},
		},
		facetTargets: []WorkerTargetResult{successTarget("t2", "w2", "1", "1")},
	}
	dialer := newFakeDialer()
	dialer.clients["w1"] = w1
	dialer.clients["w2"] = w2
	coord := New(resolver, dialer)

	resp, err := coord.Facets(context.Background(), FacetsQuery{
		Query: Query{
			AuthorizedTargetIDs: []string{"t1", "t2"},
			PrincipalKey:        "user:1|role:10|targets:test",
			Budget:              QueryBudget{Limit: 10},
		},
		Dimensions:     []string{"level", "request_id"},
		DimensionLimit: 10,
	})
	require.NoError(t, err)

	byDim := map[string]FacetDimension{}
	for _, d := range resp.Dimensions {
		byDim[d.Dimension] = d
	}
	lvl := byDim["level"]
	assert.True(t, lvl.Controlled)
	assert.False(t, lvl.Truncated)
	counts := map[string]uint64{}
	for _, v := range lvl.Values {
		counts[v.Value] += v.Count
	}
	assert.Equal(t, uint64(5), counts["INFO"])
	assert.Equal(t, uint64(4), counts["WARN"])
	assert.Equal(t, uint64(1), counts["ERROR"])

	req := byDim["request_id"]
	assert.False(t, req.Controlled)
	assert.True(t, req.Truncated)
	assert.Equal(t, uint64(80), req.TruncatedCount)
	assert.True(t, resp.Truncated)
}

func TestExportCompleteSuccessArtifact(t *testing.T) {
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: "t1", WorkerID: "w1", Readiness: ReadyOnline},
	}}
	w1 := &fakeWorker{
		workerID:    "w1",
		searchItems: []Event{mkEvent("e1", "s", "g", 1, "2026-09-20T12:00:00Z", "I", "hello")},
		searchTarget: []WorkerTargetResult{
			successTarget("t1", "w1", "s/g:1", "1"),
		},
	}
	dialer := newFakeDialer()
	dialer.clients["w1"] = w1
	coord := New(resolver, dialer)

	res, err := coord.Export(context.Background(), Query{
		AuthorizedTargetIDs: []string{"t1"},
		PrincipalKey:        "user:1|role:10|targets:test",
		Budget:              QueryBudget{Limit: 100},
	})
	require.NoError(t, err)
	assert.False(t, res.ExportIncomplete)
	require.NotNil(t, res.Artifact)
	assert.Contains(t, string(res.Artifact), `"e1"`)
	assert.False(t, res.BudgetExceeded)
	assert.True(t, res.Coverage.Complete)
}

func TestExportIncompleteWhenCoveragePartial(t *testing.T) {
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: "t1", WorkerID: "w1", Readiness: ReadyOnline},
		{ID: "t2", WorkerID: "w2", Readiness: ReadyNotReady},
	}}
	w1 := &fakeWorker{
		workerID:    "w1",
		searchItems: []Event{mkEvent("e1", "s", "g", 1, "2026-09-20T12:00:00Z", "I", "x")},
		searchTarget: []WorkerTargetResult{
			successTarget("t1", "w1", "1", "1"),
		},
	}
	dialer := newFakeDialer()
	dialer.clients["w1"] = w1
	dialer.fail["w2"] = errors.New("not ready")
	coord := New(resolver, dialer)

	res, err := coord.Export(context.Background(), Query{
		AuthorizedTargetIDs: []string{"t1", "t2"},
		PrincipalKey:        "user:1|role:10|targets:test",
		Budget:              QueryBudget{Limit: 100},
	})
	require.NoError(t, err)
	assert.True(t, res.ExportIncomplete)
	assert.Nil(t, res.Artifact, "no success artifact when partial coverage")
	assert.Contains(t, res.IncompleteReasons, "coverage_incomplete")
}

func TestExportIncompleteWhenBudgetExceeded(t *testing.T) {
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: "t1", WorkerID: "w1", Readiness: ReadyOnline},
	}}
	w1 := &fakeWorker{
		workerID: "w1",
		searchItems: []Event{
			mkEvent("e1", "s", "g", 2, "2026-09-20T12:00:00Z", "I", "a"),
			mkEvent("e2", "s", "g", 1, "2026-09-20T11:00:00Z", "I", "b"),
			mkEvent("e3", "s", "g", 0, "2026-09-20T10:00:00Z", "I", "c"),
		},
		searchTarget: []WorkerTargetResult{
			successTarget("t1", "w1", "3", "1"),
		},
		searchTrunc: true,
	}
	dialer := newFakeDialer()
	dialer.clients["w1"] = w1
	coord := New(resolver, dialer)

	res, err := coord.Export(context.Background(), Query{
		AuthorizedTargetIDs: []string{"t1"},
		PrincipalKey:        "user:1|role:10|targets:test",
		Budget:              QueryBudget{Limit: 1},
	})
	require.NoError(t, err)
	assert.True(t, res.ExportIncomplete)
	assert.Nil(t, res.Artifact)
	assert.True(t, res.BudgetExceeded || res.Cut)
}

func TestExportReusesSameViewAsSearch(t *testing.T) {
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: "t1", WorkerID: "w1", Readiness: ReadyOnline},
	}}
	w1 := &fakeWorker{
		workerID:    "w1",
		searchItems: []Event{mkEvent("e1", "s", "g", 1, "2026-09-20T12:00:00Z", "I", "x")},
		searchTarget: []WorkerTargetResult{
			successTarget("t1", "w1", "s/g:1", "1"),
		},
	}
	dialer := newFakeDialer()
	dialer.clients["w1"] = w1
	coord := New(resolver, dialer)

	q := Query{
		AuthorizedTargetIDs: []string{"t1"},
		PrincipalKey:        "user:1|role:10|targets:test",
		Budget:              QueryBudget{Limit: 50},
	}
	searchResp, err := coord.Search(context.Background(), q)
	require.NoError(t, err)

	exportQ := q
	exportQ.ViewID = searchResp.View.ViewID
	res, err := coord.Export(context.Background(), exportQ)
	require.NoError(t, err)
	assert.Equal(t, searchResp.View.ViewID, res.View.ViewID)
	assert.Equal(t, searchResp.View.TargetIDs, res.View.TargetIDs)
	assert.False(t, res.ExportIncomplete)
}

func TestUnsupportedWorkerNotSilentComplete(t *testing.T) {
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: "old", WorkerID: "w-legacy", Readiness: ReadyOnline},
	}}
	legacy := &fakeWorker{workerID: "w-legacy", searchUnsup: true}
	dialer := newFakeDialer()
	dialer.clients["w-legacy"] = legacy
	coord := New(resolver, dialer)

	resp, err := coord.Search(context.Background(), Query{
		AuthorizedTargetIDs: []string{"old"},
		PrincipalKey:        "user:1|role:10|targets:test",
		Budget:              QueryBudget{Limit: 10},
	})
	require.NoError(t, err)
	assert.False(t, resp.Coverage.Complete)
	require.Len(t, resp.Coverage.Targets, 1)
	assert.Equal(t, CoverageNotReady, resp.Coverage.Targets[0].State)
	assert.Contains(t, resp.Coverage.Targets[0].Reasons, "log_rpc_unsupported")
}

func TestViewReuseDoesNotReselectTargets(t *testing.T) {
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: "t1", WorkerID: "w1", Readiness: ReadyOnline},
		{ID: "t2", WorkerID: "w2", Readiness: ReadyOnline},
	}}
	w1 := &fakeWorker{
		workerID:    "w1",
		searchItems: []Event{mkEvent("e1", "s", "g", 1, "2026-09-20T12:00:00Z", "I", "x")},
		searchTarget: []WorkerTargetResult{
			successTarget("t1", "w1", "1", "1"),
		},
	}
	w2 := &fakeWorker{
		workerID: "w2",
		searchItems: []Event{
			mkEvent("e2", "s2", "g", 2, "2026-09-20T13:00:00Z", "I", "y"),
		},
		searchTarget: []WorkerTargetResult{
			successTarget("t2", "w2", "2", "1"),
		},
	}
	dialer := newFakeDialer()
	dialer.clients["w1"] = w1
	dialer.clients["w2"] = w2
	coord := New(resolver, dialer)

	view, err := coord.CreateView(context.Background(), Query{
		AuthorizedTargetIDs: []string{"t1", "t2"},
		PrincipalKey:        "user:1|role:10|targets:test",
		Budget:              QueryBudget{Limit: 10},
	})
	require.NoError(t, err)

	// 同 view 二次 Search：目标集合锁定
	resp, err := coord.Search(context.Background(), Query{
		AuthorizedTargetIDs: []string{"t1", "t2"},
		PrincipalKey:        "user:1|role:10|targets:test",
		ViewID:              view.ViewID,
		Budget:              QueryBudget{Limit: 10},
	})
	require.NoError(t, err)
	assert.Equal(t, view.ViewID, resp.View.ViewID)
	assert.ElementsMatch(t, []string{"t1", "t2"}, resp.View.TargetIDs)
	assert.Len(t, resp.Items, 2)
}

func TestMergeStreamsDeterministicTieBreak(t *testing.T) {
	// 相同 event_time：按 log_source_id ASC
	ts := "2026-09-20T12:00:00Z"
	s1 := EventStream{WorkerID: "w1", Items: []Event{
		mkEvent("b2", "src-b", "g1", 10, ts, "I", "b2"),
	}}
	s2 := EventStream{WorkerID: "w2", Items: []Event{
		mkEvent("a1", "src-a", "g1", 10, ts, "I", "a1"),
	}}
	rows, pageMore, byteCut := MergeStreams([]EventStream{s1, s2}, 0, 0)
	assert.False(t, pageMore)
	assert.False(t, byteCut)
	require.Len(t, rows, 2)
	assert.Equal(t, "a1", rows[0].EventID)
	assert.Equal(t, "b2", rows[1].EventID)
}

func TestBuildExportAllIncompleteReasons(t *testing.T) {
	view := View{Budget: QueryBudget{Limit: 1}}
	cov := Coverage{Complete: false, PartialReasons: []string{"t2:offline"}}
	res := BuildExport(view, cov, Quality{}, []Event{
		mkEvent("e1", "s", "g", 1, "2026-09-20T12:00:00Z", "I", "a"),
		mkEvent("e2", "s", "g", 0, "2026-09-20T11:00:00Z", "I", "b"),
	}, true, true)
	assert.True(t, res.ExportIncomplete)
	assert.Nil(t, res.Artifact)
	assert.True(t, res.BudgetExceeded)
	assert.True(t, res.Cut)
	assert.Contains(t, res.IncompleteReasons, "coverage_incomplete")
	assert.Contains(t, res.IncompleteReasons, "budget_exceeded")
}

// F-001：跨用户复用 viewId 必须拒绝。
func TestViewReuseRejectsForeignPrincipal(t *testing.T) {
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: "inst:1", WorkerID: "w1", Readiness: ReadyOnline},
	}}
	dialer := newFakeDialer()
	dialer.clients["w1"] = &fakeWorker{
		workerID:    "w1",
		searchItems: []Event{mkEvent("e1", "s", "g", 1, "2026-09-20T12:00:00Z", "I", "x")},
		searchTarget: []WorkerTargetResult{
			successTarget("inst:1", "w1", "1", "1"),
		},
	}
	coord := New(resolver, dialer)
	view, err := coord.CreateView(context.Background(), Query{
		AuthorizedTargetIDs: []string{"inst:1"},
		PrincipalKey:        "user:1|role:10|targets:a",
		Budget:              QueryBudget{Limit: 10},
	})
	require.NoError(t, err)

	// 其他用户猜到 viewId
	_, err = coord.Search(context.Background(), Query{
		AuthorizedTargetIDs: []string{"inst:1"},
		PrincipalKey:        "user:2|role:1|targets:a",
		ViewID:              view.ViewID,
		Budget:              QueryBudget{Limit: 10},
	})
	require.ErrorIs(t, err, ErrViewAuthz)

	// 同主体但授权集合收窄到不含 view 目标
	_, err = coord.Search(context.Background(), Query{
		AuthorizedTargetIDs: []string{"inst:9"},
		PrincipalKey:        "user:1|role:10|targets:a",
		ViewID:              view.ViewID,
		Budget:              QueryBudget{Limit: 10},
	})
	require.ErrorIs(t, err, ErrViewAuthz)
}

// F-006：复用 view 时固定查询条件变化必须拒绝。
func TestViewReuseRejectsChangedQueryDimensions(t *testing.T) {
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: "t1", WorkerID: "w1", Readiness: ReadyOnline},
	}}
	dialer := newFakeDialer()
	dialer.clients["w1"] = &fakeWorker{
		workerID:    "w1",
		searchItems: []Event{mkEvent("e1", "s", "g", 1, "2026-09-20T12:00:00Z", "I", "x")},
		searchTarget: []WorkerTargetResult{
			successTarget("t1", "w1", "1", "1"),
		},
	}
	coord := New(resolver, dialer)
	base := Query{
		AuthorizedTargetIDs: []string{"t1"},
		PrincipalKey:        "user:1|role:10|targets:test",
		FromUTC:             "2026-09-20T00:00:00Z",
		ToUTC:               "2026-09-21T00:00:00Z",
		Filter:              "error",
		OnlineOnly:          false,
		PermissionScope:     "instance",
		Budget:              QueryBudget{Limit: 10},
	}
	view, err := coord.CreateView(context.Background(), base)
	require.NoError(t, err)

	changedTime := base
	changedTime.ViewID = view.ViewID
	changedTime.FromUTC = "2026-09-19T00:00:00Z"
	_, err = coord.Search(context.Background(), changedTime)
	require.ErrorIs(t, err, ErrViewReuseMismatch)

	changedFilter := base
	changedFilter.ViewID = view.ViewID
	changedFilter.Filter = "warn"
	_, err = coord.Search(context.Background(), changedFilter)
	require.ErrorIs(t, err, ErrViewReuseMismatch)

	changedOnline := base
	changedOnline.ViewID = view.ViewID
	changedOnline.OnlineOnly = true
	_, err = coord.Search(context.Background(), changedOnline)
	require.ErrorIs(t, err, ErrViewReuseMismatch)

	changedScope := base
	changedScope.ViewID = view.ViewID
	changedScope.PermissionScope = "platform"
	_, err = coord.Search(context.Background(), changedScope)
	require.ErrorIs(t, err, ErrViewReuseMismatch)

	// 同条件复用成功
	ok := base
	ok.ViewID = view.ViewID
	_, err = coord.Search(context.Background(), ok)
	require.NoError(t, err)
}

// F-007：Router 将 ErrViewAuthz/ErrViewReuseMismatch 映射为 403/VIEW_STALE（非 500）。
func TestWriteFederationError_ViewAuthzMapping(t *testing.T) {
	// 纯错误映射契约：见 router/log_federation.go writeFederationError
	// 这里通过 errors.Is 语义锁定，HTTP 映射由 router 测试覆盖。
	require.ErrorIs(t, fmt.Errorf("%w: x", ErrViewAuthz), ErrViewAuthz)
	require.ErrorIs(t, fmt.Errorf("%w: y", ErrViewReuseMismatch), ErrViewReuseMismatch)
	require.NotErrorIs(t, ErrViewReuseMismatch, ErrViewAuthz)
}

func TestStatsAggregateMergeMath(t *testing.T) {
	a := StatsAggregate{Count: 2, Sum: 2, Min: 0.5, Max: 1.5, HasMinMax: true}
	b := StatsAggregate{Count: 6, Sum: 30, Min: 2, Max: 9, HasMinMax: true}
	a.Merge(b)
	assert.Equal(t, uint64(8), a.Count)
	assert.InDelta(t, 32.0, a.Sum, 1e-9)
	assert.InDelta(t, 0.5, a.Min, 1e-9)
	assert.InDelta(t, 9.0, a.Max, 1e-9)
	assert.InDelta(t, 4.0, a.Avg(), 1e-9)
	assert.False(t, math.IsNaN(a.Avg()))
}

// TestCoordinatorViewStoreIsBounded 锁定 CP 视图注册表有界（真机压测暴露无界增长）。
func TestCoordinatorViewStoreIsBounded(t *testing.T) {
	c := New(&fakeTargetResolver{}, nil)
	base := time.Now()
	for i := 0; i < maxRetainedViews+40; i++ {
		id := "cv" + strconv.Itoa(i)
		c.views[id] = View{ViewID: id, CreatedAt: base.Add(time.Duration(i) * time.Millisecond)}
	}
	c.mu.Lock()
	c.pruneViewsLocked()
	size := len(c.views)
	_, hasOldest := c.views["cv0"]
	_, hasNewest := c.views["cv"+strconv.Itoa(maxRetainedViews+39)]
	c.mu.Unlock()
	if size >= maxRetainedViews {
		t.Fatalf("CP view store must be below cap after prune: got %d", size)
	}
	if hasOldest {
		t.Fatal("oldest CP view should be evicted")
	}
	if !hasNewest {
		t.Fatal("newest CP view must be retained")
	}
}

// M-2 回归：Export 的累计字节必须跨页累加，且判定语义与逐页重算一致。
//
// 缺陷形态：原实现每页都对已收集的全部 items 从头重算 ApproxBytes，页数 p、总行数 n
// 时总量约 O(n²)。修复改为只对当前页增量累加；本用例锁定「累计值正确」这一不变量——
// 若增量累加漏页或在重置时机上出错，字节预算判定会偏离。
func TestExportAccumulatesBytesAcrossPages(t *testing.T) {
	// 每页上限由 DefaultPageLimit（200）决定；用数百行逼出多页。
	const rows = 500
	// 消息放大到千字节级：这样每页/跨页的字节量由消息长度主导，阈值可以取在
	// 「超过一页、不足两页」处，从而区分「跨页累加」与「每页重置」两种实现。
	const msgBytes = 1024
	big := strings.Repeat("x", msgBytes)
	items := make([]Event, 0, rows)
	for i := 0; i < rows; i++ {
		items = append(items, mkEvent(
			fmt.Sprintf("e%04d", i), "node:1", "g1", uint64(i+1),
			time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC).Add(time.Duration(i)*time.Minute).Format(time.RFC3339),
			"I", fmt.Sprintf("m%d-%s", i, big)))
	}
	resolver := &fakeTargetResolver{targets: []TargetInfo{{ID: "node:1", WorkerID: "w1", Readiness: ReadyOnline}}}
	dialer := newFakeDialer()
	dialer.clients["w1"] = &cursorWorker{id: "w1", target: "node:1", items: items}
	coord := New(resolver, dialer)

	t.Run("budget_sufficient_exports_all", func(t *testing.T) {
		res, err := coord.Export(context.Background(), Query{
			AuthorizedTargetIDs: []string{"node:1"},
			PrincipalKey:        "principal",
			Budget:              QueryBudget{Limit: rows + 10},
		})
		require.NoError(t, err)
		require.NotNil(t, res)
		require.False(t, res.ExportIncomplete, "预算充足时不应判为不完整")
		require.NotNil(t, res.Artifact, "完整导出应产生附件")
		require.Len(t, res.Items, rows, "跨页应取满全部行")
	})

	t.Run("stops_fetching_once_cumulative_bytes_exceed_budget", func(t *testing.T) {
		// 阈值取「超过一页、不足两页」的区间（实测：单页≈220600 字节，两页累计≈441200）。
		// 只有把各页字节**累计**起来才会在第二页越界并立即停止取页；若累计被重置为
		// 单页量，则第二页仍不越界、会继续取第三页——此时取到的行数更多，本断言即失败。
		// 这也是原实现的既有语义（原先每页重算累计，同样在第二页越界）。
		res, err := coord.Export(context.Background(), Query{
			AuthorizedTargetIDs: []string{"node:1"},
			PrincipalKey:        "principal",
			Budget:              QueryBudget{Limit: rows + 10, MaxBytes: 300_000},
		})
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.ExportIncomplete, "跨页累计超预算必须判为不完整")
		require.Equal(t, 2*DefaultPageLimit, len(res.Items),
			"累计超预算后应立即停止取页，而不是继续取满全部页")
		require.Nil(t, res.Artifact, "不完整时不得下发附件")
	})

	t.Run("tiny_byte_budget_is_incomplete", func(t *testing.T) {
		res, err := coord.Export(context.Background(), Query{
			AuthorizedTargetIDs: []string{"node:1"},
			PrincipalKey:        "principal",
			Budget:              QueryBudget{Limit: rows + 10, MaxBytes: 1},
		})
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.ExportIncomplete, "超过字节预算必须判为不完整")
		require.Nil(t, res.Artifact, "不完整时不得下发附件")
	})
}

// M-4A 回归：视图 ID 必须是不可预测的不透明标识。
//
// 缺陷形态：CP 与 Worker 都用「时间纳秒 + 低位时间/自增序号」生成 View ID，可被枚举。
// 视图复用依赖创建时的目标集合作为读取范围，猜中 ID 就能以更窄的当前授权复用更宽的
// 视图；且跨主体复用与未知 View 的响应可区分，构成存在性枚举侧信道。
func TestNewViewIDIsOpaqueAndUnique(t *testing.T) {
	const n = 200
	seen := make(map[string]struct{}, n)
	prev := ""
	for i := 0; i < n; i++ {
		id := NewViewID()
		_, dup := seen[id]
		require.False(t, dup, "视图 ID 不得重复")
		seen[id] = struct{}{}
		require.True(t, strings.HasPrefix(id, "cv_"), "应保留可读前缀")
		// 128 位随机数编码为 32 个 hex 字符。
		require.Len(t, strings.TrimPrefix(id, "cv_"), 32, "应为 128 位随机的 hex 表示")
		// 相邻生成的两个 ID 不得呈现共同的递增前缀（时间戳实现的典型特征）。
		if prev != "" && len(prev) == len(id) {
			common := 0
			for common < len(id) && prev[common] == id[common] {
				common++
			}
			require.Less(t, common, 8, "相邻 ID 不应共享长前缀（暗示可推导）")
		}
		prev = id
	}
}

// WarmSearch 保留当前与下一分钟的预热候选，但候选不等于新窗口安全分页凭据。
// 精确相同窗口保持命中；同分钟扩窗或下一分钟查询必须回源，防止跳过尚未读取的新行。
func TestWarmSearchExactWindowHitsButShiftedBucketsRefetch(t *testing.T) {
	worker := &fakeWorker{workerID: "w1",
		searchItems:  []Event{mkEvent("e1", "n", "g", 1, "2026-10-08T07:00:00Z", "INFO", "x")},
		searchTarget: []WorkerTargetResult{{TargetID: "node:1", State: CoverageSuccess, CatalogGeneration: "1"}}}
	dialer := newFakeDialer()
	dialer.clients["w1"] = worker
	coord := New(&fakeTargetResolver{targets: []TargetInfo{{ID: "node:1", WorkerID: "w1", Readiness: ReadyOnline}}}, dialer)

	base := Query{AuthorizedTargetIDs: []string{"node:1"}, PrincipalKey: "p",
		FromUTC: "2026-10-08T06:30:05Z", ToUTC: "2026-10-08T07:30:05Z",
		Budget: QueryBudget{Limit: 100}, Fast: true}
	_, err := coord.WarmSearch(context.Background(), base)
	require.NoError(t, err)

	worker.mu.Lock()
	afterWarm := worker.searchCalls
	worker.mu.Unlock()
	require.Equal(t, 1, afterWarm, "预热必须实际执行一次查询")

	// 精确窗口仍命中，预热候选的保留不改变原有热缓存。
	require.Len(t, coord.searchCache, 2, "保留当前与下一分钟桶的预热候选")
	_, err = coord.Search(context.Background(), base)
	require.NoError(t, err)
	worker.mu.Lock()
	exactCalls := worker.searchCalls
	worker.mu.Unlock()
	require.Equal(t, 1, exactCalls)
	// 同分钟的窗口变化必须回源，旧窗口不具备新窗口的安全排序前缀。
	same := base
	same.FromUTC, same.ToUTC = "2026-10-08T06:30:55Z", "2026-10-08T07:30:55Z"
	_, err = coord.Search(context.Background(), same)
	require.NoError(t, err)

	// 下一分钟的候选同样必须先回源，不能以旧窗口承诺完整或推进游标。
	next := base
	next.FromUTC, next.ToUTC = "2026-10-08T06:31:10Z", "2026-10-08T07:31:10Z"
	_, err = coord.Search(context.Background(), next)
	require.NoError(t, err)

	worker.mu.Lock()
	defer worker.mu.Unlock()
	require.Equal(t, 3, worker.searchCalls,
		"精确窗口命中，同分钟变化与下一分钟窗口都必须重新读取")
}

// 缓存 TTL 分档：短窗保持短档保新鲜；长窗（含无界 all）走长档以覆盖预热周期。
func TestSearchCacheTTLForWindowTiers(t *testing.T) {
	pendingTTL := func(from, to string) time.Duration {
		return searchCacheTTLFor(Query{FromUTC: from, ToUTC: to}, true)
	}
	require.Equal(t, searchCacheTTLPending, pendingTTL("2026-10-08T06:45:00Z", "2026-10-08T07:00:00Z"), "15m 短窗")
	require.Equal(t, searchCacheTTLPendingLong, pendingTTL("2026-10-08T06:00:00Z", "2026-10-08T07:00:00Z"), "1h")
	require.Equal(t, searchCacheTTLPendingLong, pendingTTL("2026-10-07T07:00:00Z", "2026-10-08T07:00:00Z"), "24h")
	require.Equal(t, searchCacheTTLPendingLong, pendingTTL("2026-10-01T07:00:00Z", "2026-10-08T07:00:00Z"), "7d")
	require.Equal(t, searchCacheTTLPendingLong, pendingTTL("", ""), "无界 all")
	require.Equal(t, searchCacheTTLCompletedLong,
		searchCacheTTLFor(Query{FromUTC: "2026-10-07T07:00:00Z", ToUTC: "2026-10-08T07:00:00Z"}, false), "长窗完整校验")
	require.Equal(t, searchCacheTTLCompleted,
		searchCacheTTLFor(Query{FromUTC: "2026-10-08T06:45:00Z", ToUTC: "2026-10-08T07:00:00Z"}, false), "短窗完整校验")
}

// 雪球回归：预热必须每轮真正扇出（BypassCache），不得命中自己上一轮的条目后
// 把旧结果（含启动早期 dial 失败的空结果）原样续写进新桶——那会让用户落进
// 这些桶时持续拿到 0 条/陈旧数据（2026-10-08 面板恒冷复盘）。
func TestWarmSearchBypassesOwnCacheAndRefreshes(t *testing.T) {
	worker := &fakeWorker{workerID: "w1",
		searchItems:  []Event{mkEvent("e1", "n", "g", 1, "2026-10-08T07:00:00Z", "INFO", "x")},
		searchTarget: []WorkerTargetResult{{TargetID: "node:1", State: CoverageSuccess, CatalogGeneration: "1"}}}
	dialer := newFakeDialer()
	dialer.clients["w1"] = worker
	coord := New(&fakeTargetResolver{targets: []TargetInfo{{ID: "node:1", WorkerID: "w1", Readiness: ReadyOnline}}}, dialer)

	base := Query{AuthorizedTargetIDs: []string{"node:1"}, PrincipalKey: "warm",
		FromUTC: "2026-10-08T06:30:05Z", ToUTC: "2026-10-08T07:30:05Z",
		Budget: QueryBudget{Limit: 100}, Fast: true}
	for i := 0; i < 3; i++ {
		q := base
		q.FromUTC, q.ToUTC = shiftMinutes(base.FromUTC, i), shiftMinutes(base.ToUTC, i)
		_, err := coord.WarmSearch(context.Background(), q)
		require.NoError(t, err)
	}
	worker.mu.Lock()
	defer worker.mu.Unlock()
	require.Equal(t, 3, worker.searchCalls,
		"每轮预热都必须真正扇出，不得命中自身旧条目（雪球）")
}

// authzFilteringResolver 只返回本次被请求的授权目标（贴近真实 resolver 的收敛语义）：
// 用于构造「两个不同授权集合」的场景，验证缓存不跨集合命中。
type authzFilteringResolver struct{ byID map[string]TargetInfo }

func (r authzFilteringResolver) Resolve(_ context.Context, ids []string) ([]TargetInfo, error) {
	out := make([]TargetInfo, 0, len(ids))
	for _, id := range ids {
		if t, ok := r.byID[id]; ok {
			out = append(out, t)
		}
	}
	return out, nil
}

// CP-1 回归：预热条目必须能被**同参的真实用户**命中。
//
// 预热器没有真实用户身份（占位 PrincipalKey/PermissionScope），若身份段参与缓存键，
// 预热条目与真实用户条目**永不同键** ⇒ 预热零命中，却仍按窗口周期对全部 Worker 全量扇出
// （与「限制宽窗查询抢占」的初衷相反）。本用例在旧行为（键含主体/scope）下必然失败：
// 用户查询会因未命中而二次扇出（searchCalls 2 ≠ 1）。
func TestWarmEntryHitsSameParamUserQueryAcrossPrincipals(t *testing.T) {
	worker := &fakeWorker{workerID: "w1",
		searchItems:  []Event{mkEvent("e1", "n", "g", 1, "2026-10-08T07:00:00Z", "INFO", "x")},
		searchTarget: []WorkerTargetResult{{TargetID: "node:1", State: CoverageSuccess, CatalogGeneration: "1"}}}
	dialer := newFakeDialer()
	dialer.clients["w1"] = worker
	coord := New(&fakeTargetResolver{targets: []TargetInfo{{ID: "node:1", WorkerID: "w1", Readiness: ReadyOnline}}}, dialer)

	// 预热器：身份为占位值，其余入参与用户请求逐字相同。
	warmQ := Query{AuthorizedTargetIDs: []string{"node:1"}, PrincipalKey: "warm", PermissionScope: "warm",
		FromUTC: "2026-10-08T06:30:05Z", ToUTC: "2026-10-08T07:30:05Z",
		Budget: QueryBudget{Limit: 100}, Fast: true}
	_, err := coord.WarmSearch(context.Background(), warmQ)
	require.NoError(t, err)
	worker.mu.Lock()
	require.Equal(t, 1, worker.searchCalls, "预热必须实际执行一次查询")
	worker.mu.Unlock()

	// 真实用户：同 targets/窗口/limit/Fast，仅身份不同 ⇒ 必须命中预热条目。
	userQ := warmQ
	userQ.PrincipalKey = "user:7|role:10|targets:deadbeef"
	userQ.PermissionScope = "platform_admin|role:admin|auth:1|nodes:cafe|targets:deadbeef"
	resp, err := coord.Search(context.Background(), userQ)
	require.NoError(t, err)
	worker.mu.Lock()
	defer worker.mu.Unlock()
	require.Equal(t, 1, worker.searchCalls, "预热后同参用户查询必须命中，不得再次扇出")
	require.Len(t, resp.Items, 1, "命中必须回放预热读到的行")
	// 命中不得把预热者的身份交给调用方：View 一律换绑为本次请求自己的视图。
	require.Equal(t, userQ.PrincipalKey, resp.View.PrincipalKey)
	require.Equal(t, userQ.PermissionScope, resp.View.PermissionScope)
	require.NotEqual(t, warmQ.PrincipalKey, resp.View.PrincipalKey, "不得回放预热者身份")
}

// CP-1 反向回归：去身份段后仍**不跨授权集合命中**（越权不可能）。
// 预热 inst:1 后查询 inst:2，必须重新扇出，且覆盖集只含本次授权目标。
func TestWarmEntryNotHitByDifferentAuthorizedSet(t *testing.T) {
	worker := &fakeWorker{workerID: "w1",
		searchItems: []Event{mkEvent("e1", "n", "g", 1, "2026-10-08T07:00:00Z", "INFO", "x")},
		searchTarget: []WorkerTargetResult{
			{TargetID: "node:1", State: CoverageSuccess, CatalogGeneration: "1"},
			{TargetID: "node:2", State: CoverageSuccess, CatalogGeneration: "1"},
		}}
	dialer := newFakeDialer()
	dialer.clients["w1"] = worker
	coord := New(authzFilteringResolver{byID: map[string]TargetInfo{
		"node:1": {ID: "node:1", WorkerID: "w1", Readiness: ReadyOnline},
		"node:2": {ID: "node:2", WorkerID: "w1", Readiness: ReadyOnline},
	}}, dialer)

	warmQ := Query{AuthorizedTargetIDs: []string{"node:1"}, PrincipalKey: "warm", PermissionScope: "warm",
		FromUTC: "2026-10-08T06:30:05Z", ToUTC: "2026-10-08T07:30:05Z",
		Budget: QueryBudget{Limit: 100}, Fast: true}
	_, err := coord.WarmSearch(context.Background(), warmQ)
	require.NoError(t, err)

	otherQ := warmQ
	otherQ.AuthorizedTargetIDs = []string{"node:2"}
	otherQ.PrincipalKey = "user:9|role:10|targets:cafebabe"
	resp, err := coord.Search(context.Background(), otherQ)
	require.NoError(t, err)
	worker.mu.Lock()
	defer worker.mu.Unlock()
	require.Equal(t, 2, worker.searchCalls, "不同授权集合不得命中预热条目，必须重新扇出")
	require.Len(t, resp.Coverage.Targets, 1)
	require.Equal(t, "node:2", resp.Coverage.Targets[0].TargetID, "命中条目不得把其它集合的目标带进来")
}

// Fast 首屏也必须保留已经观察到的 dial 失败，Pending 不能遮掉具体覆盖证据。
func TestFastSearchPreservesObservedCoverageFailures(t *testing.T) {
	dialer := newFakeDialer()
	coord := New(&fakeTargetResolver{targets: []TargetInfo{{ID: "node:1", WorkerID: "w1", Readiness: ReadyOnline}}}, dialer)
	resp, err := coord.Search(context.Background(), Query{
		AuthorizedTargetIDs: []string{"node:1"}, PrincipalKey: "p",
		FromUTC: "2026-10-08T06:30:05Z", ToUTC: "2026-10-08T07:30:05Z",
		Budget: QueryBudget{Limit: 100}, Fast: true,
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.True(t, resp.Coverage.Pending)
	require.NotEmpty(t, resp.Coverage.Targets)
	require.Equal(t, CoverageOffline, resp.Coverage.Targets[0].State)
	require.Contains(t, resp.Coverage.Targets[0].Reasons, "dial_failed")
}

// 空覆盖结果不得写入同参缓存：否则 CP 启动早期 dial 失败的空结果会被用户与
// 预热器持续命中（面板长期 0 条）。
func TestEmptyIncompleteResultIsNotCached(t *testing.T) {
	dialer := newFakeDialer() // 不注册任何 worker → dial 失败 → 空 items + 不完整覆盖
	coord := New(&fakeTargetResolver{targets: []TargetInfo{{ID: "node:1", WorkerID: "w1", Readiness: ReadyOnline}}}, dialer)
	q := Query{AuthorizedTargetIDs: []string{"node:1"}, PrincipalKey: "p",
		FromUTC: "2026-10-08T06:30:05Z", ToUTC: "2026-10-08T07:30:05Z", Budget: QueryBudget{Limit: 100}}
	resp, err := coord.Search(context.Background(), q)
	require.NoError(t, err)
	require.Empty(t, resp.Items)
	require.False(t, resp.Coverage.Complete)

	coord.searchCacheMu.Lock()
	defer coord.searchCacheMu.Unlock()
	require.Empty(t, coord.searchCache, "空覆盖结果不得写入同参缓存")
}

// reviewWindowWorker 只复用本包内存假 Worker，不打开网络连接。
type reviewWindowWorker struct{ *fakeWorker }

func (w *reviewWindowWorker) Search(ctx context.Context, req WorkerSearchRequest) (*WorkerSearchResponse, error) {
	resp, err := w.fakeWorker.Search(ctx, req)
	if err != nil {
		return nil, err
	}
	from := MustParseRFC3339(req.FromUTC)
	to := MustParseRFC3339(req.ToUTC)
	items := make([]Event, 0, len(resp.Items))
	for _, event := range resp.Items {
		ts := MustParseRFC3339(event.EventTimeUTC)
		if (from.IsZero() || !ts.Before(from)) && (to.IsZero() || ts.Before(to)) {
			items = append(items, event)
		}
	}
	resp.Items = items
	return resp, nil
}

func reviewCoordinator(items []Event) (*Coordinator, *fakeWorker) {
	worker := &fakeWorker{workerID: "review-worker", searchItems: items,
		searchTarget: []WorkerTargetResult{{TargetID: "inst:901", State: CoverageSuccess, CatalogGeneration: "100"}}}
	dialer := newFakeDialer()
	dialer.clients["review-worker"] = &reviewWindowWorker{worker}
	resolver := &fakeTargetResolver{targets: []TargetInfo{{ID: "inst:901", WorkerID: "review-worker", Readiness: ReadyOnline}}}
	return New(resolver, dialer), worker
}

func reviewCPQuery() Query {
	return Query{FromUTC: "2026-09-22T00:00:00Z", ToUTC: "2026-09-22T01:00:00Z",
		AuthorizedTargetIDs: []string{"inst:901"}, PrincipalKey: "user:review-a",
		PermissionScope: "scope:review-a", Budget: QueryBudget{Limit: 1}}
}

// 缓存命中不得把预热主体或其他主体的 View 交给当前调用方。
func TestReviewCacheViewBinding(t *testing.T) {
	cases := []struct {
		name      string
		warm      bool
		fast      bool
		scopeOnly bool
	}{
		{name: "不同主体Search", fast: false},
		{name: "预热主体到真实用户", warm: true, fast: true},
		{name: "同主体不同PermissionScope", fast: false, scopeOnly: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			coord, worker := reviewCoordinator([]Event{
				mkEvent("review-2", "review-source", "g1", 20, "2026-09-22T00:30:00Z", "INFO", "new"),
				mkEvent("review-1", "review-source", "g1", 10, "2026-09-22T00:20:00Z", "INFO", "old"),
			})
			firstQ := reviewCPQuery()
			firstQ.Fast = tc.fast
			var first *SearchResponse
			var err error
			if tc.warm {
				firstQ.PrincipalKey = "warm:review"
				first, err = coord.WarmSearch(context.Background(), firstQ)
			} else {
				first, err = coord.Search(context.Background(), firstQ)
			}
			require.NoError(t, err)
			require.NotNil(t, first)
			require.NotEmpty(t, first.NextCursor)

			secondQ := firstQ
			if tc.scopeOnly {
				secondQ.PermissionScope = "scope:review-b"
			} else {
				secondQ.PrincipalKey = "user:review-b"
			}
			second, err := coord.Search(context.Background(), secondQ)
			require.NoError(t, err)
			require.Equal(t, secondQ.PrincipalKey, second.View.PrincipalKey)
			require.Equal(t, secondQ.PermissionScope, second.View.PermissionScope)

			pageQ := secondQ
			pageQ.ViewID, pageQ.Cursor = second.View.ViewID, second.NextCursor
			_, err = coord.Search(context.Background(), pageQ)
			require.NoError(t, err)

			exportQ := secondQ
			exportQ.Fast = false
			exportQ.ViewID = second.View.ViewID
			_, err = coord.Export(context.Background(), exportQ)
			require.NoError(t, err)
			_ = worker
		})
	}
}

// 同一时间桶的缓存命中必须重绑精确窗口，并过滤下界之外的旧行。
func TestReviewCachedWindowBinding(t *testing.T) {
	for _, tc := range []struct {
		name  string
		warm  bool
		shift time.Duration
	}{
		{name: "预写下一分钟", warm: true, shift: time.Minute},
		{name: "同分钟截断", shift: 30 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			coord, _ := reviewCoordinator([]Event{
				mkEvent("before-lower-2", "review-source", "g1", 20, "2026-09-22T00:00:20Z", "INFO", "old2"),
				mkEvent("before-lower-1", "review-source", "g1", 10, "2026-09-22T00:00:10Z", "INFO", "old1"),
			})
			q := reviewCPQuery()
			var first *SearchResponse
			var err error
			if tc.warm {
				first, err = coord.WarmSearch(context.Background(), q)
			} else {
				first, err = coord.Search(context.Background(), q)
			}
			require.NoError(t, err)
			require.NotNil(t, first)
			require.NotEmpty(t, first.NextCursor)
			nextQ := q
			nextQ.FromUTC = MustParseRFC3339(q.FromUTC).Add(tc.shift).Format(time.RFC3339)
			nextQ.ToUTC = MustParseRFC3339(q.ToUTC).Add(tc.shift).Format(time.RFC3339)
			resp, err := coord.Search(context.Background(), nextQ)
			require.NoError(t, err)
			require.Equal(t, nextQ.FromUTC, resp.View.FromUTC)
			require.Equal(t, nextQ.ToUTC, resp.View.ToUTC)
			from, to := MustParseRFC3339(nextQ.FromUTC), MustParseRFC3339(nextQ.ToUTC)
			for _, event := range resp.Items {
				ts := MustParseRFC3339(event.EventTimeUTC)
				require.False(t, ts.Before(from))
				require.True(t, ts.Before(to))
			}
			pageQ := nextQ
			pageQ.ViewID, pageQ.Cursor = resp.View.ViewID, resp.NextCursor
			_, err = coord.Search(context.Background(), pageQ)
			require.NoError(t, err)
		})
	}
}

// 回归（B-3，2026-10-12 修复）：**零行窗口**的导出必须给出**非 nil** 附件。
//
// 缺陷形态：`bytes.Buffer{}.Bytes()` 在零写入时返回 `nil`（已实测），而 router 侧
// `blocks := ... || res.Artifact == nil` 把 nil 判为「导出未通过完整性校验」⇒
// 「窗口内 0 行 + 覆盖 complete + quality exact」这一**完全合法**的导出被谎报为不完整，
// 返回 JSON 而非 NDJSON，且没有任何可执行的补救动作（缩小范围/调大上限都无效）。
// 空窗口是常见场景（该实例该时段确实无日志），方向虽 fail-closed，但命中的是正常情形。
//
// 转红方式（实测）：把 `if res.Artifact == nil { res.Artifact = []byte{} }` 删掉 ⇒
// 断言①（附件必须非 nil）立即红。
func TestExportEmptyWindowYieldsNonNilArtifact(t *testing.T) {
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: "t1", WorkerID: "w1", Readiness: ReadyOnline},
	}}
	w1 := &fakeWorker{
		workerID: "w1",
		// 零事件，但覆盖完整（该窗口确实无日志）。
		searchItems: []Event{},
		searchTarget: []WorkerTargetResult{
			successTarget("t1", "w1", "s/g:1", "1"),
		},
	}
	dialer := newFakeDialer()
	dialer.clients["w1"] = w1
	coord := New(resolver, dialer)

	res, err := coord.Export(context.Background(), Query{
		AuthorizedTargetIDs: []string{"t1"},
		PrincipalKey:        "user:1|role:10|targets:test",
		Budget:              QueryBudget{Limit: 100},
	})
	require.NoError(t, err)

	// ① 核心断言：空窗口的附件必须非 nil（否则 router 会判 blocks=true 谎报不完整）。
	require.NotNil(t, res.Artifact,
		"零行窗口必须给出非 nil 附件：nil 会被 router 判为「导出未通过完整性校验」并返回 JSON 而非 NDJSON")
	require.Empty(t, res.Artifact, "空窗口的附件内容应为空")

	// ② 完整性判定不得因空窗口而翻转。
	assert.False(t, res.ExportIncomplete, "空窗口不是「导出不完整」")
	assert.True(t, res.Coverage.Complete, "前置：该窗口覆盖完整")
	assert.False(t, res.BudgetExceeded)
}

// M-3 回归：Worker 未上报质量时导出必须判为不完整且不产出附件。
//
// 缺陷形态：Worker 上报 nil 的 LogQuality（或未来枚举）经 qualityFromProto 解析为
// unspecified，而导出闸门只拦 unresolved/conflict/partial/unavailable ⇒ 放行，
// 最终在覆盖完整时交出一个「质量未知」的成功附件。数据本身可能不缺，但「这份导出
// 是否可信」没有任何来源断言过，属于典型的 fail-open。
//
// 转红方式（实测）：让 QualityBlocksExport 回退成只列举已知坏值的写法，
// 本用例的 ExportIncomplete / Artifact 断言立即红（旧行为：完整 + 有附件）。
func TestExportBlocksWhenWorkerOmitsQuality(t *testing.T) {
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: "t1", WorkerID: "w1", Readiness: ReadyOnline},
	}}
	w1 := &fakeWorker{
		workerID:    "w1",
		searchItems: []Event{mkEvent("e1", "s", "g", 1, "2026-09-20T12:00:00Z", "I", "hello")},
		searchTarget: []WorkerTargetResult{
			successTarget("t1", "w1", "s/g:1", "1"),
		},
		// 模拟 Worker 未上报 LogQuality：proto 为 nil 时适配层得到的就是零值 Quality。
		searchQuality: &Quality{},
	}
	dialer := newFakeDialer()
	dialer.clients["w1"] = w1
	coord := New(resolver, dialer)

	res, err := coord.Export(context.Background(), Query{
		AuthorizedTargetIDs: []string{"t1"},
		PrincipalKey:        "user:1|role:10|targets:test",
		Budget:              QueryBudget{Limit: 100},
	})
	require.NoError(t, err)

	assert.True(t, res.ExportIncomplete, "质量未知的导出不得判为完整")
	assert.Nil(t, res.Artifact, "质量未知时不得下发成功附件")
	assert.Contains(t, res.IncompleteReasons, "stats_unspecified",
		"阻断原因需可归因到「统计质量未指定」")
	// 覆盖本身是完整的：本用例证明质量闸门独立生效，不是被 coverage 顺带拦下。
	assert.True(t, res.Coverage.Complete, "前置：覆盖完整，阻断只能来自质量闸门")
}

// M-3 跨 Worker 回归：任一 Worker **未上报质量**时，另一个 Worker 的 exact 不得把它掩盖。
//
// 缺陷形态（本轮修复）：worstDuplicateQuality/worstStatsQuality 把 unspecified（含零值
// 空串与未来枚举）排在 **exact 之下**，于是「w1=exact、w2=未上报」被聚合成 exact，
// 导出闸门看到 exact 就放行——而 QualityBlocksExport 自身已是 fail-closed，这等于从
// **聚合侧**绕过它。单 Worker 场景此前能拦住，纯粹因为 stats 聚合种子恰好是空串：
// 那是种子在替聚合结果表态，属另一个缺陷（种子不该参与语义，见修复后的显式种子）。
//
// 转红方式（实测）：把 worstDuplicateQuality/worstStatsQuality 的 rank 改回
// default:return 0 的旧写法（unspecified 落在 exact 之下），本用例的
// ExportIncomplete / Artifact / IncompleteReasons 断言立即红。
func TestExportBlocksWhenAnyWorkerOmitsQuality(t *testing.T) {
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: "inst:1", WorkerID: "w1", Readiness: ReadyOnline},
		{ID: "inst:2", WorkerID: "w2", Readiness: ReadyOnline},
	}}
	// w1 正常上报 exact/exact；w2 模拟旧版 Worker / proto 缺省 ⇒ 零值 Quality。
	w1 := &fakeWorker{workerID: "w1",
		searchItems:  []Event{mkEvent("e1", "inst:1/stdout", "g1", 1, "2026-09-20T12:00:00Z", "INFO", "ok")},
		searchTarget: []WorkerTargetResult{successTarget("inst:1", "w1", "1", "1")}}
	w2 := &fakeWorker{workerID: "w2",
		searchItems:   []Event{mkEvent("e2", "inst:2/stdout", "g1", 1, "2026-09-20T12:00:01Z", "INFO", "ok")},
		searchTarget:  []WorkerTargetResult{successTarget("inst:2", "w2", "1", "1")},
		searchQuality: &Quality{}} // 未上报质量
	dialer := newFakeDialer()
	dialer.clients["w1"] = w1
	dialer.clients["w2"] = w2
	coord := New(resolver, dialer)

	res, err := coord.Export(context.Background(), Query{
		AuthorizedTargetIDs: []string{"inst:1", "inst:2"},
		PrincipalKey:        "user:1|role:10|targets:test",
		Budget:              QueryBudget{Limit: 100},
	})
	require.NoError(t, err)

	assert.True(t, res.ExportIncomplete, "任一 Worker 未上报质量时导出必须判为不完整")
	assert.Nil(t, res.Artifact, "未上报质量的来源不得被另一个 Worker 的 exact 掩盖后放行")
	assert.True(t, res.Coverage.Complete, "前置：覆盖完整，阻断只能来自质量闸门")
	// 两个维度都是「未上报」，阻断原因必须可归因（rather than 只丢一个笼统码）。
	assert.Contains(t, res.IncompleteReasons, "quality_unspecified",
		"重复质量未上报必须被聚合成 unspecified 并阻断")
	assert.Contains(t, res.IncompleteReasons, "stats_unspecified",
		"统计质量未上报必须被聚合成 unspecified 并阻断")
}

// 反向约束（防过度收紧）：全部 Worker 都上报 exact/exact 时导出必须照常放行。
//
// 为什么必须有这条：把 unspecified 提到 exact 之上后，若聚合**种子**仍是零值空串
// （fanoutSearch 的 stats 种子、Export 的 exportQuality 初值），种子本身会被解析成
// unspecified ⇒ **每次** Search/Export 都被判不完整，全 exact 的集群再也导不出任何东西。
// 种子必须显式表示「尚无 Worker 表态时先按最好」。
//
// 转红方式（实测）：把 fanoutSearch 的 StatsQuality 种子或 Export 的 exportQuality
// 初值改回零值，本用例立即红（Artifact 变 nil）。
func TestExportPassesWhenAllWorkersReportExact(t *testing.T) {
	resolver := &fakeTargetResolver{targets: []TargetInfo{
		{ID: "inst:1", WorkerID: "w1", Readiness: ReadyOnline},
		{ID: "inst:2", WorkerID: "w2", Readiness: ReadyOnline},
	}}
	w1 := &fakeWorker{workerID: "w1",
		searchItems:  []Event{mkEvent("e1", "inst:1/stdout", "g1", 1, "2026-09-20T12:00:00Z", "INFO", "ok")},
		searchTarget: []WorkerTargetResult{successTarget("inst:1", "w1", "1", "1")}}
	w2 := &fakeWorker{workerID: "w2",
		searchItems:  []Event{mkEvent("e2", "inst:2/stdout", "g1", 1, "2026-09-20T12:00:01Z", "INFO", "ok")},
		searchTarget: []WorkerTargetResult{successTarget("inst:2", "w2", "1", "1")}}
	dialer := newFakeDialer()
	dialer.clients["w1"] = w1
	dialer.clients["w2"] = w2
	coord := New(resolver, dialer)

	// 先经 Search 断言聚合结果本身是 exact/exact：否则「放行」只能证明闸门被削弱。
	searchResp, err := coord.Search(context.Background(), Query{
		AuthorizedTargetIDs: []string{"inst:1", "inst:2"},
		PrincipalKey:        "user:1|role:10|targets:test",
		Budget:              QueryBudget{Limit: 100},
	})
	require.NoError(t, err)
	assert.Equal(t, DupExact, ParseDuplicateQuality(string(searchResp.Quality.DuplicateQuality)),
		"全 exact 场景的聚合重复质量必须是 exact")
	assert.Equal(t, StatsQExact, ParseStatsQuality(string(searchResp.Quality.StatsQuality)),
		"全 exact 场景的聚合统计质量必须是 exact（种子不得引入 unspecified）")

	res, err := coord.Export(context.Background(), Query{
		AuthorizedTargetIDs: []string{"inst:1", "inst:2"},
		PrincipalKey:        "user:1|role:10|targets:test",
		Budget:              QueryBudget{Limit: 100},
	})
	require.NoError(t, err)
	assert.False(t, res.ExportIncomplete, "全 exact 的导出必须判为完整")
	assert.NotNil(t, res.Artifact, "全 exact 的导出必须下发成功附件")
}

// 首条日志写入后，刷新要能立即看到它，不能复用采集器刚启动时尚待校验的空页。
func TestFirstLogVisibleAfterPendingEmptyPage(t *testing.T) {
	for _, warm := range []bool{false, true} {
		name := "search"
		if warm {
			name = "warm"
		}
		t.Run(name, func(t *testing.T) {
			worker := &fakeWorker{workerID: "w1", searchTarget: []WorkerTargetResult{
				{TargetID: "inst:1", State: CoverageSuccess, CatalogGeneration: "1"},
			}}
			dialer := newFakeDialer()
			dialer.clients["w1"] = worker
			coord := New(&fakeTargetResolver{targets: []TargetInfo{{ID: "inst:1", WorkerID: "w1", Readiness: ReadyOnline}}}, dialer)
			q := Query{AuthorizedTargetIDs: []string{"inst:1"}, PrincipalKey: "p", Budget: QueryBudget{Limit: 3}, Fast: true}
			lookup := coord.Search
			if warm {
				lookup = coord.WarmSearch
			}
			empty, err := lookup(t.Context(), q)
			require.NoError(t, err)
			require.Empty(t, empty.Items)
			require.True(t, empty.Coverage.Complete)
			require.True(t, empty.Coverage.Pending)
			worker.mu.Lock()
			worker.searchItems = []Event{mkEvent("first", "inst:1/file", "1", 1, "2026-10-08T07:00:00Z", "INFO", "")}
			worker.mu.Unlock()
			for range 2 {
				result, err := coord.Search(t.Context(), q)
				require.NoError(t, err)
				require.Len(t, result.Items, 1)
				require.Equal(t, "first", result.Items[0].EventID)
			}
			worker.mu.Lock()
			defer worker.mu.Unlock()
			require.Equal(t, 2, worker.searchCalls)
		})
	}
}
