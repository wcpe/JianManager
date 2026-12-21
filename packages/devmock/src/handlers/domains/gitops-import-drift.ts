import { HttpResponse, type HttpResponseResolver } from 'msw'
import { db } from '../../db'
import { domainRoute } from '../../inject'
import { sessionPermissions } from './rbac'

type Info = Parameters<HttpResponseResolver>[0]
type Session = NonNullable<ReturnType<typeof sessionPermissions>>
type Choice = 'git' | 'legacy' | 'target' | 'instance' | 'manual'
type Hashes = Partial<Record<`${Exclude<Choice, 'manual'>}Hash`, string>>
interface Input {
  sourceType: 'flat_git' | 'legacy'; sourceId: number; revision: string; environment?: string; type?: string
  legacyVersionIds?: number[]; instanceId?: number; collectionId?: string
}
interface Entry extends Hashes {
  id: number; targetPath: string; repoPath: string; targetKind: string; environment: string; instanceId?: number
  sourceKind: string; sourceHash: string; sizeBytes: number; selected: boolean; state: string; conflictId?: number
  legacyVersionId?: number; scopeLevel?: string; safety: { contentOmitted: boolean; readOnlySource: boolean }
}
interface Batch {
  id: number; ownerId: number; key: string; input: Input; state: string; revision: number; workspaceId?: number
  sourceCommit: string; sourceTree: string; bindingRevision: number; createdAt: string; entries: Entry[]
}
interface Conflict extends Hashes {
  id: number; batchId: number; entryId: number; path: string; state: string; revision: number
  decision?: Choice; resolvedAt?: string; resolvedBy?: number
}
interface Drift {
  id: number; ownerId: number; instanceId: number; environment: string; path: string; state: string; reason: string
  expectedHash: string; actualHash?: string; sourceType?: string; sourceRevision?: string; sampledAt?: string; updatedAt: string
}
interface Snapshot {
  id: string; ownerId: number; allowlistRevision: number; state: string; startedAt: string; finishedAt: string
  snapshots: { instanceId: number; path: string; source: string; status: string; sha256: string; sizeBytes: number; sampledAt: string }[]
}
interface ManagedFile {
  id: number
  instanceId: number
  path: string
  environment: string
  repoPath: string
  batchId: number
  entryId: number
  sourceId: number
  bindingRevision: number
  sourceCommit: string
  sourceTree: string
  expectedHash: string
  createdBy: number
  createdAt: string
}

const batches = db<Batch>('gitOpsImports')
const conflicts = db<Conflict>('gitOpsImportConflicts')
const manual = db<{ id: number; content: string }>('gitOpsImportManual')
const collections = db<Snapshot>('gitOpsCollections')
const drift = db<Drift>('gitOpsDrift')
const managedFiles = db<ManagedFile>('gitOpsManagedFiles')
const snapshots = db<{ id: string; tree: string; parent: string; committedAt: string; files: Record<string, string> }>('gitOpsSnapshots')
const safety = { readOnly: true, noWriteRPC: true, contentOmitted: true }
const now = () => new Date().toISOString()
const fail = (status: number, error: string) => HttpResponse.json({ error }, { status })
const invalid = () => fail(400, 'INVALID_REQUEST')
const missing = () => fail(404, 'NOT_FOUND')
const stale = () => fail(409, 'SOURCE_CHANGED')
const forbidden = () => fail(403, 'FORBIDDEN')
const can = (s: Session, node: string) => s.isPlatformAdmin || s.nodes.includes(node)
const needsInstance = (input: Input) => !!(input.instanceId || input.collectionId || input.legacyVersionIds?.length || input.sourceType === 'legacy')
const allowed = (s: Session, id: number) => batches.find(b => b.id === id && b.ownerId === s.userId && (!needsInstance(b.input) || can(s, 'instance.read')))
const encoder = new TextEncoder()
const contents = { git: 'view-distance=8\n', legacy: 'view-distance=6\n', target: 'view-distance=10\n', instance: 'view-distance=12\n' }
const extraFile = 'settings:\n  debug: false\n'

async function sha(text: string) {
  const bytes = await crypto.subtle.digest('SHA-256', encoder.encode(text))
  return Array.from(new Uint8Array(bytes), byte => byte.toString(16).padStart(2, '0')).join('')
}

