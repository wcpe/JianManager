package service

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

const (
	barrierEventStatePreparing         = "preparing"
	barrierEventStateDecision          = "decision"
	barrierEventStateReleaseDispatched = "release_dispatched"
	barrierEventStateReleaseAccepted   = "release_accepted"
	barrierEventStateReleased          = "released"
	barrierEventStateTimedOut          = "timed_out"
	barrierEventStateCancelled         = "cancelled"
	barrierEventStateFailed            = "failed"
	barrierEventSourceScenario         = "scenario"
	barrierEventReasonDeadlineExceeded = "barrier_deadline_exceeded"
	barrierEventReasonRunStopped       = "run_stopped"
	barrierEventAffectedChunkSize      = 100
	barrierEventDecisionRelease        = "release"
	barrierEventDecisionFail           = "fail"
	barrierSignalTypeRelease           = "barrier-release"
)

type botLoadBarrierEventPayload struct {
	StageIndex       int      `json:"stageIndex"`
	CohortKey        string   `json:"cohortKey,omitempty"`
	BarrierKey       string   `json:"barrierKey"`
	Round            int64    `json:"round"`
	Expected         int      `json:"expected"`
	Arrived          int      `json:"arrived"`
	Released         int      `json:"released"`
	TimedOut         int      `json:"timedOut"`
	Source           string   `json:"source"`
	ScenarioDeadline string   `json:"scenarioDeadlineAt,omitempty"`
	State            string   `json:"state"`
	Decision         string   `json:"decision,omitempty"`
	DecidedAt        string   `json:"decidedAt,omitempty"`
	ReleaseAt        string   `json:"releaseAt,omitempty"`
	Reason           string   `json:"reason,omitempty"`
	AffectedBotUUIDs []string `json:"affectedBotUuids,omitempty"`
	ChunkIndex       *int     `json:"chunkIndex,omitempty"`
	ChunkCount       *int     `json:"chunkCount,omitempty"`
}

type barrierRunEventState struct {
	scope     BarrierScope
	sessionID uint
	runUUID   string
	stepID    string
	deadline  time.Time

	expected int
	arrived  int

	expectedBots map[string]struct{}
	arrivedBots  map[string]struct{}

	releasedBots        map[string]struct{}
	timedOutBots        map[string]struct{}
	terminalBots        map[string]struct{}
	timedOutEmittedBots map[string]struct{}

	releasedCount     int
	timedOutCount     int
	releasedEmitted   int
	timedOutEmitted   int
	releasedEmittedAt time.Time

	prepared         bool
	decision         string
	decidedAt        time.Time
	releaseAt        time.Time
	failReason       string
	dispatchedAt     time.Time
	acceptedAt       time.Time
	failEmitted      bool
	cancelledEmitted bool
	closed           bool
}

type barrierStepIndexKey struct {
	runUUID string
	stepID  string
}

type barrierRunEventRecorder struct {
	db     *gorm.DB
	mu     sync.Mutex
	states map[BarrierScope]*barrierRunEventState
	byStep map[barrierStepIndexKey][]BarrierScope
}

func newBarrierRunEventRecorder(db *gorm.DB) *barrierRunEventRecorder {
	if db == nil {
		return nil
	}
	return &barrierRunEventRecorder{
		db:     db,
		states: make(map[BarrierScope]*barrierRunEventState),
		byStep: make(map[barrierStepIndexKey][]BarrierScope),
	}
}

func (r *barrierRunEventRecorder) Scopes() []BarrierScope {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	scopes := make([]BarrierScope, 0, len(r.states))
	for scope := range r.states {
		scopes = append(scopes, scope)
	}
	sortBarrierScopes(scopes)
	return scopes
}

func (r *barrierRunEventRecorder) ScopesForRun(runID string) []BarrierScope {
	if r == nil || runID == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	scopes := make([]BarrierScope, 0)
	for scope := range r.states {
		if scope.RunID == runID {
			scopes = append(scopes, scope)
		}
	}
	sortBarrierScopes(scopes)
	return scopes
}

func (r *barrierRunEventRecorder) ScopesForStep(runUUID, stepID string) []BarrierScope {
	if r == nil || runUUID == "" || stepID == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	scopes := append([]BarrierScope(nil), r.byStep[barrierStepIndexKey{runUUID: runUUID, stepID: stepID}]...)
	sortBarrierScopes(scopes)
	return scopes
}

