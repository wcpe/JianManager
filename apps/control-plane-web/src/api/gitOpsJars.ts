import type { GitOpsDeliveryBatch, GitOpsDeliveryTarget } from './gitOpsDeliveries'

export interface JarLock {
  jarLockId?: string
  jarLockDigest?: string
}
export interface JarIdentity {
  plugin: string
  version: string
  sha256: string
}
export interface JarOption extends Required<JarLock>, JarIdentity {
  targetId: number
}
export interface JarHistory extends JarLock {
  historyDeliveryId?: number
}
export interface DeliveryScope extends JarLock, Partial<JarIdentity> {
  manifestId: string
  targetIds: number[]
}

export interface RuntimeFacts {
  platform?: 'velocity' | 'paper' | 'folia'
  observedMax?: number
  motdVerified?: boolean
}

interface PluginObservation extends RuntimeFacts {
  platform: NonNullable<RuntimeFacts['platform']>
  plugin: string
  enabled: boolean
  version: string
  checkedAt: string
  processStartedAt?: string
}

export function validRuntimeFacts(row: RuntimeFacts) {
  const backend = row.platform === 'paper' || row.platform === 'folia'
  return (backend || row.platform === 'velocity' || row.platform === undefined) &&
    (row.motdVerified === undefined || (backend && typeof row.motdVerified === 'boolean')) &&
    Number.isSafeInteger(row.observedMax) && Number(row.observedMax) > 0 && Number(row.observedMax) <= 2147483647
}

function validPluginRuntime(receipt: JarReceipt) {
  const info = receipt.runtime
  if (info === undefined) return true
  if (!info || info.enabled !== true || info.plugin !== receipt.plugin || info.version !== receipt.version ||
      !Number.isFinite(Date.parse(info.checkedAt))) return false
  if (info.platform === 'velocity') return !info.observedMax && !info.processStartedAt && !info.motdVerified
  return !!info.platform && validRuntimeFacts(info) && Date.parse(info.processStartedAt ?? '') < Date.parse(info.checkedAt)
}

export interface JarReceipt extends JarIdentity, Required<JarLock> {
  targetId: number
  generation: string
  state: 'activated'
  runtime?: PluginObservation
  configDigest: string
}

function digest(value: unknown): value is string {
  return typeof value === 'string' && /^[a-f0-9]{64}$/.test(value)
}

export function hasJar(record: JarHistory & Partial<Pick<GitOpsDeliveryBatch, 'jarReceipt' | 'jarPlugin' | 'jarVersion' | 'jarSha256'>>) {
  return !!(record.jarLockId || record.jarLockDigest || record.historyDeliveryId || record.jarReceipt ||
    record.jarPlugin || record.jarVersion || record.jarSha256)
}

export function validLock(lock: JarLock): lock is Required<JarLock> {
  return digest(lock.jarLockId) && digest(lock.jarLockDigest)
}

export function validIdentity(data: Partial<JarIdentity>): data is JarIdentity {
  return typeof data.plugin === 'string' && /^[A-Za-z0-9][A-Za-z0-9_.-]{0,126}$/u.test(data.plugin) &&
    typeof data.version === 'string' && /^[\p{L}\p{N}_.+()#~-]{1,128}$/u.test(data.version) && digest(data.sha256)
}

export function validHistory(row: JarHistory & { environment: string; targetIds?: number[] }) {
  return !hasJar(row) || (row.environment === 'test' && row.targetIds?.length === 1 &&
    Number.isSafeInteger(row.targetIds[0]) && Number(row.targetIds[0]) > 0 &&
    Number.isSafeInteger(row.historyDeliveryId) && Number(row.historyDeliveryId) > 0 && validLock(row))
}

export function validScope(scope?: DeliveryScope): scope is DeliveryScope {
  return !!scope && typeof scope.manifestId === 'string' && /^[1-9]\d{0,9}$/.test(scope.manifestId)
    && Array.isArray(scope.targetIds) && scope.targetIds.length > 0 && scope.targetIds.every(n => Number.isSafeInteger(n) && n > 0)
    && ((!hasJar(scope) && !scope.plugin && !scope.version && !scope.sha256) ||
      (scope.targetIds.length === 1 && validLock(scope) && validIdentity(scope)))
}

// A complete, matching activation receipt is necessary even if a batch says “succeeded”.
export function readJarReceipt(batch: GitOpsDeliveryBatch, targets?: GitOpsDeliveryTarget[]): JarReceipt | undefined {
  if (batch.state !== 'succeeded' || !validLock(batch) || !batch.jarReceipt || targets?.length !== 1) return
  const [target] = targets
  if (!target || !Number.isSafeInteger(target.targetId) || target.targetId <= 0 || target.state !== 'activated' || target.batchId !== batch.id || target.currentStep ||
    !digest(target.expectedDigest) || target.appliedDigest !== target.expectedDigest) return
  try {
    const receipt: JarReceipt = JSON.parse(batch.jarReceipt)
    if (receipt?.state !== 'activated' || receipt.targetId !== target.targetId ||
      receipt.configDigest !== target.expectedDigest || !validIdentity(receipt) ||
      receipt.plugin !== batch.jarPlugin || receipt.version !== batch.jarVersion || receipt.sha256 !== batch.jarSha256 ||
      receipt.jarLockId !== batch.jarLockId || receipt.jarLockDigest !== batch.jarLockDigest || !digest(receipt.generation) || !validPluginRuntime(receipt)) return
    return receipt
  } catch {
    return
  }
}