function route(method: 'post' | 'get', path: string, node: string, handle: (info: Info, s: Session) => Response | Promise<Response>) {
  return domainRoute(method, `/gitops/${path}`, info => {
    const session = sessionPermissions(info)
    if (!session) return fail(401, 'UNAUTHORIZED')
    if (!can(session, 'workspace.read') || !can(session, node)) return forbidden()
    return handle(info, session)
  })
}

function managedRoute(method: 'post' | 'get', path: string, write: boolean, handle: (info: Info, s: Session) => Response | Promise<Response>) {
  return domainRoute(method, `/gitops/managed-files/${path}`, info => {
    const session = sessionPermissions(info)
    if (!session) return fail(401, 'UNAUTHORIZED')
    if (!can(session, 'workspace.read') || !can(session, 'instance.read')) return forbidden()
    if (write && (!can(session, 'workspace.write') || !can(session, 'instance.write'))) return forbidden()
    return handle(info, session)
  })
}

function response(batch: Batch) {
  const { input, id, revision, workspaceId, createdAt, sourceCommit, sourceTree, bindingRevision, state, entries } = batch
  return HttpResponse.json({ id, sourceType: input.sourceType, sourceId: input.sourceId, sourceRevision: input.revision,
    environment: input.environment || 'default', instanceId: input.instanceId, type: input.type, collectionId: input.collectionId,
    revision, workspaceId, createdAt, sourceCommit, sourceTree, bindingRevision, state, entries, hashAlgorithm: 'sha256' })
}

function binding() {
  return db<{ id: number; source: { enabled: boolean; commit: string; tree: string; revision: number } }>('gitHubSource').get(1)?.source
}

// 故意提供一处目标冲突与一处无冲突路径，能在同一批次试验跳过、手工合并和不同来源。
async function preview({ request }: Info, session: Session) {
  const input = await request.json() as Input
  if (needsInstance(input) && !can(session, 'instance.read')) return forbidden()
  if (input.sourceType === 'flat_git' ? input.sourceId !== 1 || !/^[a-f0-9]{40}$/.test(input.revision)
    : input.sourceType !== 'legacy' || !input.sourceId || !/^[1-9]\d*$/.test(input.revision)) return invalid()
  const source = binding()
  if (source && (!source.enabled || !source.commit || (input.sourceType === 'flat_git' && input.revision !== source.commit))) return stale()
  if (input.collectionId) {
    const item = collections.get(input.collectionId)
    if (!item || item.ownerId !== session.userId) return missing()
    input.instanceId ??= item.snapshots[0]?.instanceId
    if (!item.snapshots.some(row => row.instanceId === input.instanceId)) return invalid()
  }
  const key = JSON.stringify([session.userId, input, source?.revision, source?.commit])
  const old = batches.find(row => row.key === key)
  if (old) return response(old)
  const { instanceId, type, sourceType } = input
  const environment = input.environment || 'default'
  const base = `environments/${environment}/${instanceId ? `instances/${instanceId}` : type ? `types/${type}` : 'base'}`
  const targetKind = instanceId ? 'instance_override' : type ? 'type_baseline' : 'environment_baseline'
  const common = { targetKind, instanceId, environment, selected: false, safety: { contentOmitted: true, readOnlySource: true } }
  const legacyVersionId = sourceType === 'legacy' ? Number(input.revision) : input.legacyVersionIds?.[0]
  const hashes = {
    gitHash: sourceType === 'flat_git' ? await sha(contents.git) : undefined,
    legacyHash: legacyVersionId ? await sha(contents.legacy) : undefined,
    targetHash: await sha(contents.target), instanceHash: input.collectionId ? await sha(contents.instance) : undefined,
  }
  const extraHash = await sha(extraFile)
  const batch = batches.insert({ ownerId: session.userId, input, key, revision: 1, state: 'preview', createdAt: now(),
    sourceCommit: source?.commit ?? (sourceType === 'flat_git' ? input.revision : 'a'.repeat(40)),
    sourceTree: source?.tree ?? 'b'.repeat(40), bindingRevision: source?.revision ?? 1, entries: [] })
  const targetPath = 'server.properties'
  const row = conflicts.insert({ batchId: batch.id, entryId: batch.id * 2 - 1, path: targetPath, revision: 1, state: 'open', ...hashes })
  batch.entries.push({ ...common, ...hashes, id: row.entryId, targetPath, repoPath: `${base}/${targetPath}`, legacyVersionId,
    scopeLevel: legacyVersionId ? 'global' : undefined, state: 'open', conflictId: row.id, sourceHash: '', sourceKind: '', sizeBytes: 0 })
  if (sourceType === 'flat_git' || input.legacyVersionIds?.length) {
    batch.entries.push({ ...common, id: row.entryId + 1, targetPath: 'config/paper.yml', repoPath: `${base}/config/paper.yml`,
      state: 'preview', sourceKind: sourceType, sourceHash: extraHash, sizeBytes: encoder.encode(extraFile).length,
      ...(sourceType === 'flat_git' ? { gitHash: extraHash } : { legacyHash: extraHash, legacyVersionId: input.legacyVersionIds?.[0] }) })
  }
  return response(batch)
}

