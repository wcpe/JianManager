import { HttpResponse } from 'msw'
import { domainRoute } from '@jianmanager/devmock/inject'
import { db } from '@jianmanager/devmock/db'
import { requireAuth } from '@jianmanager/devmock/auth-middleware'
import type { BackupInfo, CreateBackupBody, InstanceInfo, Task } from '@jianmanager/devmock/contracts'
import type { BackupStorage, CreateBackupStorageBody } from '@jianmanager/devmock/contracts'
import type { Entity } from '@jianmanager/devmock/db/collection'
import type { ScheduleInfo, ScheduleLogInfo, CreateScheduleBody, UpdateScheduleBody } from '@jianmanager/devmock/contracts'

/** 
 * 备份与计划域 mock handler。
 * 覆盖 web/src/api/{backups,backupStorages,schedules}.ts 的全部 endpoint；
 * 字段严格匹配各自 interface（含后端 model 对齐的数值枚举），照 spec §7 范式办理。
 */

// db.Entity 要求 id 为 number | string；各 interface 的 id 均为 number，直接复用类型。
// 集合在本域 handler 模块顶层带 seedFn 唯一声明（import 即播种，resetDb 重播）。

const backups = db<BackupInfo>('backups', () => [
  {
    id: 1,
    uuid: 'bk-full-1',
    instanceId: 1,
    name: 'full-2026-06-01T02:00:00',
    filePath: '/data/backups/inst-1/full-1.tar.zst',
    fileSizeMb: 128.5,
    type: 1, // 定时触发
    mode: 0, // 全量
    status: 2, // 已完成
    checksum: 'a'.repeat(64),
    checksumAlgo: 'sha256',
    createdAt: '2026-06-01T02:00:00Z',
  },
  {
    id: 2,
    uuid: 'bk-inc-2',
    instanceId: 1,
    name: 'inc-2026-06-02T02:00:00',
    filePath: '/data/backups/inst-1/inc-2.tar.zst',
    fileSizeMb: 12.3,
    type: 0, // 手动触发
    mode: 1, // 增量
    status: 2, // 已完成
    parentId: 1, // 挂在全量备份 #1 后形成链
    checksum: 'b'.repeat(64),
    checksumAlgo: 'sha256',
    createdAt: '2026-06-02T02:00:00Z',
  },
  {
    id: 3,
    uuid: 'bk-s3-3',
    instanceId: 2,
    name: 'full-2026-06-03T02:00:00',
    filePath: '',
    fileSizeMb: 256.0,
    type: 0,
    mode: 0,
    status: 2,
    storageId: 1, // 远程 S3 存储
    storageKey: 'inst-2/full-3.tar.zst',
    checksum: 'c'.repeat(64),
    checksumAlgo: 'sha256',
    createdAt: '2026-06-03T02:00:00Z',
  },
])

const backupStorages = db<BackupStorage>('backupStorages', () => [
  {
    id: 1,
    name: 's3-primary',
    type: 's3',
    endpoint: 's3.amazonaws.com',
    bucket: 'jm-backups',
    region: 'us-east-1',
    prefix: 'prod/',
    accessKeyEnv: '${JIANMANAGER_BACKUP_S3_AK}',
    secretKeyEnv: '${JIANMANAGER_BACKUP_S3_SK}',
    useSsl: true,
    lastTestAt: '2026-06-01T00:00:00Z',
    lastTestOk: true,
    lastTestMessage: '连接正常',
    backupCount: 1,
    usedBytes: 268435456,
    createdAt: '2026-05-20T08:00:00Z',
  },
  {
    id: 2,
    name: 'sftp-offsite',
    type: 'sftp',
    endpoint: 'backup.example.com:22',
    bucket: '',
    region: '',
    prefix: 'jianmanager/',
    accessKeyEnv: '${JIANMANAGER_BACKUP_SFTP_USER}',
    secretKeyEnv: '${JIANMANAGER_BACKUP_SFTP_PASS}',
    useSsl: false,
    lastTestAt: undefined,
    lastTestOk: false,
    lastTestMessage: '',
    backupCount: 0,
    usedBytes: 0,
    createdAt: '2026-05-21T08:00:00Z',
  },
])