// Prepare 在期望 Bot 集合首次冻结时写 preparing，重复到达保持幂等。
func (r *barrierRunEventRecorder) Prepare(
	ctx context.Context,
	sessionID uint,
	runUUID, stepID string,
	scope BarrierScope,
	snapshot BarrierSnapshot,
	hasSnapshot bool,
	now time.Time,
) error {
	if r == nil || r.db == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	state, err := r.ensureStateLocked(ctx, sessionID, runUUID, stepID, scope)
	if err != nil {
		return err
	}
	if hasSnapshot {
		syncBarrierRunEventSnapshot(state, snapshot)
	}
	if state.closed || state.prepared || state.decision != "" || state.cancelledEmitted {
		return nil
	}
	payload := r.basePayloadLocked(state)
	payload.State = barrierEventStatePreparing
	if err := r.writeEvent(r.db.WithContext(ctx), state, payload, now); err != nil {
		return err
	}
	state.prepared = true
	return nil
}

// ObserveArrival 记录到达结果，并在阈值释放或超时失败时写 decision。
func (r *barrierRunEventRecorder) ObserveArrival(
	ctx context.Context,
	scope BarrierScope,
	result BarrierResult,
	snapshot BarrierSnapshot,
	hasSnapshot bool,
	now time.Time,
) error {
	if r == nil || r.db == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	state := r.states[scope]
	if state == nil {
		return nil
	}
	if hasSnapshot {
		syncBarrierRunEventSnapshot(state, snapshot)
	}
	if state.closed || state.cancelledEmitted || state.failEmitted {
		return nil
	}
	if result.Decision == BarrierTimedOut {
		return r.failAndTimeoutLocked(ctx, state, barrierEventReasonDeadlineExceeded, now)
	}
	switch result.Decision {
	case BarrierReleased, BarrierAlreadyReleased, BarrierReleasedOnTimeout:
		releaseAtUnixMS := int64(0)
		if result.Release != nil {
			releaseAtUnixMS = result.Release.ReleaseAtUnixMS
		} else if hasSnapshot {
			releaseAtUnixMS = snapshot.ReleaseAtUnixMS
		}
		if releaseAtUnixMS > 0 {
			return r.decideReleaseLocked(ctx, state, releaseAtUnixMS, now)
		}
	}
	if hasSnapshot && snapshot.TimedOut {
		return r.failAndTimeoutLocked(ctx, state, barrierEventReasonDeadlineExceeded, now)
	}
	if hasSnapshot && snapshot.SignalType == barrierSignalTypeRelease && snapshot.ReleaseAtUnixMS > 0 {
		return r.decideReleaseLocked(ctx, state, snapshot.ReleaseAtUnixMS, now)
	}
	return nil
}

// ObserveSchedulerState 在集中调度扫描时补写释放或超时决策。
func (r *barrierRunEventRecorder) ObserveSchedulerState(
	ctx context.Context,
	scope BarrierScope,
	snapshot BarrierSnapshot,
	hasSnapshot bool,
	now time.Time,
) error {
	if r == nil || r.db == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	state := r.states[scope]
	if state == nil || state.closed || !hasSnapshot {
		return nil
	}
	if state.cancelledEmitted || state.failEmitted {
		return nil
	}
	syncBarrierRunEventSnapshot(state, snapshot)
	if snapshot.TimedOut ||
		(snapshot.TimeoutPolicy == "fail" && snapshot.FailureAtUnixMS > 0 && now.UnixMilli() >= snapshot.FailureAtUnixMS) {
		return r.failAndTimeoutLocked(ctx, state, barrierEventReasonDeadlineExceeded, now)
	}
	if snapshot.SignalType == barrierSignalTypeRelease && snapshot.ReleaseAtUnixMS > 0 {
		return r.decideReleaseLocked(ctx, state, snapshot.ReleaseAtUnixMS, now)
	}
	return nil
}

// ObserveReleaseDispatched 在发起 Release RPC 前写 decision 与 release_dispatched。
func (r *barrierRunEventRecorder) ObserveReleaseDispatched(
	ctx context.Context,
	scope BarrierScope,
	snapshot BarrierSnapshot,
	hasSnapshot bool,
	now time.Time,
) error {
	if r == nil || r.db == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	state := r.states[scope]
	if state == nil || state.closed || state.cancelledEmitted || state.failEmitted {
		return nil
	}
	if hasSnapshot {
		syncBarrierRunEventSnapshot(state, snapshot)
	}
	if snapshot.SignalType != barrierSignalTypeRelease {
		return nil
	}
	releaseAt := snapshotReleaseAt(state, snapshot, hasSnapshot)
	if releaseAt.IsZero() {
		return nil
	}
	if err := r.decideReleaseLocked(ctx, state, releaseAt.UnixMilli(), now); err != nil {
		return err
	}
	if state.dispatchedAt.Equal(releaseAt) {
		return nil
	}
	payload := r.basePayloadLocked(state)
	payload.State = barrierEventStateReleaseDispatched
	payload.DecidedAt = formatBarrierEventTime(state.decidedAt)
	payload.ReleaseAt = formatBarrierEventTime(releaseAt)
	if err := r.writeEvent(r.db.WithContext(ctx), state, payload, now); err != nil {
		return err
	}
	state.dispatchedAt = releaseAt
	return nil
}

