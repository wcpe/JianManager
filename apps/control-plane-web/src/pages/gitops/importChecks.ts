import type { Collection, CollectionAllowlist, DriftItem, DriftState } from '@/api/gitOpsImport'

/** 路由要求十进制正整数，拒绝科学计数法、前导零和越界编号。 */
export function positiveId(raw: string) {
  return /^[1-9]\d{0,9}$/.test(raw) && Number(raw) <= 0xffffffff ? Number(raw) : null
}

export function parseLegacyIds(raw: string, primary?: string) {
  const parts = raw.trim() ? raw.split(/[,，]/).map(part => part.trim()) : []
  if (primary) parts.push(primary)
  if (parts.length > 256 || parts.some(part => !positiveId(part)) || new Set(parts).size !== parts.length) return null
  if (primary) parts.pop()
  return parts.map(Number)
}

export function validSegment(raw: string) {
  return raw.length <= 128 && raw !== '.' && raw !== '..' && !/[/\\]/.test(raw)
}

const DIGEST = /^[a-f0-9]{64}$/

/** 同步采集成功只表明拿到回执；必须核对该实例所有快照，不允许忽略其中失败的一项。 */
export function collectionProblem(result: Collection, rules: CollectionAllowlist) {
  const failure = result.errorCode || result.snapshots.find(row => row.errorCode)?.errorCode
  if (failure) return failure
  if (result.state !== 'finished' || rules.revision !== result.allowlistRevision || !result.snapshots.length ||
    !result.safety?.readOnly || !result.safety.noWriteRPC || !result.safety.contentOmitted ||
    result.snapshots.some(row => row.instanceId !== rules.instanceId || !row.path || row.status !== 'checked' ||
      !rules.paths.some(path => path.endsWith('/') ? row.path.startsWith(path) : path === row.path) ||
      row.source !== 'worker' || !Number.isFinite(Date.parse(row.sampledAt)) || !DIGEST.test(row.sha256 ?? ''))) return 'COLLECTION_INVALID'
  return null
}

/** 旧实际值即使等于期望也不能将未知升级为一致；采样时刻和完整摘要同样不可缺。 */
export function driftState(row: DriftItem): DriftState {
  if (row.state === 'equivalent' && row.reason === 'semantic_match' && row.sampledAt && Number.isFinite(Date.parse(row.sampledAt)) &&
    DIGEST.test(row.expectedHash ?? '') && DIGEST.test(row.actualHash ?? '') && row.expectedHash !== row.actualHash) return 'equivalent'
  if (row.state === 'mismatch') return 'mismatch'
  if (row.state === 'checked' && row.sampledAt && Number.isFinite(Date.parse(row.sampledAt)) && (!row.reason || row.reason === 'matched') &&
    DIGEST.test(row.expectedHash ?? '') && row.expectedHash === row.actualHash) return 'checked'
  return 'unknown'
}