const schedules = db<ScheduleInfo>('schedules', () => [
  {
    id: 1,
    uuid: 'sch-restart-1',
    instanceId: 1,
    name: '每晚重启',
    cronExpr: '0 4 * * *',
    action: 'restart',
    payload: '',
    enabled: true,
    lastRun: '2026-06-27T04:00:00Z',
    createdAt: '2026-05-01T00:00:00Z',
  },
  {
    id: 2,
    uuid: 'sch-backup-2',
    instanceId: 1,
    name: '每日备份',
    cronExpr: '0 2 * * *',
    action: 'backup',
    payload: '',
    enabled: false,
    lastRun: null,
    createdAt: '2026-05-02T00:00:00Z',
  },
])

const scheduleLogs = db<ScheduleLogInfo>('scheduleLogs', () => [
  {
    id: 1,
    scheduleId: 1,
    action: 'restart',
    status: 'success',
    error: '',
    startedAt: '2026-06-27T04:00:00Z',
    finishedAt: '2026-06-27T04:00:05Z',
  },
  {
    id: 2,
    scheduleId: 1,
    action: 'restart',
    status: 'failed',
    error: '实例未在运行',
    startedAt: '2026-06-26T04:00:00Z',
    finishedAt: '2026-06-26T04:00:01Z',
  },
])

interface WorldBackupSettings {
  revision: number
  enabled: boolean
  storageId: number
  worldDirs: string[]
  pluginDirs: string[]
  passwordEnv: string
  intervalMinutes: number
  keepLast: number
}

interface StoredWorldBackupPolicy extends WorldBackupSettings, Entity {
  lastSuccessAt: string | null
}

interface StoredWorldBackupRun extends Entity {
  runId: string
  taskId: string
  instanceId: number
  createdBy: number
  trigger: 'manual' | 'scheduled'
  revision: number
  state: 'pending' | 'running' | 'succeeded' | 'failed' | 'interrupted'
  snapshotId: string
  fileCount: number
  totalBytes: number
  addedBytes: number
  retention: 'skipped' | 'succeeded' | 'failed'
  errorCode: string
  startedAt: string | null
  finishedAt: string | null
}

interface StoredTaskLog extends Entity {
  taskId: string
  line: string
  ts: string
  seq?: number
}

// 实例 1（survival-1）预置一份已配置策略：内存假后端每次页面加载都重播种子，
// 任何「写入后刷新页面仍要展示策略」的演示与 e2e 场景都只能依赖种子数据；
// 实例 2（lobby-proxy）保持空库，供「首次配置」的空态场景使用。
const worldPolicies = db<StoredWorldBackupPolicy>('worldBackupPolicies', () => [
  {
    id: 1,
    revision: 2,
    enabled: true,
    storageId: 1,
    worldDirs: ['moon', 'mine'],
    pluginDirs: ['plugins/Map/tiles'],
    passwordEnv: 'JM_WORLD_BACKUP_SURVIVAL',
    intervalMinutes: 1440,
    keepLast: 12,
    lastSuccessAt: '2026-06-01T02:30:00Z',
  },
])
const worldRuns = db<StoredWorldBackupRun>('worldBackupRuns', () => [])
const worldRunLogs = db<StoredTaskLog>('worldBackupLogs', () => [])

function worldAccess(info: { request: Request }, write = false) {
  const denied = requireAuth(info)
  if (denied) return { error: denied }
  const token = info.request.headers.get('Authorization')?.replace(/^Bearer /, '')
  const session = db<{ id: number; userId: number; accessToken: string }>('sessions').find((s) => s.accessToken === token)
  const user = session ? db<{ id: number; role: number; disabled?: boolean }>('users').get(session.userId) : undefined
  if (!user || user.disabled || !session) return { error: HttpResponse.json({ error: 'FORBIDDEN' }, { status: 403 }) }
  const admin = user.role >= 10
  if (write && !admin) return { error: HttpResponse.json({ error: 'FORBIDDEN' }, { status: 403 }) }
  return { admin, userId: session.userId, instanceId: Number(info.params.id) }
}