// ObserveReleaseAccepted 在释放回执全部收敛后写 release_accepted，不增加 released。
func (r *barrierRunEventRecorder) ObserveReleaseAccepted(
	ctx context.Context,
	scope BarrierScope,
	snapshot BarrierSnapshot,
	hasSnapshot bool,
	now time.Time,
) error {
	if r == nil || r.db == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	state := r.states[scope]
	if state == nil || state.closed || state.cancelledEmitted || state.failEmitted {
		return nil
	}
	if hasSnapshot {
		syncBarrierRunEventSnapshot(state, snapshot)
	}
	if snapshot.SignalType != barrierSignalTypeRelease {
		return nil
	}
	releaseAt := snapshotReleaseAt(state, snapshot, hasSnapshot)
	if releaseAt.IsZero() || state.decision != barrierEventDecisionRelease || !state.dispatchedAt.Equal(releaseAt) {
		return nil
	}
	if state.acceptedAt.Equal(releaseAt) {
		return nil
	}
	payload := r.basePayloadLocked(state)
	payload.State = barrierEventStateReleaseAccepted
	payload.DecidedAt = formatBarrierEventTime(state.decidedAt)
	payload.ReleaseAt = formatBarrierEventTime(releaseAt)
	if err := r.writeEvent(r.db.WithContext(ctx), state, payload, now); err != nil {
		return err
	}
	state.acceptedAt = releaseAt
	return nil
}

// ObserveActionTerminal 根据屏障动作终态累计 released/timedOut，并在收束时写终局快照。
func (r *barrierRunEventRecorder) ObserveActionTerminal(
	ctx context.Context,
	scope BarrierScope,
	botUUID string,
	status, errorCode string,
	snapshot BarrierSnapshot,
	hasSnapshot bool,
	now time.Time,
) error {
	if r == nil || r.db == nil || botUUID == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	state := r.states[scope]
	if state == nil || state.closed || state.cancelledEmitted {
		return nil
	}
	if hasSnapshot {
		syncBarrierRunEventSnapshot(state, snapshot)
	}
	state.terminalBots[botUUID] = struct{}{}
	if status == string(model.BotLoadActionSucceeded) {
		if state.decision == barrierEventDecisionFail {
			return nil
		}
		if _, timedOut := state.timedOutBots[botUUID]; !timedOut {
			state.releasedBots[botUUID] = struct{}{}
			state.releasedCount = maxInt(state.releasedCount, len(state.releasedBots))
		}
	} else if _, released := state.releasedBots[botUUID]; !released {
		state.timedOutBots[botUUID] = struct{}{}
		state.timedOutCount = maxInt(state.timedOutCount, len(state.timedOutBots))
	}

	if status != string(model.BotLoadActionSucceeded) && state.decision != barrierEventDecisionFail {
		delta := make([]string, 0)
		for bot := range state.timedOutBots {
			if _, emitted := state.timedOutEmittedBots[bot]; !emitted {
				delta = append(delta, bot)
			}
		}
		if len(delta) > 0 {
			sort.Strings(delta)
			reason := errorCode
			if reason == "" {
				reason = ActionErrorBarrierTimeout
			}
			totalTimedOut := maxInt(state.timedOutCount, len(state.timedOutBots))
			if err := r.writeTimedOutChunksLocked(ctx, state, delta, reason, totalTimedOut, now); err != nil {
				state.timedOutBots = removeBarrierSet(state.timedOutBots, botUUID)
				state.timedOutCount = maxInt(state.timedOutCount, len(state.timedOutBots))
				return err
			}
			for _, bot := range delta {
				state.timedOutEmittedBots[bot] = struct{}{}
			}
			state.timedOutEmitted = maxInt(state.timedOutEmitted, totalTimedOut)
		}
	}

	if state.decision == barrierEventDecisionRelease &&
		state.releasedCount > state.releasedEmitted &&
		barrierAllArrivedTerminal(state) {
		if err := r.writeReleasedLocked(ctx, state, now); err != nil {
			return err
		}
	}
	if state.decision == barrierEventDecisionRelease && barrierAllExpectedResolved(state) {
		if state.releasedCount > state.releasedEmitted {
			if err := r.writeReleasedLocked(ctx, state, now); err != nil {
				return err
			}
		}
		state.closed = true
		r.removeStateLocked(scope)
	}
	return nil
}

