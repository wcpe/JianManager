import { http, HttpResponse } from 'msw'
import { API } from '@jianmanager/devmock/api'
import { requirePlatformAdmin } from '@jianmanager/devmock/auth-middleware'

const createdAt = '2026-03-05T05:06:07Z'
const manifests = ['verified', 'candidate', 'invalid'].map((state, index) => ({
  id: 3 - index, state, environment: index === 2 ? 'staging' : 'test', createdAt,
  sourceCommit: 'ad437c1e'.repeat(5), sourceTree: 'e59b0ce4'.repeat(5),
  revision: 2, artifactLockId: 'instance-config-' + 'b'.repeat(64), digest: 'a94eb8f0'.repeat(8),
}))
// The restored tree has a separate commit, manifest and delivery.
const replay = { ...manifests[0], id: 5, sourceCommit: 'f28937ad'.repeat(5), digest: 'b2701d9c'.repeat(8) }
const batch = { id: 6, createdBy: 2, manifestId: String(replay.id), uuid: 'example-release', state: 'succeeded', mode: 'approval', createdAt, updatedAt: createdAt }
const rollback = { id: 4, environment: 'test', state: 'succeeded', approvalState: 'approved',
  targetManifestId: 3, createdBy: 2, approvedBy: 1, targetRevision: 2, replayManifestId: replay.id, deliveryId: 6, targetIds: [7], createdAt }

function list<T extends { environment?: string; state?: string; manifestId?: string | number }>(rows: T[], query: URLSearchParams) {
  const items = rows.filter(row => (!query.get('environment') || query.get('environment') === row.environment) &&
    (!query.get('state') || query.get('state') === row.state) && (!query.get('manifestId') || query.get('manifestId') === String(row.manifestId)))
  return { items, total: items.length }
}

function get(path: string, data: (id: number, params: URLSearchParams) => object | undefined) {
  return http.get(API('/gitops/' + path), info => {
    const denied = requirePlatformAdmin(info)
    if (denied) return denied
    const result = data(Number(info.params.id), new URL(info.request.url).searchParams)
    return result ? HttpResponse.json(result) : HttpResponse.json({ error: 'NOT_FOUND' }, { status: 404 })
  })
}

// Browser-only fixtures. No operation here approves, deploys or replays a release.
export const releasePreviewHandlers = [
  get('manifests', (_, params) => list([replay, ...manifests], params)),
  get('manifests/:id', id => [replay, ...manifests].find(row => row.id === id)),
  get('manifests/:id/jar-options', () => ({ items: [] })),
  get('manifests/:id/items', () => ({
    items: ['server.properties', 'config/paper-global.yml'].map((path, index) => ({
      id: index + 1, targetId: 7, kind: 'config', path, digest: '20c1fe85'.repeat(8),
    })), total: 2,
  })),
  get('deliveries', (_, params) => list([batch], params)),
  get('deliveries/:id', id => id === batch.id ? batch : undefined),
  get('deliveries/:id/targets', () => ({ items: [{ id: 1, targetId: 7, state: 'readback_ok', retryCount: 0, expectedDigest: 'a'.repeat(64), appliedDigest: 'a'.repeat(64) }], total: 1 })),
  get('deliveries/:id/steps', () => ({ items: ['prepare', 'apply', 'readback', 'activate'].map((name, index) => ({
    id: index + 1, targetId: 1, name, state: index === 3 ? 'skipped' : 'succeeded', attempt: 1,
    receipt: index === 3 ? 'disk_written_pending_restart:2' : index === 1 ? 'written:0,unchanged:2' : '',
  })) })),
  get('deliveries/:id/events', () => ({ items: [{ id: 1, kind: 'delivery.target_readback', createdAt }] })),
  get('rollbacks', (_, params) => list([rollback], params)),
  get('rollbacks/:id', id => id === rollback.id ? rollback : undefined),
  get('rollbacks/:id/targets', () => ({ items: [{ id: 1, instanceId: 7, state: 'succeeded', reason: 'disk_written_pending_restart' }], total: 1 })),
  get('rollback-candidates', (_, params) => list(manifests.filter(row => row.state === 'verified' &&
    (!params.get('instanceId') || params.get('instanceId') === '7')).map(row => ({
    ...row, manifestId: row.id, available: true, targetIds: [7],
  })), params)),
]
