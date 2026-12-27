import { HttpResponse } from 'msw'
import { db } from '../../db'
import { domainRoute } from '../../inject'
import { sessionPermissions } from './rbac'

/** 开发和测试共用的内存仓库。分支与已推送快照共享，草稿和冲突按工作区隔离。 */
interface Workspace {
  id: number; sourceId: number; sourceRevision: number; ownerId: number; branch: string; branchPending: boolean
  headCommit: string; headTree: string; baseCommit: string; baseTree: string; rebaseCommit?: string
  state: 'ready' | 'dirty' | 'conflict'; revision: number; createdAt: string; updatedAt: string
}
interface TextFile { id: number; path: string; content: string; revision: number }
interface Draft extends TextFile { workspaceId: number; baseExists: boolean; baseContent: string; staged: boolean }
interface Conflict extends TextFile { workspaceId: number; baseContent: string; ours: string; theirs: string; resolved: boolean }
interface Baseline extends TextFile { ownerId: number; sourceId: number; environment: string; type: string }
interface Override extends TextFile { baselineId: number; instanceId: number }
export interface Snapshot { id: string; tree: string; parent: string; committedAt: string; files: Record<string, string> }
interface Branch { id: string; head: string }

const workspaces = db<Workspace>('gitOpsWorkspaces')
const files = db<Draft>('gitOpsWorkspaceFiles')
const conflicts = db<Conflict>('gitOpsConflicts')
const baselines = db<Baseline>('gitOpsBaselines')
const overrides = db<Override>('gitOpsOverrides')
const initial = 'a'.repeat(40)
export const snapshots = db<Snapshot>('gitOpsSnapshots', () => [{
  id: initial, tree: 'b'.repeat(40), parent: '', committedAt: '2026-03-05T05:06:07Z',
  files: { 'environments/test/base/server.properties': 'motd=Welcome' },
}])
const branches = db<Branch>('gitOpsBranches', () => ['main', 'master', 'release/test', 'release/staging'].map(id => ({ id, head: initial })))
const fail = (status: number, error: string) => HttpResponse.json({ error }, { status })
const invalid = () => fail(400, 'INVALID_REQUEST')
const notFound = () => fail(404, 'NOT_FOUND')
const conflict = () => fail(409, 'REVISION_CONFLICT')
const forbidden = () => fail(403, 'FORBIDDEN')
const invalidRef = () => fail(422, 'INVALID_REFERENCE')
const deniedBranch = () => fail(409, 'BRANCH_PROTECTED')
const protectedBranch = (name: string) => /^(main|master)$/i.test(name)
const validText = (text: string) => typeof text === 'string' && !/\$\{|JM_GITOPS_|(?:password|passwd|token|secret|api[_-]?key)\s*[:=]\s*\S/i
  .test(text.replace(/\$\{JM_GITOPS_VALUE_[A-Z0-9_]{1,239}\}/g, ''))
const validPath = (path: string) => /\.(properties|ya?ml|toml|json|conf|txt|ini)$/i.test(path) &&
  path.split('/').every(part => part && !part.startsWith('.') && !/^(world|backups?|keys)$/i.test(part))
const drafts = (ws: Workspace) => files.list(f => f.workspaceId === ws.id)
const changed = (f: Draft) => !f.baseExists || f.content !== f.baseContent
const issues = (ws: Workspace) => conflicts.list(c => c.workspaceId === ws.id)
const touch = (ws: Workspace) => {
  ws.revision++
  ws.updatedAt = new Date().toISOString()
  ws.state = ws.rebaseCommit ? 'conflict' : drafts(ws).some(changed) ? 'dirty' : 'ready'
  return ws
}

function loadSnapshot(ws: Workspace, snapshot: Snapshot) {
  for (const row of drafts(ws)) files.remove(row.id)
  for (const [path, content] of Object.entries(snapshot.files)) {
    files.insert({ workspaceId: ws.id, path, content, baseContent: content, baseExists: true, staged: false, revision: ws.revision })
  }
  ws.headCommit = ws.baseCommit = snapshot.id
  ws.headTree = ws.baseTree = snapshot.tree
}

function newSnapshot(parent: string, contents: Record<string, string>) {
  const id = (snapshots.list().length + 1).toString(16).padStart(40, '0')
  return snapshots.insert({ id, tree: id, parent, committedAt: new Date().toISOString(), files: contents })
}

function summary(ws: Workspace, query = new URLSearchParams()) {
  const path = query.get('path')
  const base = query.get('base'), target = query.get('target')
  let items = drafts(ws).filter(changed).map(f => ({
    path: f.path, before: f.baseContent, after: f.content, staged: f.staged, kind: f.baseExists ? 'modified' : 'added',
  }))
  if (base || target) {
    const a = snapshots.get(base ?? '')?.files, b = snapshots.get(target ?? '')?.files
    if (!a || !b) return notFound()
    items = [...new Set([...Object.keys(a), ...Object.keys(b)])].filter(p => a[p] !== b[p]).map(p => ({
      path: p, before: a[p] ?? '', after: b[p] ?? '', staged: false,
      kind: !(p in a) ? 'added' : !(p in b) ? 'deleted' : 'modified',
    }))
  }
  if (path) items = items.filter(item => item.path === path)
  const staged = items.filter(item => item.staged).length
  return HttpResponse.json({ items, changed: items.length, staged, unstaged: items.length - staged })
}

type Method = 'get' | 'put' | 'post' | 'delete'
type Session = NonNullable<ReturnType<typeof sessionPermissions>>
type Params = { user: Session; request: Request; query: URLSearchParams; id: number; instanceId: number }
type Result = Response | Promise<Response>

function route(method: Method, path: string, resolve: (input: Params) => Result) {
  return domainRoute(method, `/gitops${path}`, info => {
    const user = sessionPermissions(info)
    if (!user) return fail(401, 'UNAUTHORIZED')
    if (!user.nodes.includes('workspace.read')) return forbidden()
    if (method !== 'get' && path !== '/secrets/preflight' && !user.nodes.includes('workspace.write')) return forbidden()
    const { params, request } = info
    return resolve({ user, request, query: new URL(request.url).searchParams, id: Number(params.id), instanceId: Number(params.instanceId) })
  })
}

function workspaceRoute(method: Method, suffix: string, resolve: (ws: Workspace, input: Params) => Result) {
  return route(method, `/workspaces/:id${suffix}`, input => {
    const ws = workspaces.get(input.id)
    if (!ws || ws.ownerId !== input.user.userId) return notFound()
    if (method === 'post' && ['/push', '/branches'].includes(suffix) && !input.user.nodes.includes('workspace.push')) return forbidden()
    if (method !== 'get' && ws.state === 'conflict' && !['/rebase', '/rebase/cancel', '/conflicts/resolve'].includes(suffix)) {
      return fail(409, 'MERGE_CONFLICT')
    }
    return resolve(ws, input)
  })
}

function selection(action: 'stage' | 'unstage' | 'discard') {
  return workspaceRoute('post', `/${action}`, async (ws, { request }) => {
    const { paths, confirm } = await request.json() as { paths: string[]; confirm?: boolean }
    if (!paths?.length || (action === 'discard' && confirm !== true)) return invalid()
    const selected = drafts(ws).filter(row => paths.includes(row.path))
    if (selected.length !== paths.length) return notFound()
    for (const row of selected) {
      if (action === 'discard') {
        if (!row.baseExists) files.remove(row.id)
        else row.content = row.baseContent
      }
      row.staged = action === 'stage' && changed(row)
      row.revision++
    }
    touch(ws)
    return summary(ws)
  })
}

/** 模拟同一分支在另一个工作区推送后前进。发生冲突时先保留原始草稿，取消不会修改原文件。 */
function rebase(ws: Workspace) {
  if (ws.branchPending) return fail(409, 'WORKSPACE_BUSY')
  const target = snapshots.get(branches.get(ws.branch)?.head ?? '')
  const old = snapshots.get(ws.baseCommit)
  if (!target || !old) return notFound()
  if (ws.rebaseCommit && ws.rebaseCommit !== target.id) return conflict()
  if (target.id === old.id) return HttpResponse.json(ws)
  const resolutions = issues(ws)
  if (resolutions.some(row => !row.resolved)) return fail(409, 'MERGE_CONFLICT')
  const rows = drafts(ws)
  const committed = { ...target.files }
  const pending: Draft[] = []
  for (const row of rows) {
    const path = row.path, base = old.files[path], theirs = target.files[path]
    const resolved = resolutions.find(item => item.path === path)
    if (!resolved && row.content !== base && theirs !== base && row.content !== theirs) {
      conflicts.insert({ workspaceId: ws.id, path, baseContent: base ?? '', ours: row.content, theirs: theirs ?? '',
        revision: ws.revision + 1, content: '', resolved: false })
      ws.rebaseCommit = target.id
      continue
    }
    if (row.baseExists && row.baseContent !== base) committed[path] = changed(row) ? row.baseContent : resolved?.content ?? row.baseContent
    if (changed(row)) pending.push({ ...row, content: resolved?.content ?? row.content })
  }
  if (issues(ws).some(row => !row.resolved)) return HttpResponse.json(touch(ws))
  const next = ws.headCommit === ws.baseCommit ? target : newSnapshot(target.id, committed)
  loadSnapshot(ws, next)
  ws.baseCommit = target.id
  ws.baseTree = target.tree
  for (const local of pending) {
    const existing = drafts(ws).find(row => row.path === local.path)
    if (existing) Object.assign(existing, { content: local.content, staged: local.staged })
    else files.insert(local)
  }
  for (const item of resolutions) conflicts.remove(item.id)
  delete ws.rebaseCommit
  return HttpResponse.json(touch(ws))
}

function overrideRoute(method: 'put' | 'delete') {
  return route(method, '/baselines/:id/overrides/:instanceId', async ({ id, instanceId, user, request }) => {
    if (!user.nodes.includes('instance.write') || !instanceId) return forbidden()
    const baseline = baselines.get(id)
    if (!baseline || baseline.ownerId !== user.userId) return notFound()
    const { path, revision, content } = await request.json() as TextFile
    if (path !== baseline.path) return fail(400, 'INVALID_PATH')
    const old = overrides.find(item => item.baselineId === id && item.instanceId === instanceId && item.path === path)
    if (revision !== (old?.revision ?? 0)) return conflict()
    if (method === 'delete') {
      if (!old || content !== undefined) return invalid()
      overrides.remove(old.id)
      return new HttpResponse(null, { status: 204 })
    }
    if (!validText(content)) return invalidRef()
    const patch = { path, revision: revision + 1, content }
    return HttpResponse.json(old ? overrides.update(old.id, patch) : overrides.insert({ ...patch, baselineId: id, instanceId }))
  })
}

const matchingBaselines = ({ query, user }: Params) => baselines.list(row => row.ownerId === user.userId &&
  (!query.get('environment') || row.environment === query.get('environment')) && (!query.get('type') || row.type === query.get('type')))

export const handlers = [
  route('get', '/workspaces', ({ query, user }) => {
    const own = workspaces.list(row => row.ownerId === user.userId && (!query.get('state') || row.state === query.get('state'))).reverse()
    const page = Number(query.get('page') ?? 1), size = Number(query.get('pageSize') ?? 50)
    return HttpResponse.json({ items: own.slice((page - 1) * size, page * size), total: own.length })
  }),
  route('post', '/workspaces', async ({ user, request }) => {
    const { sourceId, branch } = await request.json() as Workspace
    if (sourceId !== 1 || !branch) return invalid()
    const head = snapshots.get(branches.get(branch)?.head ?? '')
    if (!head) return fail(404, 'BRANCH_NOT_FOUND')
    const now = new Date().toISOString()
    const ws = workspaces.insert({ sourceId, branch, sourceRevision: 1, ownerId: user.userId, branchPending: false,
      headCommit: head.id, headTree: head.tree, baseCommit: head.id, baseTree: head.tree, state: 'ready', revision: 1, createdAt: now, updatedAt: now })
    loadSnapshot(ws, head)
    return HttpResponse.json(ws, { status: 201 })
  }),
  workspaceRoute('get', '', ws => HttpResponse.json(ws)),
  workspaceRoute('get', '/files', (ws, { query }) => {
    const items = drafts(ws).filter(row => !query.get('path') || row.path === query.get('path')).map(row => ({ ...row, baseContent: undefined }))
    return HttpResponse.json({ items, nextCursor: null })
  }),
  workspaceRoute('put', '/files/*', async (ws, { request }) => {
    const path = decodeURIComponent(new URL(request.url).pathname.split('/files/').slice(1).join('/files/'))
    const { content, revision } = await request.json() as TextFile
    if (!validPath(path)) return fail(400, 'INVALID_PATH')
    if (!validText(content)) return invalidRef()
    const old = drafts(ws).find(row => row.path === path)
    if ((old?.revision ?? 0) !== revision) return conflict()
    const patch = { content, revision: revision + 1, staged: false }
    const file = old ? files.update(old.id, patch) : files.insert({ ...patch, path, workspaceId: ws.id, baseExists: false, baseContent: '' })
    touch(ws)
    return HttpResponse.json({ ...file, baseContent: undefined })
  }),
  workspaceRoute('get', '/diff', (ws, { query }) => summary(ws, query)),
  selection('stage'), selection('unstage'), selection('discard'),
  workspaceRoute('post', '/commits', async (ws, { request }) => {
    const { message, expectedHead } = await request.json() as { message: string; expectedHead: string }
    if (!message?.trim() || !validText(message)) return invalid()
    if (expectedHead !== ws.headCommit) return conflict()
    const rows = drafts(ws)
    if (!rows.some(row => row.staged && changed(row))) return invalid()
    for (const row of rows.filter(row => row.staged)) {
      row.baseContent = row.content; row.baseExists = true; row.staged = false; row.revision++
    }
    const next = newSnapshot(ws.headCommit, Object.fromEntries(rows.filter(row => row.baseExists).map(row => [row.path, row.baseContent])))
    ws.headCommit = next.id; ws.headTree = next.tree
    touch(ws)
    return HttpResponse.json({ workspaceId: ws.id, commit: next.id, tree: next.tree, parent: next.parent, message,
      authorId: ws.ownerId, revision: ws.revision, createdAt: next.committedAt }, { status: 201 })
  }),
  workspaceRoute('get', '/branches', (_, { query }) => {
    const page = Number(query.get('page') ?? 1)
    const names = branches.list().map(row => row.id)
    return HttpResponse.json({ branches: names.slice((page - 1) * 50, page * 50), hasMore: page * 50 < names.length })
  }),
  workspaceRoute('post', '/branches', async (ws, { request }) => {
    const { branch } = await request.json() as Workspace
    if (!branch) return invalid()
    if (protectedBranch(branch)) return deniedBranch()
    if (branches.get(branch)) return conflict()
    branches.insert({ id: branch, head: ws.headCommit })
    ws.branch = branch; ws.branchPending = false; ws.baseCommit = ws.headCommit; ws.baseTree = ws.headTree
    return HttpResponse.json(touch(ws), { status: 201 })
  }),
  workspaceRoute('post', '/checkout', async (ws, { request }) => {
    if (ws.state !== 'ready' || ws.baseCommit !== ws.headCommit || ws.branchPending) return fail(409, 'WORKSPACE_BUSY')
    const { branch, commit } = await request.json() as { branch?: string; commit?: string }
    if (!!branch === !!commit) return invalid()
    const head = snapshots.get(commit ?? branches.get(branch ?? '')?.head ?? '')
    if (!head) return notFound()
    if (branch) ws.branch = branch
    loadSnapshot(ws, head)
    return HttpResponse.json(touch(ws))
  }),
  workspaceRoute('get', '/history', (ws, { query }) => {
    let head = snapshots.get(query.get('commit') || ws.headCommit)
    const items = []
    while (head && items.length < Number(query.get('limit') ?? 30)) {
      items.push({ commit: head.id, parent: head.parent, committedAt: head.committedAt, tree: head.tree })
      head = snapshots.get(head.parent)
    }
    return HttpResponse.json({ items })
  }),
  workspaceRoute('post', '/push', async (ws, { request }) => {
    if (protectedBranch(ws.branch)) return deniedBranch()
    const { expectedHead } = await request.json() as { expectedHead: string }
    if (ws.headCommit !== expectedHead) return conflict()
    const remote = branches.get(ws.branch)
    if (ws.branchPending && !remote) branches.insert({ id: ws.branch, head: ws.headCommit })
    else if (!remote) return fail(404, 'BRANCH_NOT_FOUND')
    else if (ws.branchPending || remote.head !== ws.baseCommit) return conflict()
    else remote.head = ws.headCommit
    ws.branchPending = false; ws.baseCommit = ws.headCommit; ws.baseTree = ws.headTree
    return HttpResponse.json(touch(ws))
  }),
  workspaceRoute('post', '/rebase', ws => rebase(ws)),
  workspaceRoute('get', '/conflicts', ws => HttpResponse.json({ items: issues(ws) })),
  workspaceRoute('post', '/conflicts/resolve', async (ws, { request }) => {
    const { path, content, revision } = await request.json() as TextFile
    const item = issues(ws).find(row => row.path === path)
    if (!item) return notFound()
    if (item.revision !== revision) return conflict()
    if (!validText(content)) return invalidRef()
    touch(ws)
    return HttpResponse.json(conflicts.update(item.id, { content, resolved: true, revision: ws.revision }))
  }),
  workspaceRoute('post', '/rebase/cancel', ws => {
    if (!ws.rebaseCommit) return invalid()
    for (const row of issues(ws)) conflicts.remove(row.id)
    delete ws.rebaseCommit
    return HttpResponse.json(touch(ws))
  }),
  route('get', '/baselines', input => HttpResponse.json({ items: matchingBaselines(input) })),
  route('put', '/baselines/:id', async ({ id, request, user }) => {
    const { environment, type, path, content, revision, sourceId } = await request.json() as Baseline
    if (!environment || !type || !validPath(path) || sourceId !== 1) return invalid()
    if (!validText(content)) return invalidRef()
    const old = baselines.get(id)
    if (id && (!old || old.ownerId !== user.userId)) return notFound()
    const match = baselines.find(b => b.ownerId === user.userId && b.environment === environment && b.type === type && b.path === path)
    if (old !== match || revision !== (old?.revision ?? 0)) return conflict()
    const patch = { environment, type, path, content, revision: revision + 1, ownerId: user.userId, sourceId }
    return HttpResponse.json(old ? baselines.update(id, patch) : baselines.insert(patch))
  }),
  overrideRoute('put'), overrideRoute('delete'),
  route('get', '/effective-config', input => {
    const { user, query } = input
    const instanceId = Number(query.get('instanceId'))
    if (instanceId && !user.nodes.includes('instance.read')) return forbidden()
    const items = matchingBaselines(input).filter(b => !query.get('path') || b.path === query.get('path')).map(b => {
      const override = overrides.find(o => o.baselineId === b.id && o.instanceId === instanceId)
      return { baselineId: b.id, revision: b.revision, overrideRevision: override?.revision ?? 0, type: b.type, path: b.path,
        source: override ? 'instance_override' : 'baseline', affectedInstances: instanceId ? [instanceId] : [],
        valueMasked: (override?.content ?? b.content).replace(/\$\{JM_GITOPS_VALUE_[A-Z0-9_]+\}/g, '***') }
    })
    return HttpResponse.json({ items, environment: query.get('environment'), type: query.get('type'), instanceId })
  }),
  route('post', '/secrets/preflight', async ({ user, request }) => {
    if (!user.nodes.includes('instance.read')) return forbidden()
    const { references, targetIds } = await request.json() as { references: string[]; targetIds: number[] }
    if (!targetIds?.length || !references?.length || targetIds.length > 256 || references.length > 256) return invalid()
    if (!references.every(name => /^JM_GITOPS_VALUE_[A-Z0-9_]{1,239}$/.test(name))) return invalidRef()
    return HttpResponse.json({ targetIds, references: references.map(name => ({ name, available: !name.endsWith('_MISSING') })) })
  }),
]