// ObserveCancellation 在人工停止/取消运行时为尚未收束的屏障写分块 cancelled。
func (r *barrierRunEventRecorder) ObserveCancellation(ctx context.Context, runID string, now time.Time) error {
	if r == nil || r.db == nil || runID == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	scopes := make([]BarrierScope, 0)
	for scope := range r.states {
		if scope.RunID == runID {
			scopes = append(scopes, scope)
		}
	}
	sortBarrierScopes(scopes)
	var errs []error
	for _, scope := range scopes {
		state := r.states[scope]
		if state == nil || state.closed || state.cancelledEmitted || state.failEmitted {
			continue
		}
		if state.decision == barrierEventDecisionRelease && state.releasedCount > state.releasedEmitted {
			if err := r.writeReleasedLocked(ctx, state, now); err != nil {
				errs = append(errs, err)
			}
		}
		affected := barrierPendingAffectedBots(state)
		if len(affected) > 0 {
			totalTimedOut := maxInt(state.timedOutCount, len(state.timedOutBots))
			if err := r.writeCancelledChunksLocked(ctx, state, affected, totalTimedOut, now); err != nil {
				errs = append(errs, err)
				continue
			}
			state.cancelledEmitted = true
		}
	}
	for _, scope := range scopes {
		r.removeStateLocked(scope)
	}
	return joinBarrierEventErrors(errs)
}

func (r *barrierRunEventRecorder) ensureStateLocked(
	ctx context.Context,
	sessionID uint,
	runUUID, stepID string,
	scope BarrierScope,
) (*barrierRunEventState, error) {
	if state := r.states[scope]; state != nil {
		if state.stepID == "" && stepID != "" {
			state.stepID = stepID
			r.indexStepLocked(state)
		}
		if state.sessionID == 0 && sessionID > 0 {
			state.sessionID = sessionID
		}
		if state.runUUID == "" && runUUID != "" {
			state.runUUID = runUUID
		}
		return state, nil
	}
	state := &barrierRunEventState{
		scope: scope, sessionID: sessionID, runUUID: runUUID, stepID: stepID,
		expectedBots:        make(map[string]struct{}),
		arrivedBots:         make(map[string]struct{}),
		releasedBots:        make(map[string]struct{}),
		timedOutBots:        make(map[string]struct{}),
		terminalBots:        make(map[string]struct{}),
		timedOutEmittedBots: make(map[string]struct{}),
	}
	if err := r.loadPersistedLocked(ctx, state); err != nil {
		return nil, err
	}
	r.states[scope] = state
	r.indexStepLocked(state)
	return state, nil
}

func (r *barrierRunEventRecorder) indexStepLocked(state *barrierRunEventState) {
	if state == nil || state.stepID == "" {
		return
	}
	key := barrierStepIndexKey{runUUID: state.runUUID, stepID: state.stepID}
	for _, existing := range r.byStep[key] {
		if existing == state.scope {
			return
		}
	}
	r.byStep[key] = append(r.byStep[key], state.scope)
}

func (r *barrierRunEventRecorder) removeStateLocked(scope BarrierScope) {
	state := r.states[scope]
	if state == nil {
		return
	}
	delete(r.states, scope)
	key := barrierStepIndexKey{runUUID: state.runUUID, stepID: state.stepID}
	if len(r.byStep[key]) == 0 {
		return
	}
	remaining := make([]BarrierScope, 0, len(r.byStep[key]))
	for _, existing := range r.byStep[key] {
		if existing != scope {
			remaining = append(remaining, existing)
		}
	}
	if len(remaining) == 0 {
		delete(r.byStep, key)
		return
	}
	r.byStep[key] = remaining
}