function worldPolicyResponse(row: StoredWorldBackupPolicy, admin: boolean) {
  const { id: _id, passwordEnv, lastSuccessAt, ...settings } = row
  if (!admin) return { ...settings, passwordEnv: '', nextRunAt: null, lastSuccessAt }
  return { ...settings, passwordEnv, nextRunAt: row.enabled ? new Date(Date.now() + row.intervalMinutes * 60_000).toISOString() : null, lastSuccessAt }
}

function worldRunResponse({ id: _id, instanceId: _instanceId, ...row }: StoredWorldBackupRun) {
  return row
}

function worldFailure(info: { request: Request }, error: string, status: number) {
  return HttpResponse.json({ error }, { status })
}

function validWorldSettings(settings: WorldBackupSettings) {
  if (!Number.isInteger(settings.storageId) || settings.storageId <= 0 || !Number.isInteger(settings.intervalMinutes)
    || settings.intervalMinutes < 15 || settings.intervalMinutes > 43200 || !Number.isInteger(settings.keepLast)
    || settings.keepLast < 0 || settings.keepLast > 1000 || !Number.isInteger(settings.revision) || settings.revision < 0) return false
  if (!Array.isArray(settings.worldDirs) || !settings.worldDirs.length || settings.worldDirs.length + (settings.pluginDirs?.length ?? 0) > 128
    || !/^JM_WORLD_BACKUP_[A-Z0-9_]{1,240}$/.test(settings.passwordEnv)) return false
  const paths = new Set<string>()
  for (const [dirs, plugin] of [[settings.worldDirs, false], [settings.pluginDirs ?? [], true]] as const) {
    if (!Array.isArray(dirs)) return false
    for (const dir of dirs) {
      if (typeof dir !== 'string' || /[\p{Cc}\p{Cs}\\:*?\[\]]/u.test(dir)) return false
      const parts = dir.split('/')
      if (parts.some((s) => !s || s !== s.trim() || s === '.' || s === '..')) return false
      if (plugin ? parts[0] !== 'plugins' || parts.length < 3 : parts[0].toLowerCase() === 'plugins') return false
      const path = dir.toLowerCase()
      if (paths.has(path)) return false
      paths.add(path)
    }
  }
  for (const path of paths) {
    for (let i = path.indexOf('/'); i !== -1; i = path.indexOf('/', i + 1)) if (paths.has(path.slice(0, i))) return false
  }
  return true
}

