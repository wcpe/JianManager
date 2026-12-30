import { describe, expect, it } from 'vitest'
import type { Collection, CollectionAllowlist, DriftItem } from '@/api/gitOpsImport'
import { collectionProblem, driftState, parseLegacyIds, positiveId, validSegment } from './importChecks'

const sampledAt = '2026-03-05T05:06:07Z'
const digest = 'a'.repeat(64)
const safety = { readOnly: true, noWriteRPC: true, contentOmitted: true }
const rules: CollectionAllowlist = { instanceId: 8, revision: 3, paths: ['server.properties'], rules: [], safety }
const reading = { instanceId: 8, path: 'server.properties', status: 'checked', source: 'worker', sizeBytes: 2, sampledAt, sha256: digest }
const snapshot: Collection = {
  id: 'c1', ownerId: 3, state: 'finished', allowlistRevision: 3, startedAt: sampledAt, snapshots: [reading], safety,
}
const row: DriftItem = {
  id: 1, state: 'checked', instanceId: 8, path: reading.path, expectedHash: digest, actualHash: digest, sampledAt, updatedAt: sampledAt, safety,
}

describe('导入输入和采样状态', () => {
  it('编号只接受十进制正整数，附加旧层排除主层并拒绝重复、越界或空编号', () => {
    for (const id of ['0', '01', '-8', '4294967296', '1.5', '1e2', ' 7']) expect(positiveId(id)).toBeNull()
    expect(positiveId('4294967295')).toBe(4294967295)
    expect(parseLegacyIds(' 5,9，10 ', '15')).toEqual([5, 9, 10])
    expect(parseLegacyIds('', '1')).toEqual([])
    for (const ids of ['7,7', '8,1', '8,0', '5,,3', '1.3']) expect(parseLegacyIds(ids, '1')).toBeNull()
    expect(parseLegacyIds(Array.from({ length: 256 }, (_, i) => i + 2).join(','), '1')).toBeNull()
    expect(validSegment('release-1')).toBe(true)
    for (const part of ['..', '..\\x', 'x/y', 'x'.repeat(129)]) expect(validSegment(part)).toBe(false)
  })

  it('采集回读取最严格状态，拒绝部分失败、错实例、旧允许清单及未完成的采集', () => {
    expect(collectionProblem(snapshot, rules)).toBeNull()
    for (const patch of [{ state: 'running' }, { snapshots: [] }, { allowlistRevision: 2 }, { snapshots: [{ ...reading, instanceId: 7 }] },
      { snapshots: [{ ...reading, sha256: '' }] }, { snapshots: [{ ...reading, status: 'unknown' }] }, { snapshots: [{ ...reading, source: 'git' }] },
      { snapshots: [reading, { ...reading, path: 'config/test.yml' }] }, { safety: { ...safety, readOnly: false } }]) {
      expect(collectionProblem({ ...snapshot, ...patch }, rules)).toBe('COLLECTION_INVALID')
    }
    expect(collectionProblem({ ...snapshot, snapshots: [reading, { ...reading, errorCode: 'WORKER_UNAVAILABLE' }] }, rules)).toBe('WORKER_UNAVAILABLE')
  })

  it('只有服务端明确核实且采样证据完整时才显示一致', () => {
    expect(driftState(row)).toBe('checked')
    expect(driftState({ ...row, state: 'equivalent', reason: 'semantic_match', actualHash: 'b'.repeat(64) })).toBe('equivalent')
    expect(driftState({ ...row, state: 'equivalent', reason: 'semantic_match' })).toBe('unknown')
    expect(driftState({ ...row, state: 'mismatch', actualHash: 'b'.repeat(64) })).toBe('mismatch')
    expect(driftState({ ...row, state: 'unknown' })).toBe('unknown')
    for (const reason of ['stale', 'not_sampled', 'restarted', 'offline', 'read_failed', 'timeout', 'invalid_generation']) {
      expect(driftState({ ...row, reason })).toBe('unknown')
    }
    for (const patch of [{ sampledAt: undefined }, { sampledAt: 'invalid' }, { actualHash: 'b'.repeat(64) }, { actualHash: '', expectedHash: '' }]) {
      expect(driftState({ ...row, ...patch })).toBe('unknown')
    }
  })
})