func (r *barrierRunEventRecorder) loadPersistedLocked(ctx context.Context, state *barrierRunEventState) error {
	if r.db == nil {
		return nil
	}
	query := r.db.WithContext(ctx).
		Where("stress_session_id = ? AND type = ? AND stage_index = ?",
			state.sessionID, model.BotLoadRunEventBarrier, state.scope.StageIndex)
	if state.stepID != "" {
		query = query.Where("step_id = ?", state.stepID)
	}
	var rows []model.BotLoadRunEvent
	if err := query.Order("id ASC").Find(&rows).Error; err != nil {
		return fmt.Errorf("读取既有屏障运行事件失败: %w", err)
	}
	for _, row := range rows {
		payload := decodeJSONMap(row.PayloadJSON)
		if barrierPayloadString(payload, "barrierKey") != state.scope.BarrierKey {
			continue
		}
		if int64Value(payload["round"]) != state.scope.Round {
			continue
		}
		if cohort := barrierPayloadString(payload, "cohortKey"); cohort != "" && cohort != state.scope.CohortKey {
			continue
		}
		state.expected = maxInt(state.expected, int(int64Value(payload["expected"])))
		state.arrived = maxInt(state.arrived, int(int64Value(payload["arrived"])))
		state.releasedCount = maxInt(state.releasedCount, int(int64Value(payload["released"])))
		state.timedOutCount = maxInt(state.timedOutCount, int(int64Value(payload["timedOut"])))
		if deadline := parseBarrierEventTime(barrierPayloadString(payload, "scenarioDeadlineAt")); !deadline.IsZero() {
			state.deadline = deadline
		}
		switch barrierPayloadString(payload, "state") {
		case barrierEventStatePreparing:
			state.prepared = true
		case barrierEventStateDecision:
			state.decidedAt = parseBarrierEventTime(barrierPayloadString(payload, "decidedAt"))
			switch barrierPayloadString(payload, "decision") {
			case barrierEventDecisionRelease:
				state.decision = barrierEventDecisionRelease
				state.releaseAt = parseBarrierEventTime(barrierPayloadString(payload, "releaseAt"))
			case barrierEventDecisionFail:
				state.decision = barrierEventDecisionFail
				state.failReason = barrierPayloadString(payload, "reason")
				state.failEmitted = true
			}
		case barrierEventStateReleaseDispatched:
			if at := parseBarrierEventTime(barrierPayloadString(payload, "releaseAt")); !at.IsZero() {
				state.dispatchedAt = at
			}
			if state.decidedAt.IsZero() {
				state.decidedAt = parseBarrierEventTime(barrierPayloadString(payload, "decidedAt"))
			}
		case barrierEventStateReleaseAccepted:
			if at := parseBarrierEventTime(barrierPayloadString(payload, "releaseAt")); !at.IsZero() {
				state.acceptedAt = at
			}
		case barrierEventStateReleased:
			state.releasedEmitted = maxInt(state.releasedEmitted, int(int64Value(payload["released"])))
			state.releasedEmittedAt = parseBarrierEventTime(barrierPayloadString(payload, "decidedAt"))
			if state.releaseAt.IsZero() {
				state.releaseAt = parseBarrierEventTime(barrierPayloadString(payload, "releaseAt"))
			}
		case barrierEventStateTimedOut:
			if affected, ok := payload["affectedBotUuids"].([]any); ok {
				for _, item := range affected {
					if botUUID, ok := item.(string); ok && botUUID != "" {
						state.timedOutEmittedBots[botUUID] = struct{}{}
						state.timedOutBots[botUUID] = struct{}{}
					}
				}
			}
			state.timedOutEmitted = maxInt(
				maxInt(state.timedOutEmitted, int(int64Value(payload["timedOut"]))),
				len(state.timedOutEmittedBots),
			)
		case barrierEventStateCancelled:
			state.cancelledEmitted = true
		}
	}
	if err := r.loadTerminalActionsLocked(ctx, state); err != nil {
		return err
	}
	state.releasedCount = maxInt(state.releasedCount, len(state.releasedBots))
	state.timedOutCount = maxInt(state.timedOutCount, len(state.timedOutBots))
	if state.failEmitted || state.cancelledEmitted {
		state.closed = true
	} else if state.expected > 0 && state.releasedEmitted >= state.releasedCount &&
		state.releasedCount+state.timedOutCount >= state.expected {
		state.closed = true
	}
	return nil
}

func (r *barrierRunEventRecorder) loadTerminalActionsLocked(ctx context.Context, state *barrierRunEventState) error {
	if r.db == nil || state == nil || state.stepID == "" {
		return nil
	}
	type terminalActionRow struct {
		UUID   string
		Status string
	}
	var rows []terminalActionRow
	err := r.db.WithContext(ctx).Table("bot_load_action_results AS results").
		Select("bots.uuid AS uuid, results.status AS status").
		Joins("JOIN bots ON bots.id = results.bot_id").
		Where("results.stress_session_id = ? AND results.step_id = ? AND results.cohort_key = ?",
			state.sessionID, state.stepID, state.scope.CohortKey).
		Where("results.status IN ?", []string{
			string(model.BotLoadActionSucceeded), string(model.BotLoadActionFailed),
			string(model.BotLoadActionTimedOut), string(model.BotLoadActionCancelled),
		}).
		Scan(&rows).Error
	if err != nil {
		return fmt.Errorf("读取屏障动作终态失败: %w", err)
	}
	for _, row := range rows {
		if row.UUID == "" {
			continue
		}
		state.terminalBots[row.UUID] = struct{}{}
		if row.Status == string(model.BotLoadActionSucceeded) {
			state.releasedBots[row.UUID] = struct{}{}
			continue
		}
		state.timedOutBots[row.UUID] = struct{}{}
	}
	return nil
}

