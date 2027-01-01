import { releasePreviewHandlers } from './gitOpsReleaseMock'
import { http, HttpResponse } from 'msw'
import { API } from '@jianmanager/devmock/api'
import { requirePlatformAdmin } from '@jianmanager/devmock/auth-middleware'
import { db } from '@jianmanager/devmock/db'
import type { GitHubBinding, GitHubSource } from '@/api/gitHubSource'

const path = '/gitops/source'
const sources = db<{ id: number; source: GitHubSource }>('gitHubSource')
const branches = ['main', 'develop', ...Array.from({ length: 51 }, (_, i) => `release/server-${i + 1}`)]
const failure = (status: number, error: string) => HttpResponse.json({ error }, { status })

// 按读取时刻推进状态，重置模拟数据库、切换分支或停用后不会留下异步回写。
function readSource() {
  const source = sources.get(1)?.source
  if (!source?.enabled) return source ?? null
  const now = new Date().toISOString()
  const elapsed = source.lastAttemptAt ? Date.now() - Date.parse(source.lastAttemptAt) : 0
  if (source.state === 'pending' || elapsed >= source.pollSeconds * 1_000) {
    source.trigger = source.state === 'pending' ? 'binding' : 'poll'
    source.state = 'syncing'
    source.lastAttemptAt = now
  } else if (source.state === 'syncing' && elapsed >= 750) {
    source.lastErrorCode = source.tokenEnv.endsWith('_OFFLINE') ? 'GITHUB_UNAVAILABLE'
      : source.branch === 'missing' ? 'BRANCH_NOT_FOUND' : ''
    source.state = source.lastErrorCode ? 'error' : 'ready'
    if (source.state === 'ready') {
      const id = (branches.indexOf(source.branch) + 1).toString(16)
      source.commit = id.padStart(40, 'a')
      source.tree = id.padStart(40, 'b')
      source.lastSuccessAt = now
    }
  }
  return source
}

/** 开发模式下提供单例绑定、并发修订、分页和同步演示，所有数据留在浏览器内存。 */
export const gitHubSourceHandlers = [
  ...releasePreviewHandlers,
  http.get(API(path), info => requirePlatformAdmin(info) ?? HttpResponse.json(readSource())),
  http.get(API(`${path}/branches`), info => {
    const denied = requirePlatformAdmin(info)
    if (denied) return denied
    const params = new URL(info.request.url).searchParams
    const page = Number(params.get('page'))
    if (!params.get('owner') || !params.get('repo') || !Number.isInteger(page) || page < 1) {
      return failure(400, 'INVALID_REQUEST')
    }
    if (params.get('tokenEnv')?.endsWith('_MISSING')) return failure(422, 'REFERENCE_UNAVAILABLE')
    if (params.get('tokenEnv')?.endsWith('_OFFLINE')) return failure(502, 'GITHUB_UNAVAILABLE')
    return HttpResponse.json({ branches: branches.slice((page - 1) * 50, page * 50), hasMore: page * 50 < branches.length })
  }),
  http.put(API(path), async info => {
    const denied = requirePlatformAdmin(info)
    if (denied) return denied
    const binding = await info.request.json() as GitHubBinding
    const old = sources.get(1)?.source
    if (binding.revision !== (old?.revision ?? 0)) return failure(409, 'SOURCE_CHANGED')
    if (binding.enabled && [binding.tokenEnv, binding.webhookEnv].some(name => name.endsWith('_MISSING'))) {
      return failure(422, 'REFERENCE_UNAVAILABLE')
    }
    const same = old && old.owner === binding.owner && old.repo === binding.repo && old.branch === binding.branch
    const source: GitHubSource = {
      ...binding, revision: binding.revision + 1, state: binding.enabled ? 'pending' : 'disabled',
      trigger: same ? old.trigger : '', lastAttemptAt: same ? old.lastAttemptAt : null,
      lastSuccessAt: same ? old.lastSuccessAt : null, commit: same ? old.commit : '', tree: same ? old.tree : '',
      lastErrorCode: '',
    }
    if (old) sources.update(1, { source })
    else sources.insert({ id: 1, source })
    return HttpResponse.json(source)
  }),
  http.post(API(`${path}/sync`), info => {
    const denied = requirePlatformAdmin(info)
    if (denied) return denied
    const source = sources.get(1)?.source
    if (!source) return failure(404, 'NOT_FOUND')
    if (!source.enabled) return failure(409, 'SOURCE_DISABLED')
    source.state = 'syncing'
    source.trigger = 'manual'
    source.lastAttemptAt = new Date().toISOString()
    return HttpResponse.json({ accepted: true }, { status: 202 })
  }),
]
