export type ScenarioResumePolicy = 'restart_step' | 'restart_scenario' | 'fail'

export interface ScenarioBarrierRelease {
  type: 'all' | 'count' | 'percent'
  value?: number
}

export interface ScenarioStep {
  id: string
  type: string
  observationStep?: boolean
  timeoutMs: number
  maxAttempts: number
  retryBackoffMs: number
  resumePolicy: ScenarioResumePolicy
  durationMs?: number
  command?: string
  event?: string
  key?: string
  release?: ScenarioBarrierRelease
  timeoutPolicy?: 'fail' | 'release-arrived'
  [key: string]: unknown
}

export interface ScenarioRuntime {
  key: string
  percent: number
  seed?: number
  botOrdinal?: number
  runDeadlineUnixMs?: number
  steps: ScenarioStep[]
}

export type ScenarioActionState = 'running' | 'succeeded' | 'failed'

export interface ScenarioActionResult {
  state: ScenarioActionState
  errorCode?: string
  message?: string
  result?: unknown
  correlationToken?: string
  signalAccepted?: boolean
  jumpToStepId?: string
}

export type ActionStartResult = ScenarioActionResult
export type ActionTickResult = ScenarioActionResult

export interface ScenarioPosition {
  x: number
  y: number
  z: number
}

export type ScenarioEntityId = string | number

export interface ScenarioEntity {
  id: ScenarioEntityId
  kind?: string
  type?: string
  name?: string
  health?: number
  dead: boolean
  position: ScenarioPosition
}

export interface ScenarioPathfinderGoal {
  position: ScenarioPosition
  radius: number
}

export interface ScenarioPathfinderResult {
  status: 'set' | 'unavailable' | 'failed'
  message?: string
}

export interface ScenarioPathfinderEvents {
  goalReached: number
  pathFailed: number
}

export interface ScenarioBotCapabilities {
  now(): number
  isSpawned(): boolean
  connectionEndReason(): string | undefined
  getPosition(): ScenarioPosition | undefined
  setPathfinderGoal(goal: ScenarioPathfinderGoal): Promise<ScenarioPathfinderResult>
  clearPathfinderGoal(): void
  pathfinderEvents(): ScenarioPathfinderEvents
  entities(): ScenarioEntity[]
  attack(entityId: ScenarioEntityId): boolean
  isDead(): boolean
  respawn(): void
  spawnEventSeq(): number
  chat(message: string): void
}

export interface ScenarioCancelToken {
  readonly cancelled: boolean
  readonly reason?: string
}

export interface ScenarioActionContext {
  botId: string
  botName: string
  username: string
  runId: string
  generation: number
  cohortKey: string
  stageIndex: number
  step: ScenarioStep
  attempt: number
  actionRunId: string
  startedAt: number
  deadline: number
  runDeadline?: number
  seed?: number
  botOrdinal?: number
  cancelToken: ScenarioCancelToken
  capabilities: ScenarioBotCapabilities
  currentCorrelationToken(): string | undefined
  ensureCorrelationToken(): string
  newCorrelationToken(): string
  lockedEntityId(): ScenarioEntityId | undefined
  setLockedEntityId(entityId: ScenarioEntityId | undefined): void
  templateVariables(): Readonly<Record<string, string | undefined>>
}

export interface ScenarioActionSignal {
  signalId: string
  botId: string
  sessionId: string
  generation: number
  actionRunId: string
  stepId: string
  type: string
  correlationToken?: string
  payload?: unknown
  observedAt?: number
}

export interface ScenarioAction {
  start(ctx: ScenarioActionContext): Promise<ActionStartResult>
  tick(ctx: ScenarioActionContext, now: number): Promise<ActionTickResult>
  signal?(ctx: ScenarioActionContext, signal: ScenarioActionSignal): Promise<ActionTickResult>
  cancel(ctx: ScenarioActionContext, reason: string): Promise<void>
  dispose(): Promise<void>
}

export interface ScenarioSignalReceipt {
  signalId: string
  accepted: boolean
  skipped: boolean
  status: string
  errorCode?: string
  error?: string
}

const SCENARIO_ID_PATTERN = /^[a-z][a-z0-9-]{0,63}$/
const MIN_TIMEOUT_MS = 100
const MAX_TIMEOUT_MS = 3_600_000