async function resolve({ params, request }: Info, session: Session) {
  const row = conflicts.get(Number(params.id))
  const batch = row && allowed(session, row.batchId)
  if (!batch || !row) return missing()
  const { revision, decision, content } = await request.json() as { revision: number; decision: Choice; content?: string }
  if (revision !== row.revision || row.state !== 'open' || batch.workspaceId) return stale()
  if (decision === 'manual' ? !content : content !== undefined || !row[`${decision}Hash`]) return invalid()
  if (decision === 'manual' && content) manual.insert({ id: row.id, content })
  Object.assign(row, { revision: revision + 1, decision, state: 'resolved', resolvedAt: now(), resolvedBy: session.userId })
  batch.revision++
  batch.state = 'draft'
  for (const entry of batch.entries) if (entry.conflictId === row.id) entry.state = 'resolved'
  return HttpResponse.json(row)
}

async function confirm({ request, params }: Info, session: Session) {
  const batch = allowed(session, Number(params.id))
  if (!batch) return missing()
  const { revision, entries } = await request.json() as { revision: number; entries: { entryId: number; selected: boolean }[] }
  const selected = entries.filter(e => e.selected).map(e => e.entryId)
  const chosen = batch.entries.filter(e => selected.includes(e.id))
  if (!selected.length || selected.length !== chosen.length) return invalid()
  if (batch.workspaceId) return revision + 1 === batch.revision && batch.entries.every(e => e.selected === selected.includes(e.id)) ? response(batch) : stale()
  const source = binding()
  if (revision !== batch.revision || (source && (!source.enabled || source.revision !== batch.bindingRevision || source.commit !== batch.sourceCommit))) return stale()
  if (batch.entries.some(e => e.state === 'open')) return fail(409, 'CONFLICT_UNRESOLVED')
  const drafts = await Promise.all(chosen.map(async entry => {
    const row = entry.conflictId ? conflicts.get(entry.conflictId) : undefined
    const decision = row?.decision
    const content = !decision ? extraFile : decision === 'manual' ? manual.get(row!.id)!.content : contents[decision]
    const sourceKind = !decision ? entry.sourceKind : decision === 'git' ? 'flat_git' : decision
    return { entry, sourceKind, content, sourceHash: await sha(content) }
  }))
  // 复用个人工作区域的集合和自增编号，跳转后可直接看到刚写入的文件。
  const ownerId = session.userId
  const { sourceCommit, sourceTree } = batch
  if (!snapshots.get(sourceCommit)) {
    snapshots.insert({ id: sourceCommit, tree: sourceTree, parent: '', committedAt: batch.createdAt,
      files: Object.fromEntries(drafts.map(({ entry }) => [entry.repoPath, contents.target])) })
  }
  const ws = { ownerId, sourceId: 1, sourceRevision: batch.bindingRevision, branch: `import/${batch.id}`, branchPending: true,
    headCommit: sourceCommit, baseCommit: sourceCommit, headTree: sourceTree, baseTree: sourceTree, state: 'dirty',
    revision: 1 + drafts.length, createdAt: now(), updatedAt: now() }
  const workspaceId = db<typeof ws & { id: number }>('gitOpsWorkspaces').insert(ws).id
  for (const { entry, sourceKind, content, sourceHash } of drafts) {
    const file = { workspaceId, path: entry.repoPath, content, baseExists: !!entry.targetHash,
      baseContent: entry.targetHash ? contents.target : '', revision: 1, staged: false }
    db<typeof file & { id: number }>('gitOpsWorkspaceFiles').insert(file)
    Object.assign(entry, { sourceKind, sourceHash, state: 'confirmed', selected: true, sizeBytes: encoder.encode(content).length })
    if (!entry.instanceId) continue
    const current = drift.find(row => row.ownerId === ownerId && row.instanceId === entry.instanceId && row.path === entry.targetPath && row.environment === entry.environment)
    const expected = { ownerId, instanceId: entry.instanceId, path: entry.targetPath, environment: entry.environment, sourceType: sourceKind,
      expectedHash: sourceHash, state: 'unknown', reason: 'not_sampled', sourceRevision: batch.input.revision, updatedAt: now() }
    if (current) drift.update(current.id, expected)
    else drift.insert(expected)
  }
  batch.workspaceId = workspaceId
  batch.state = 'confirmed'
  batch.revision++
  return response(batch)
}

