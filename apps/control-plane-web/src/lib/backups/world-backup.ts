export interface WorldBackupSettings {
  revision: number
  enabled: boolean
  storageId: number
  worldDirs: string[]
  pluginDirs: string[]
  passwordEnv: string
  intervalMinutes: number
  keepLast: number
}

export interface WorldBackupPolicy extends WorldBackupSettings {
  nextRunAt: string | null
  lastSuccessAt: string | null
}

export interface WorldBackupInput extends WorldBackupSettings {
  confirmRetention: boolean
}

export interface WorldBackupRun {
  runId: string
  taskId: string
  // 任务发起人 ID，与后端 tasks.createdBy 一致；用于按任务归属收敛任务详情链接可见性。
  createdBy: number
  revision: number
  trigger: 'manual' | 'scheduled'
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

export interface WorldBackupRuns {
  items: WorldBackupRun[]
  total: number
  page: number
  pageSize: number
}

export function isWorldBackupActive(run: WorldBackupRun) {
  return run.state === 'pending' || run.state === 'running'
}

export function parseDirectories(value: string) {
  return value.split(/\r?\n/).map((dir) => dir.trim()).filter(Boolean)
}

export function worldBackupPath(prefix: string, uuid: string) {
  return [prefix.replace(/\/+$/, ''), 'world-backups', uuid].filter(Boolean).join('/')
}

export function needsRetentionConfirmation(previous: WorldBackupSettings | null, next: WorldBackupSettings) {
  return next.keepLast > 0 && (!previous?.keepLast || next.keepLast < previous.keepLast || next.storageId !== previous.storageId)
}

/** 表单只校验可以本地判断的约束，目录存在、链接、世界标志文件由节点复核。 */
export function validateWorldPolicy(input: WorldBackupSettings) {
  if (!Number.isInteger(input.storageId) || input.storageId <= 0) return 'storage'
  if (!input.worldDirs.length || input.worldDirs.length + input.pluginDirs.length > 128) return 'count'
  const paths = new Set<string>()
  for (const [dirs, plugins] of [[input.worldDirs, false], [input.pluginDirs, true]] as const) {
    for (const dir of dirs) {
      const parts = dir.split('/')
      if (/[\p{Cc}\p{Cs}\\:*?[\]]/u.test(dir) || parts.some((s) => !s || s !== s.trim() || s === '.' || s === '..')) return 'path'
      if (plugins ? parts[0] !== 'plugins' || parts.length < 3 : parts[0]!.toLowerCase() === 'plugins') return plugins ? 'plugin' : 'world'
      const path = dir.toLowerCase()
      if (paths.has(path)) return 'overlap'
      paths.add(path)
    }
  }
  for (const path of paths) {
    for (let i = path.indexOf('/'); i !== -1; i = path.indexOf('/', i + 1)) {
      if (paths.has(path.slice(0, i)!)) return 'overlap'
    }
  }
  if (!/^JM_WORLD_BACKUP_[A-Z0-9_]+$/.test(input.passwordEnv) || input.passwordEnv.length > 255) return 'password'
  if (!Number.isInteger(input.intervalMinutes) || input.intervalMinutes < 15 || input.intervalMinutes > 43200) return 'interval'
  if (!Number.isInteger(input.keepLast) || input.keepLast < 0 || input.keepLast > 1000) return 'retention'
  return null
}
