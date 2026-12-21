import { http, HttpResponse } from 'msw'
import { API } from '@jianmanager/devmock/api'
import { db } from '@jianmanager/devmock/db'
import type { GitOpsWorkspace, GitOpsWorkspaceFile } from '@/api/gitOpsWorkspace'

const workspaces = db<GitOpsWorkspace>('gitOpsWorkspaces')
const files = db<GitOpsWorkspaceFile>('gitOpsWorkspaceFiles')
const denied = () => HttpResponse.json({ error: 'FORBIDDEN' }, { status: 403 })
const workspace = (id: number) => workspaces.get(id)

export const gitOpsWorkspaceHandlers = [
  http.get(API('/gitops/workspaces'), () => HttpResponse.json({ items: workspaces.list(), total: workspaces.list().length })),
  http.post(API('/gitops/workspaces'), async info => {
    const body = await info.request.json() as { sourceId: number; branch: string }
    if (!body.sourceId || !body.branch) return HttpResponse.json({ error: 'INVALID_REQUEST' }, { status: 400 })
    const id = Math.max(0, ...workspaces.list().map(item => item.id)) + 1
    const now = new Date().toISOString()
    const item: GitOpsWorkspace = { id, sourceId: body.sourceId, ownerId: 1, branch: body.branch, headCommit: 'a'.repeat(40), state: 'ready', revision: 1, rootPath: `gitops-workspaces/1/${id}`, createdAt: now, updatedAt: now }
    workspaces.insert(item)
    return HttpResponse.json(item, { status: 201 })
  }),
  http.get(API('/gitops/workspaces/:id'), ({ params }) => workspace(Number(params.id)) ? HttpResponse.json(workspace(Number(params.id))) : HttpResponse.json({ error: 'NOT_FOUND' }, { status: 404 })),
  http.get(API('/gitops/workspaces/:id/files'), ({ params }) => HttpResponse.json({ items: files.list().filter(item => item.workspaceId === Number(params.id)), nextCursor: null })),
  http.put(API('/gitops/workspaces/:id/files/*path'), async info => {
    const id = Number(info.params.id)
    if (!workspace(id)) return HttpResponse.json({ error: 'NOT_FOUND' }, { status: 404 })
    const body = await info.request.json() as { content: string; revision: number }
    const path = String(info.params.path || '').replace(/^\//, '')
    const old = files.list().find(item => item.workspaceId === id && item.path === path)
    if (old && old.revision !== body.revision) return HttpResponse.json({ error: 'REVISION_CONFLICT' }, { status: 409 })
    const file: GitOpsWorkspaceFile = old ? { ...old, content: body.content, revision: old.revision + 1 } : { id: files.list().length + 1, workspaceId: id, path, content: body.content, revision: 1, staged: false }
    if (old) files.update(old.id, file); else files.insert(file)
    return HttpResponse.json(file)
  }),
  http.post(API('/gitops/workspaces/:id/push'), () => denied()),
]