function sourceContent(entry: Entry) {
  if (entry.sourceKind === 'flat_git') return contents.git
  if (entry.sourceKind === 'legacy') return contents.legacy
  if (entry.sourceKind === 'instance') return contents.instance
  if (entry.sourceKind === 'target') return contents.target
  return extraFile
}

async function adoptManaged({ params, request }: Info, session: Session) {
  const instanceId = Number(params.instanceId)
  const input = await request.json() as { batchId: number; entryId: number; sourceCommit: string }
  const batch = batches.find(row => row.id === input.batchId && row.ownerId === session.userId && row.state === 'confirmed' && Boolean(row.workspaceId))
  const entry = batch?.entries.find(row => row.id === input.entryId && row.instanceId === instanceId && row.selected && row.state === 'confirmed')
  if (!batch || !entry) return missing()
  const source = binding()
  const currentCommit = source?.commit || batch.sourceCommit
  if (!source?.enabled && source) return stale()
  if (input.sourceCommit !== currentCommit || batch.sourceCommit !== currentCommit) return stale()
  if (!entry.targetPath || !(entry.targetPath === 'server.properties' || entry.targetPath.startsWith('config/'))) return fail(422, 'ALLOWLIST_VIOLATION')
  const content = sourceContent(entry)
  if (await sha(content) !== entry.sourceHash) return stale()
  const same = managedFiles.find(row => row.instanceId === instanceId && row.path === entry.targetPath)
  if (same) {
    return same.batchId === batch.id && same.entryId === entry.id && same.sourceCommit === input.sourceCommit ? HttpResponse.json(same) : stale()
  }
  const existing = managedFiles.find(row => row.batchId === batch.id && row.entryId === entry.id && row.sourceCommit === input.sourceCommit)
  if (existing) return HttpResponse.json(existing)
  const file: ManagedFile = {
    id: managedFiles.list().length + 1, instanceId, path: entry.targetPath, environment: entry.environment,
    repoPath: entry.repoPath, batchId: batch.id, entryId: entry.id, sourceId: batch.input.sourceId,
    bindingRevision: batch.bindingRevision, sourceCommit: input.sourceCommit, sourceTree: batch.sourceTree,
    expectedHash: entry.sourceHash, createdBy: session.userId, createdAt: now(),
  }
  managedFiles.insert(file)
  const current = drift.find(row => row.ownerId === session.userId && row.instanceId === instanceId && row.path === entry.targetPath && row.environment === entry.environment)
  const patch = { sourceType: 'managed_git', sourceRevision: input.sourceCommit, expectedHash: entry.sourceHash, state: 'unknown', reason: 'not_sampled', updatedAt: now() }
  if (current) drift.update(current.id, patch)
  else drift.insert({ ...patch, ownerId: session.userId, instanceId, path: entry.targetPath, environment: entry.environment })
  return HttpResponse.json(file)
}

function listManaged({ params }: Info, session: Session) {
  const instanceId = Number(params.instanceId)
  return HttpResponse.json({ items: managedFiles.list(row => row.instanceId === instanceId && (can(session, 'instance.read') || row.createdBy === session.userId)) })
}