func (r *barrierRunEventRecorder) decideReleaseLocked(
	ctx context.Context,
	state *barrierRunEventState,
	releaseAtUnixMS int64,
	now time.Time,
) error {
	if releaseAtUnixMS <= 0 || state.closed || state.cancelledEmitted || state.failEmitted {
		return nil
	}
	releaseAt := time.UnixMilli(releaseAtUnixMS).UTC()
	if state.decision == barrierEventDecisionRelease && state.releaseAt.Equal(releaseAt) {
		return nil
	}
	previousDecision, previousDecidedAt, previousReleaseAt, previousFailReason :=
		state.decision, state.decidedAt, state.releaseAt, state.failReason
	state.decision = barrierEventDecisionRelease
	state.decidedAt = now
	state.releaseAt = releaseAt
	state.failReason = ""
	payload := r.basePayloadLocked(state)
	payload.State = barrierEventStateDecision
	payload.Decision = barrierEventDecisionRelease
	payload.DecidedAt = formatBarrierEventTime(now)
	payload.ReleaseAt = formatBarrierEventTime(releaseAt)
	if err := r.writeEvent(r.db.WithContext(ctx), state, payload, now); err != nil {
		state.decision, state.decidedAt, state.releaseAt, state.failReason =
			previousDecision, previousDecidedAt, previousReleaseAt, previousFailReason
		return err
	}
	return nil
}