export const handlers = [
  domainRoute('get', '/instances/:id/world-backups/policy', (info) => {
    const ctx = worldAccess(info)
    if ('error' in ctx) return ctx.error
    const row = worldPolicies.find((r) => r.id === ctx.instanceId)
    return HttpResponse.json(row ? worldPolicyResponse(row, ctx.admin) : null)
  }),
  domainRoute('put', '/instances/:id/world-backups/policy', async (info) => {
    const ctx = worldAccess(info, true)
    if ('error' in ctx) return ctx.error
    const input = await info.request.json().catch(() => null) as (WorldBackupSettings & { confirmRetention: boolean }) | null
    if (!input || !validWorldSettings(input)) return worldFailure(info, 'INVALID_POLICY', 422)
    const storage = backupStorages.get(input.storageId)
    if (!storage || storage.type !== 's3') return worldFailure(info, 'INVALID_POLICY', 422)
    const current = worldPolicies.find((r) => r.id === ctx.instanceId)
    if ((current?.revision ?? 0) !== input.revision) return worldFailure(info, 'POLICY_CHANGED', 409)
    const tighten = input.keepLast > 0 && (!current?.keepLast || input.keepLast < current.keepLast || current.storageId !== input.storageId)
    if (tighten && input.confirmRetention !== true) return worldFailure(info, 'RETENTION_CONFIRM_REQUIRED', 422)
    const { confirmRetention: _confirmed, ...settings } = input
    const saved = current
      ? worldPolicies.update(current.id, { ...settings, revision: current.revision + 1 })
      : worldPolicies.insert({ id: ctx.instanceId, ...settings, revision: settings.revision + 1, lastSuccessAt: null })
    return HttpResponse.json(worldPolicyResponse(saved!, true))
  }),
  domainRoute('post', '/instances/:id/world-backups/runs', (info) => {
    const ctx = worldAccess(info)
    if ('error' in ctx) return ctx.error
    const instanceId = ctx.instanceId
    const policy = worldPolicies.find((r) => r.id === instanceId)
    const instance = db<InstanceInfo>('instances').get(instanceId)
    if (!instance) return worldFailure(info, 'NOT_FOUND', 404)
    if (instance.status !== 'STOPPED') return worldFailure(info, 'INSTANCE_NOT_STOPPED', 409)
    if (!policy) return worldFailure(info, 'INVALID_POLICY', 422)
    if (worldRuns.find((r) => r.instanceId === instanceId && (r.state === 'pending' || r.state === 'running'))) {
      return worldFailure(info, 'BACKUP_IN_PROGRESS', 409)
    }
    const now = new Date().toISOString()
    const runId = `world-run-${Date.now()}`
    const taskId = `world-task-${Date.now()}`
    const previous = worldRuns.list((r) => r.instanceId === instanceId && r.state === 'succeeded')
    const totalBytes = 6 * 1024 * 1024 + previous.length * 48 * 1024
    const addedBytes = previous.length ? 36 * 1024 : totalBytes
    const snapshotId = crypto.randomUUID().replaceAll('-', '').padEnd(64, '0')
    worldRuns.insert({
      id: runId, runId, taskId, instanceId, createdBy: ctx.userId, revision: policy.revision, trigger: 'manual', state: 'succeeded',
      snapshotId, fileCount: 142 + previous.length * 2, totalBytes, addedBytes,
      retention: policy.keepLast > 0 ? 'succeeded' : 'skipped', errorCode: '', startedAt: now, finishedAt: now,
    })
    worldPolicies.update(policy.id, { lastSuccessAt: now })
    worldRunLogs.insert({ id: `${runId}-1`, taskId, line: '已将核对后的文件纳入加密备份。', ts: now, seq: 1 })
    db<Task>('tasks').insert({
      id: Date.now(), taskId, nodeId: instance.nodeId, kind: 'world_backup', state: 'succeeded', progress: 100,
      title: `世界备份 · ${instance.name}`, detail: '独立仓库', error: '', result: '', cancelRequested: false,
      createdBy: ctx.userId, createdAt: now, updatedAt: now,
    })
    return HttpResponse.json({ taskId, runId }, { status: 202 })
  }),
  domainRoute('get', '/instances/:id/world-backups/runs', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const instanceId = Number(info.params.id)
    const url = new URL(info.request.url)
    const page = Math.max(1, Number(url.searchParams.get('page') ?? 1) || 1)
    const pageSize = Math.min(100, Math.max(1, Number(url.searchParams.get('pageSize') ?? 20) || 20))
    const runs = worldRuns.list((r) => r.instanceId === instanceId).reverse().map(worldRunResponse)
    return HttpResponse.json({ items: runs.slice((page - 1) * pageSize, page * pageSize), total: runs.length, page, pageSize })
  }),
  // 保留与通用归档互相独立的任务日志与详情路径，避免同名任务混用。
  domainRoute('get', '/tasks/:taskId', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const taskId = String(info.params.taskId)
    const task = db<Task>('tasks').find((row) => row.taskId === taskId && row.kind === 'world_backup')
    // 非世界备份任务不属于本域：返回 undefined 放行给后续同名处理器（如通用任务详情），不得 404 遮蔽。
    if (!task) return undefined
    return HttpResponse.json({ task, logs: worldRunLogs.list((log) => log.taskId === taskId) })
  }),
  // ---- 备份（056/057）----
  domainRoute('get', '/instances/:id/backups', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const instanceId = Number(info.params.id)
    return HttpResponse.json(backups.list((b) => b.instanceId === instanceId))
  }),

  domainRoute('post', '/instances/:id/backups', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const instanceId = Number(info.params.id)
    const body = ((await info.request.json().catch(() => ({}))) ?? {}) as CreateBackupBody
    const now = new Date().toISOString()
    // 增量须有可作基准的已完成全量/任意备份，否则后端回 422（与 API.md 对齐）。
    if (body.incremental) {
      const base = backups.find((b) => b.instanceId === instanceId && b.status === 2)
      if (!base) {
        return HttpResponse.json(
          { error: 'BUSINESS_ERROR', message: '无可作基准的已完成备份' },
          { status: 422 },
        )
      }
    }
    const created = backups.insert({
      uuid: `bk-${Date.now()}`,
      instanceId,
      name: body.name ?? `${body.incremental ? 'inc' : 'full'}-${now.slice(0, 19)}`,
      filePath: body.storageId ? '' : `/data/backups/inst-${instanceId}/${Date.now()}.tar.zst`,
      fileSizeMb: body.incremental ? 8.0 : 64.0,
      type: 0, // 手动触发
      mode: body.incremental ? 1 : 0,
      status: 2, // mock 立即完成，便于联动断言
      storageId: body.storageId,
      checksum: 'd'.repeat(64),
      checksumAlgo: 'sha256',
      createdAt: now,
    })
    return HttpResponse.json(created, { status: 201 })
  }),

  domainRoute('post', '/backups/:id/restore', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const target = backups.get(Number(info.params.id))
    if (!target) return HttpResponse.json({ error: 'NOT_FOUND', message: '备份不存在' }, { status: 404 })
    return HttpResponse.json({ message: 'restore started' })
  }),

  domainRoute('delete', '/backups/:id', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    // 被增量子备份依赖时拒绝（422），避免割裂备份链（与 API.md 对齐）。
    if (backups.find((b) => b.parentId === id)) {
      return HttpResponse.json({ error: 'BUSINESS_ERROR', message: '存在依赖此备份的增量备份' }, { status: 422 })
    }
    backups.remove(id)
    return new HttpResponse(null, { status: 204 })
  }),

  // ---- 备份存储后端（平台管理员）----
  domainRoute('get', '/backup-storages', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    return HttpResponse.json(backupStorages.list())
  }),

  domainRoute('post', '/backup-storages', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const body = (await info.request.json()) as CreateBackupStorageBody
    const created = backupStorages.insert({
      name: body.name,
      type: body.type,
      endpoint: body.endpoint ?? '',
      bucket: body.bucket ?? '',
      region: body.region ?? '',
      prefix: body.prefix ?? '',
      accessKeyEnv: body.accessKeyEnv ?? '',
      secretKeyEnv: body.secretKeyEnv ?? '',
      useSsl: body.useSsl ?? true,
      lastTestOk: false,
      lastTestMessage: '',
      backupCount: 0,
      usedBytes: 0,
      createdAt: new Date().toISOString(),
    })
    return HttpResponse.json(created, { status: 201 })
  }),

  // PUT 全量替换式编辑：404 / 改 type 422 / 名称冲突（排除自身）422，
  // 成功后重置 lastTest*（配置已变，旧连通性结论失效），契约对齐真后端。
  domainRoute('put', '/backup-storages/:id', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    const existing = backupStorages.get(id)
    if (!existing) return HttpResponse.json({ error: 'NOT_FOUND', message: '存储后端不存在' }, { status: 404 })
    const body = (await info.request.json()) as CreateBackupStorageBody
    if (body.type !== existing.type) {
      return HttpResponse.json(
        { error: 'BUSINESS_ERROR', message: `存储后端类型不可修改: ${existing.type} → ${body.type}` },
        { status: 422 },
      )
    }
    if (backupStorages.find((s) => s.name === body.name && s.id !== id)) {
      return HttpResponse.json(
        { error: 'BUSINESS_ERROR', message: `存储后端名称已存在: "${body.name}"` },
        { status: 422 },
      )
    }
    const updated = backupStorages.update(id, {
      name: body.name,
      endpoint: body.endpoint ?? '',
      bucket: body.bucket ?? '',
      region: body.region ?? '',
      prefix: body.prefix ?? '',
      accessKeyEnv: body.accessKeyEnv ?? '',
      secretKeyEnv: body.secretKeyEnv ?? '',
      useSsl: body.useSsl ?? true,
      lastTestAt: undefined,
      lastTestOk: false,
      lastTestMessage: '',
    })
    return HttpResponse.json(updated)
  }),

  domainRoute('post', '/backup-storages/test', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    await info.request.json().catch(() => ({}))
    return HttpResponse.json({ ok: true, message: '连接正常', latencyMs: 8 })
  }),

  domainRoute('post', '/backup-storages/:id/test', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    const existing = backupStorages.get(id)
    if (!existing) return HttpResponse.json({ error: 'NOT_FOUND', message: '存储后端不存在' }, { status: 404 })
    const updated = backupStorages.update(id, {
      lastTestAt: new Date().toISOString(),
      lastTestOk: true,
      lastTestMessage: '连接正常',
    })
    return HttpResponse.json({ ok: updated?.lastTestOk ?? true, message: updated?.lastTestMessage ?? '连接正常' })
  }),

  domainRoute('delete', '/backup-storages/:id', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    // 被备份引用时拒绝（422）。
    if (backups.find((b) => b.storageId === id)) {
      return HttpResponse.json({ error: 'BUSINESS_ERROR', message: '该后端被备份引用，无法删除' }, { status: 422 })
    }
    backupStorages.remove(id)
    return new HttpResponse(null, { status: 204 })
  }),

  // ---- 定时任务（153）----
  domainRoute('get', '/schedules', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const url = new URL(info.request.url)
    const instanceId = url.searchParams.get('instanceId')
    const rows = instanceId
      ? schedules.list((s) => s.instanceId === Number(instanceId))
      : schedules.list()
    // 回填实例名（对齐真后端 ScheduleView.instanceName）：一次建 Map，避免逐行 O(n) 查找。
    const names = new Map<number, string>()
    for (const inst of db<{ id: number; name: string }>('instances').list()) names.set(inst.id, inst.name)
    return HttpResponse.json(rows.map((s) => ({ ...s, instanceName: names.get(s.instanceId) })))
  }),

  domainRoute('post', '/schedules', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const body = (await info.request.json()) as CreateScheduleBody
    const created = schedules.insert({
      uuid: `sch-${Date.now()}`,
      instanceId: body.instanceId,
      name: body.name,
      cronExpr: body.cronExpr,
      action: body.action,
      payload: body.payload ?? '',
      enabled: true,
      lastRun: null,
      createdAt: new Date().toISOString(),
    })
    return HttpResponse.json(created, { status: 201 })
  }),

  domainRoute('put', '/schedules/:id', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    const existing = schedules.get(id)
    if (!existing) return HttpResponse.json({ error: 'NOT_FOUND', message: '任务不存在' }, { status: 404 })
    const body = (await info.request.json()) as UpdateScheduleBody
    const patch: Partial<ScheduleInfo> = {}
    if (body.cronExpr !== undefined) patch.cronExpr = body.cronExpr
    if (body.action !== undefined) patch.action = body.action
    if (body.enabled !== undefined) patch.enabled = body.enabled
    if (body.payload !== undefined) patch.payload = body.payload
    const updated = schedules.update(id, patch)
    return HttpResponse.json(updated)
  }),

  domainRoute('delete', '/schedules/:id', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    schedules.remove(Number(info.params.id))
    return new HttpResponse(null, { status: 204 })
  }),

  domainRoute('get', '/schedules/:id/logs', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const scheduleId = Number(info.params.id)
    const url = new URL(info.request.url)
    const page = Number(url.searchParams.get('page') ?? '1')
    const pageSize = Number(url.searchParams.get('pageSize') ?? '20')
    const items = scheduleLogs.list((l) => l.scheduleId === scheduleId)
    return HttpResponse.json({ items, total: items.length, page, pageSize })
  }),
]