async function releaseManaged({ params, request }: Info, session: Session) {
  const instanceId = Number(params.instanceId)
  const { id } = await request.json() as { id: number }
  const row = managedFiles.get(id)
  if (!row || row.instanceId !== instanceId) return missing()
  managedFiles.remove(row.id)
  const current = drift.find(item => item.ownerId === session.userId && item.instanceId === instanceId && item.path === row.path && item.sourceType === 'managed_git')
  if (current) drift.update(current.id, { sourceType: 'import', sourceRevision: row.sourceCommit, reason: 'not_sampled', state: 'unknown', updatedAt: now() })
  return HttpResponse.json({ id: row.id, instanceId })
}

export const handlers = [
  managedRoute('get', ':instanceId', false, listManaged),
  managedRoute('post', ':instanceId/adopt', true, adoptManaged),
  managedRoute('post', ':instanceId/release', true, releaseManaged),
  route('post', 'imports/preview', 'workspace.read', preview),
  route('get', 'imports/:id', 'workspace.read', ({ params }, session) => {
    const batch = allowed(session, Number(params.id))
    return batch ? response(batch) : missing()
  }),
  route('post', 'imports/:id/confirm', 'workspace.write', confirm),
  route('get', 'conflicts', 'workspace.read', ({ request }, session) => {
    const q = new URL(request.url).searchParams
    const batch = allowed(session, Number(q.get('batchId')))
    if (!batch) return missing()
    const items = conflicts.list(row => row.batchId === batch.id && (!q.has('state') || row.state === q.get('state')))
    return HttpResponse.json({ items, total: items.length })
  }),
  route('post', 'conflicts/:id/resolve', 'workspace.write', resolve),
  route('get', 'collection-allowlists/:instanceId', 'instance.read', ({ params }) => HttpResponse.json({
    instanceId: Number(params.instanceId), revision: 1, paths: ['server.properties', 'config/'],
    rules: ['仅采集配置文本', '拒绝世界、凭据、二进制、绝对路径、父级路径和软链接'], safety,
  })),
  route('post', 'collections', 'instance.read', async ({ request }, session) => {
    const { instanceIds, allowlistRevision } = await request.json() as { instanceIds: number[]; allowlistRevision: number }
    if (allowlistRevision !== 1) return fail(422, 'ALLOWLIST_VIOLATION')
    if (!instanceIds.length || new Set(instanceIds).size !== instanceIds.length) return invalid()
    const sha256 = await sha(contents.instance)
    const sampledAt = now()
    const row = collections.insert({ id: crypto.randomUUID(), ownerId: session.userId, allowlistRevision, state: 'finished',
      startedAt: sampledAt, finishedAt: sampledAt, snapshots: instanceIds.map(instanceId => ({ instanceId, path: 'server.properties',
        source: 'worker', status: 'checked', sampledAt, sha256, sizeBytes: encoder.encode(contents.instance).length })) })
    return HttpResponse.json({ collectionId: row.id, state: row.state }, { status: 201 })
  }),
  route('get', 'collections/:id', 'instance.read', ({ params }, session) => {
    const item = collections.get(String(params.id))
    return item?.ownerId === session.userId ? HttpResponse.json({ ...item, safety }) : missing()
  }),
  route('get', 'drift', 'instance.read', ({ request }, session) => {
    const q = new URL(request.url).searchParams
    const rows = drift.list(row => row.ownerId === session.userId && row.id > Number(q.get('cursor')) &&
      (!q.has('instanceId') || row.instanceId === Number(q.get('instanceId'))) && (!q.has('state') || row.state === q.get('state')) &&
      (!q.has('environment') || row.environment === q.get('environment')))
    const items = rows.slice(0, 100).map(({ ownerId: _ownerId, ...item }) => ({ ...item, safety }))
    return HttpResponse.json({ items, nextCursor: rows.length > 100 ? String(rows[99].id) : null })
  }),
  route('post', 'drift/:instanceId/sample', 'instance.read', async ({ params }, session) => {
    const instanceId = Number(params.instanceId)
    const actualHash = await sha(contents.instance)
    for (const row of drift.list(item => item.ownerId === session.userId && item.instanceId === instanceId)) {
      const matched = row.expectedHash === actualHash
      drift.update(row.id, { actualHash, state: matched ? 'checked' : 'mismatch', reason: matched ? 'matched' : 'hash_mismatch', sampledAt: now(), updatedAt: now() })
    }
    return HttpResponse.json({ instanceId })
  }),
]
