import { HttpResponse } from 'msw'
import { db } from '@jianmanager/devmock/db'
import { requireSession } from '@jianmanager/devmock/auth-middleware'
import { domainRoute } from '@jianmanager/devmock/inject'

type Node =
  | { type: 'instance'; instanceId: number }
  | { type: 'folder'; id: string; name: string; items: number[]; pinned: number[]; folderPinned?: boolean }

const layouts = db<{ id: number; root: Node[] }>('sidebarFreeLayouts', () => [])

/** 与控制面的布局约束保持一致。仅当整份布局通过校验后才替换当前用户的记录。 */
function readRoot(body: { version?: number; root?: Node[] } | null): Node[] | null {
  if (body?.version !== 1 || !Array.isArray(body.root) || body.root.length > 2000) return null
  const folders = new Set<string>()
  const instances = new Set<number>()
  const result: Node[] = []
  for (const node of body.root) {
    if (node?.type === 'instance') {
      result.push({ type: 'instance', instanceId: node.instanceId })
    } else if (node?.type === 'folder') {
      if (typeof node.id !== 'string' || typeof node.name !== 'string') return null
      const id = node.id.trim()
      const name = node.name.trim()
      if (!id || [...id].length > 64 || /\p{Cc}/u.test(id) || folders.has(id) || folders.size >= 500) return null
      if (!name || [...name].length > 128) return null
      const { items = [], pinned = [], folderPinned } = node
      if (!Array.isArray(items) || !Array.isArray(pinned)) return null
      if (folderPinned !== undefined && typeof folderPinned !== 'boolean') return null
      const members = new Set(items)
      if (new Set(pinned).size !== pinned.length || pinned.some((n) => !members.has(n))) return null
      folders.add(id)
      result.push({ type: 'folder', id, name, items, pinned, folderPinned })
    } else return null
    for (const n of node.type === 'instance' ? [node.instanceId] : node.items ?? []) {
      if (!Number.isSafeInteger(n) || n <= 0 || instances.has(n) || instances.size >= 5000) return null
      instances.add(n)
    }
  }
  return result
}

export const sidebarLayoutHandlers = [
  domainRoute('get', '/sidebar/free-layout', (info) => {
    const session = requireSession(info)
    if (session instanceof Response) return session
    return HttpResponse.json({ version: 1, root: layouts.get(session.userId)?.root ?? [] })
  }),

  domainRoute('put', '/sidebar/free-layout', async (info) => {
    const session = requireSession(info)
    if (session instanceof Response) return session
    const body = await info.request.json().catch(() => null)
    const root = readRoot(body as Parameters<typeof readRoot>[0])
    if (!root) return HttpResponse.json({ error: 'INVALID_REQUEST', message: '布局无效' }, { status: 400 })
    if (!layouts.update(session.userId, { root })) layouts.insert({ id: session.userId, root })
    return HttpResponse.json({ version: 1, root })
  }),
]