func (r *barrierRunEventRecorder) failAndTimeoutLocked(
	ctx context.Context,
	state *barrierRunEventState,
	reason string,
	now time.Time,
) error {
	if state == nil || state.closed || state.cancelledEmitted || state.failEmitted {
		return nil
	}
	if state.decision == barrierEventDecisionRelease {
		return nil
	}
	timeoutAffected := barrierTimeoutAffectedBots(state)
	if len(timeoutAffected) == 0 && len(state.expectedBots) > 0 && state.timedOutCount == 0 {
		timeoutAffected = barrierPendingAffectedBots(state)
	}
	newAffected := make([]string, 0, len(timeoutAffected))
	for _, botUUID := range timeoutAffected {
		if _, emitted := state.timedOutEmittedBots[botUUID]; !emitted {
			newAffected = append(newAffected, botUUID)
		}
	}
	totalTimedOut := maxInt(maxInt(state.timedOutCount, len(state.timedOutBots)+len(newAffected)), len(timeoutAffected))
	for _, botUUID := range timeoutAffected {
		state.timedOutBots[botUUID] = struct{}{}
	}
	totalTimedOut = maxInt(totalTimedOut, len(state.timedOutBots))
	chunks, err := barrierAffectedChunks(newAffected)
	if err != nil {
		return err
	}
	decisionPayload := r.basePayloadLocked(state)
	decisionPayload.TimedOut = totalTimedOut
	decisionPayload.State = barrierEventStateDecision
	decisionPayload.Decision = barrierEventDecisionFail
	decisionPayload.DecidedAt = formatBarrierEventTime(now)
	decisionPayload.Reason = reason
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := r.writeEvent(tx, state, decisionPayload, now); err != nil {
			return err
		}
		for _, chunk := range chunks {
			payload := r.affectedPayloadLocked(state, barrierEventStateTimedOut, reason, chunk, now)
			payload.TimedOut = totalTimedOut
			if err := r.writeEvent(tx, state, payload, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	state.decision = barrierEventDecisionFail
	state.decidedAt = now
	state.failReason = reason
	state.timedOutCount = totalTimedOut
	state.timedOutEmitted = totalTimedOut
	for _, botUUID := range newAffected {
		state.timedOutEmittedBots[botUUID] = struct{}{}
	}
	state.failEmitted = true
	state.closed = true
	r.removeStateLocked(state.scope)
	return nil
}

func (r *barrierRunEventRecorder) writeReleasedLocked(
	ctx context.Context,
	state *barrierRunEventState,
	now time.Time,
) error {
	payload := r.basePayloadLocked(state)
	if payload.Released <= state.releasedEmitted {
		return nil
	}
	payload.State = barrierEventStateReleased
	payload.DecidedAt = formatBarrierEventTime(state.decidedAt)
	payload.ReleaseAt = formatBarrierEventTime(state.releaseAt)
	if err := r.writeEvent(r.db.WithContext(ctx), state, payload, now); err != nil {
		return err
	}
	state.releasedEmitted = payload.Released
	state.releasedEmittedAt = now
	return nil
}

func (r *barrierRunEventRecorder) writeTimedOutChunksLocked(
	ctx context.Context,
	state *barrierRunEventState,
	affected []string,
	reason string,
	totalTimedOut int,
	now time.Time,
) error {
	chunks, err := barrierAffectedChunks(affected)
	if err != nil {
		return err
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, chunk := range chunks {
			payload := r.affectedPayloadLocked(state, barrierEventStateTimedOut, reason, chunk, now)
			payload.TimedOut = totalTimedOut
			if err := r.writeEvent(tx, state, payload, now); err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *barrierRunEventRecorder) writeCancelledChunksLocked(
	ctx context.Context,
	state *barrierRunEventState,
	affected []string,
	totalTimedOut int,
	now time.Time,
) error {
	chunks, err := barrierAffectedChunks(affected)
	if err != nil {
		return err
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, chunk := range chunks {
			payload := r.affectedPayloadLocked(state, barrierEventStateCancelled, barrierEventReasonRunStopped, chunk, now)
			payload.TimedOut = totalTimedOut
			if err := r.writeEvent(tx, state, payload, now); err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *barrierRunEventRecorder) affectedPayloadLocked(
	state *barrierRunEventState,
	eventState, reason string,
	chunk barrierAffectedChunk,
	now time.Time,
) *botLoadBarrierEventPayload {
	payload := r.basePayloadLocked(state)
	payload.State = eventState
	payload.DecidedAt = formatBarrierEventTime(now)
	payload.Reason = reason
	if state.decision == barrierEventDecisionRelease && !state.releaseAt.IsZero() {
		payload.ReleaseAt = formatBarrierEventTime(state.releaseAt)
	}
	payload.AffectedBotUUIDs = append([]string(nil), chunk.botUUIDs...)
	index, count := chunk.index, chunk.count
	payload.ChunkIndex = &index
	payload.ChunkCount = &count
	return payload
}

func (r *barrierRunEventRecorder) basePayloadLocked(state *barrierRunEventState) *botLoadBarrierEventPayload {
	expected := maxInt(state.expected, len(state.expectedBots))
	arrived := maxInt(state.arrived, len(state.arrivedBots))
	released := maxInt(state.releasedCount, len(state.releasedBots))
	timedOut := maxInt(state.timedOutCount, len(state.timedOutBots))
	payload := &botLoadBarrierEventPayload{
		StageIndex: state.scope.StageIndex,
		CohortKey:  state.scope.CohortKey,
		BarrierKey: state.scope.BarrierKey,
		Round:      state.scope.Round,
		Expected:   expected,
		Arrived:    arrived,
		Released:   released,
		TimedOut:   maxInt(timedOut, state.timedOutEmitted),
		Source:     barrierEventSourceScenario,
	}
	if !state.deadline.IsZero() {
		payload.ScenarioDeadline = formatBarrierEventTime(state.deadline)
	}
	return payload
}

func (r *barrierRunEventRecorder) writeEvent(
	db *gorm.DB,
	state *barrierRunEventState,
	payload *botLoadBarrierEventPayload,
	occurredAt time.Time,
) error {
	stage := state.scope.StageIndex
	err := insertBotLoadRunEvent(db, state.sessionID, state.runUUID, botLoadRunEventRecord{
		Type:       model.BotLoadRunEventBarrier,
		OccurredAt: occurredAt.UTC(),
		StageIndex: &stage,
		StepID:     state.stepID,
		Payload:    payload,
	})
	if err != nil {
		return fmt.Errorf("写入屏障运行事件失败: %w", err)
	}
	return nil
}

func syncBarrierRunEventSnapshot(state *barrierRunEventState, snapshot BarrierSnapshot) {
	if state == nil {
		return
	}
	state.expected = maxInt(state.expected, snapshot.Expected)
	state.arrived = maxInt(state.arrived, snapshot.Arrived)
	for _, botUUID := range snapshot.ExpectedBotUUIDs {
		if botUUID != "" {
			state.expectedBots[botUUID] = struct{}{}
		}
	}
	for _, botUUID := range snapshot.ArrivedBotUUIDs {
		if botUUID != "" {
			state.arrivedBots[botUUID] = struct{}{}
		}
	}
	state.expected = maxInt(state.expected, len(state.expectedBots))
	state.arrived = maxInt(state.arrived, len(state.arrivedBots))
	if state.deadline.IsZero() && !snapshot.Deadline.IsZero() {
		state.deadline = snapshot.Deadline.UTC()
	}
}

func snapshotReleaseAt(state *barrierRunEventState, snapshot BarrierSnapshot, hasSnapshot bool) time.Time {
	if hasSnapshot && snapshot.ReleaseAtUnixMS > 0 {
		return time.UnixMilli(snapshot.ReleaseAtUnixMS).UTC()
	}
	if state != nil && !state.releaseAt.IsZero() {
		return state.releaseAt
	}
	return time.Time{}
}

func barrierAllArrivedTerminal(state *barrierRunEventState) bool {
	if state == nil || state.arrived <= 0 {
		return false
	}
	if len(state.arrivedBots) == 0 {
		return len(state.terminalBots) >= state.arrived
	}
	for botUUID := range state.arrivedBots {
		if _, ok := state.terminalBots[botUUID]; !ok {
			return false
		}
	}
	return len(state.arrivedBots) >= state.arrived || len(state.terminalBots) >= state.arrived
}

func barrierAllExpectedResolved(state *barrierRunEventState) bool {
	if state == nil || state.expected <= 0 {
		return false
	}
	if state.releasedCount+state.timedOutCount >= state.expected {
		return true
	}
	resolved := make(map[string]struct{}, len(state.releasedBots)+len(state.timedOutBots))
	for botUUID := range state.releasedBots {
		resolved[botUUID] = struct{}{}
	}
	for botUUID := range state.timedOutBots {
		resolved[botUUID] = struct{}{}
	}
	if len(resolved) < state.expected {
		return false
	}
	if len(state.expectedBots) == 0 {
		return true
	}
	for botUUID := range state.expectedBots {
		if _, ok := resolved[botUUID]; !ok {
			return false
		}
	}
	return true
}

func barrierTimeoutAffectedBots(state *barrierRunEventState) []string {
	if state == nil {
		return nil
	}
	source := state.expectedBots
	if len(source) == 0 {
		source = state.arrivedBots
	}
	affected := make([]string, 0, len(source))
	for botUUID := range source {
		if _, released := state.releasedBots[botUUID]; released {
			continue
		}
		affected = append(affected, botUUID)
	}
	sort.Strings(affected)
	return affected
}

func barrierPendingAffectedBots(state *barrierRunEventState) []string {
	if state == nil {
		return nil
	}
	source := state.expectedBots
	if len(source) == 0 {
		source = state.arrivedBots
	}
	affected := make([]string, 0, len(source))
	for botUUID := range source {
		if _, released := state.releasedBots[botUUID]; released {
			continue
		}
		if _, timedOut := state.timedOutBots[botUUID]; timedOut {
			continue
		}
		affected = append(affected, botUUID)
	}
	sort.Strings(affected)
	return affected
}

func removeBarrierSet(source map[string]struct{}, botUUID string) map[string]struct{} {
	out := make(map[string]struct{}, len(source))
	for key := range source {
		if key != botUUID {
			out[key] = struct{}{}
		}
	}
	return out
}

type barrierAffectedChunk struct {
	index    int
	count    int
	botUUIDs []string
}

func barrierAffectedChunks(botUUIDs []string) ([]barrierAffectedChunk, error) {
	if len(botUUIDs) == 0 {
		return nil, nil
	}
	sorted := append([]string(nil), botUUIDs...)
	sort.Strings(sorted)
	count := (len(sorted) + barrierEventAffectedChunkSize - 1) / barrierEventAffectedChunkSize
	chunks := make([]barrierAffectedChunk, 0, count)
	for index := 0; index < count; index++ {
		start := index * barrierEventAffectedChunkSize
		end := min(start+barrierEventAffectedChunkSize, len(sorted))
		chunks = append(chunks, barrierAffectedChunk{
			index: index, count: count, botUUIDs: append([]string(nil), sorted[start:end]...),
		})
	}
	return chunks, nil
}

func sortBarrierScopes(scopes []BarrierScope) {
	sort.Slice(scopes, func(i, j int) bool {
		if scopes[i].StageIndex != scopes[j].StageIndex {
			return scopes[i].StageIndex < scopes[j].StageIndex
		}
		if scopes[i].CohortKey != scopes[j].CohortKey {
			return scopes[i].CohortKey < scopes[j].CohortKey
		}
		if scopes[i].BarrierKey != scopes[j].BarrierKey {
			return scopes[i].BarrierKey < scopes[j].BarrierKey
		}
		if scopes[i].Round != scopes[j].Round {
			return scopes[i].Round < scopes[j].Round
		}
		return scopes[i].RunID < scopes[j].RunID
	})
}

func barrierPayloadString(payload map[string]any, key string) string {
	value, _ := payload[key].(string)
	return value
}

func parseBarrierEventTime(raw string) time.Time {
	if raw == "" {
		return time.Time{}
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}
	}
	return parsed.UTC()
}

func formatBarrierEventTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339Nano)
}

func joinBarrierEventErrors(errs []error) error {
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("写屏障取消事件失败: %w", errs[0])
}