/** 只解析 Control Plane 下发的规范 JSON，不承担 YAML 或复杂业务校验。 */
export function parseScenarioRuntime(input: unknown): ScenarioRuntime {
  const decoded = typeof input === 'string' ? JSON.parse(input) as unknown : input
  const envelope = isRecord(decoded) && isRecord(decoded.scenario) ? decoded : undefined
  const value = envelope?.scenario ?? decoded
  if (!isRecord(value) || typeof value.key !== 'string' || !Array.isArray(value.steps)) {
    throw new Error('Scenario JSON 缺少 key 或 steps')
  }
  if (!SCENARIO_ID_PATTERN.test(value.key)) {
    throw new Error('Scenario JSON 的 key 格式无效')
  }
  if (value.steps.length === 0 || value.steps.length > 100) {
    throw new Error('Scenario JSON 的 steps 数量必须在 1..100 之间')
  }
  const percent = parseOptionalNumber(value.percent, 'Scenario JSON 的 percent') ?? 100
  if (percent < 1 || percent > 100) {
    throw new Error('Scenario JSON 的 percent 必须在 1..100 之间')
  }
  const steps = value.steps.map((step, index) => parseStep(step, index))
  const ids = new Set<string>()
  for (const step of steps) {
    if (ids.has(step.id)) throw new Error(`Scenario step id 重复: ${step.id}`)
    ids.add(step.id)
  }
  validateRespawnReferences(steps, ids)
  return {
    key: value.key,
    percent,
    seed: parseOptionalNumber(envelope?.seed, 'seed') ?? parseOptionalNumber(value.seed, 'seed'),
    botOrdinal: parseOptionalNumber(envelope?.botOrdinal, 'botOrdinal') ?? parseOptionalNumber(value.botOrdinal, 'botOrdinal'),
    runDeadlineUnixMs: parseOptionalNumber(envelope?.runDeadlineUnixMs, 'runDeadlineUnixMs') ??
      parseOptionalNumber(value.runDeadlineUnixMs, 'runDeadlineUnixMs'),
    steps,
  }
}

function parseStep(input: unknown, index: number): ScenarioStep {
  if (!isRecord(input) || typeof input.id !== 'string' || typeof input.type !== 'string') {
    throw new Error(`Scenario step ${index} 缺少 id 或 type`)
  }
  if (!SCENARIO_ID_PATTERN.test(input.id)) {
    throw new Error(`Scenario step ${index} 的 id 格式无效`)
  }
  if (input.type.trim() === '') {
    throw new Error(`Scenario step ${index} 的 type 不能为空`)
  }
  const timeoutMs = parseOptionalNumber(input.timeoutMs, `Scenario step ${input.id} 的 timeoutMs`) ?? defaultTimeout(input.type)
  if (!Number.isInteger(timeoutMs) || timeoutMs < MIN_TIMEOUT_MS || timeoutMs > MAX_TIMEOUT_MS) {
    throw new Error(`Scenario step ${input.id} 的 timeoutMs 必须在 ${MIN_TIMEOUT_MS}..${MAX_TIMEOUT_MS} 之间`)
  }
  const maxAttempts = parseOptionalNumber(input.maxAttempts, `Scenario step ${input.id} 的 maxAttempts`) ?? 1
  if (!Number.isInteger(maxAttempts) || maxAttempts < 1 || maxAttempts > 10) {
    throw new Error(`Scenario step ${input.id} 的 maxAttempts 必须在 1..10 之间`)
  }
  const retryBackoffMs = parseOptionalNumber(input.retryBackoffMs, `Scenario step ${input.id} 的 retryBackoffMs`) ?? 0
  if (!Number.isInteger(retryBackoffMs) || retryBackoffMs < 0 || retryBackoffMs > 60_000) {
    throw new Error(`Scenario step ${input.id} 的 retryBackoffMs 必须在 0..60000 之间`)
  }
  return {
    ...input,
    id: input.id,
    type: input.type,
    timeoutMs,
    maxAttempts,
    retryBackoffMs,
    resumePolicy: parseResumePolicy(input.resumePolicy, input.id),
  } as ScenarioStep
}

function parseResumePolicy(value: unknown, stepId: string): ScenarioResumePolicy {
  if (value === undefined || value === null || value === '') return 'restart_step'
  if (value === 'restart_step' || value === 'restart_scenario' || value === 'fail') return value
  throw new Error(`Scenario step ${stepId} 的 resumePolicy 无效`)
}

function validateRespawnReferences(steps: ScenarioStep[], ids: Set<string>): void {
  for (const step of steps) {
    if (step.type !== 'respawn_and_rejoin') continue
    if (typeof step.entryStepId !== 'string' || !SCENARIO_ID_PATTERN.test(step.entryStepId)) {
      throw new Error(`Scenario step ${step.id} 的 entryStepId 格式无效`)
    }
    if (!ids.has(step.entryStepId)) {
      throw new Error(`Scenario step ${step.id} 引用的入口步骤不存在`)
    }
  }
  const byId = new Map(steps.map((step) => [step.id, step]))
  const state = new Map<string, 1 | 2>()
  const visit = (id: string): void => {
    if (state.get(id) === 2) return
    if (state.get(id) === 1) throw new Error('respawn 引用形成无界递归')
    state.set(id, 1)
    const step = byId.get(id)
    if (step?.type === 'respawn_and_rejoin') visit(step.entryStepId as string)
    state.set(id, 2)
  }
  for (const step of steps) visit(step.id)
}

function defaultTimeout(type: string): number {
  if (type === 'send_command') return 10_000
  if (type === 'barrier' || type === 'respawn_and_rejoin') return 60_000
  if (type === 'move_to_and_wait') return 45_000
  if (type === 'attack_until' || type === 'roam_in_area' || type === 'wait' || type === 'legacy_behavior') return 3_600_000
  return 30_000
}

function parseOptionalNumber(value: unknown, label: string): number | undefined {
  if (value === undefined || value === null) return undefined
  if (typeof value !== 'number' || !Number.isFinite(value)) {
    throw new Error(`${label} 必须为有限数值`)
  }
  return value
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}
