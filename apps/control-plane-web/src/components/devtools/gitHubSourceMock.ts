import { http, HttpResponse } from 'msw'
import { API } from '@jianmanager/devmock/api'
import { requirePlatformAdmin } from '@jianmanager/devmock/auth-middleware'
import { db } from '@jianmanager/devmock/db'
import { bindingValidity, repositoryValidity, type GitHubBinding, type GitHubSource } from '@/api/gitHubSource'

const path = '/gitops/source'
const sources = db<{ id: number; source: GitHubSource; manualQueued?: boolean }>('gitHubSource')
const branches = ['main', 'develop', ...Array.from({ length: 51 }, (_, i) => `release/server-${i + 1}`)]
const failure = (status: number, error: string) => HttpResponse.json({ error }, { status })

// 按读取时刻推进状态，重置模拟数据库、切换分支或停用后不会留下异步回写。
function readSource() {
  const record = sources.get(1)
  if (!record?.source.enabled) return record?.source ?? null
  const { source } = record
  const now = Date.now()
  if (source.retryAt && Date.parse(source.retryAt) > now) return source
  const elapsed = source.lastAttemptAt ? now - Date.parse(source.lastAttemptAt) : 0
  if (record.manualQueued || source.state === 'pending' || (source.state !== 'syncing' && elapsed >= source.pollSeconds * 1_000)) {
    source.trigger = record.manualQueued ? 'manual' : source.state === 'pending' ? 'binding' : 'poll'
    record.manualQueued = false
    source.state = 'syncing'
    source.retryAt = null
    source.lastErrorCode = ''
    source.lastAttemptAt = new Date(now).toISOString()
  } else if (source.state === 'syncing' && elapsed >= 750) {
    source.lastErrorCode = source.tokenEnv.endsWith('_LIMITED') ? 'GITHUB_RATE_LIMITED'
      : source.tokenEnv.endsWith('_OFFLINE') ? 'GITHUB_UNAVAILABLE'
      : source.branch === 'missing' || source.repo === 'missing' ? 'BRANCH_NOT_FOUND' : ''
    source.retryAt = source.lastErrorCode === 'GITHUB_RATE_LIMITED' ? new Date(now + 60_000).toISOString() : null
    source.state = source.lastErrorCode ? 'error' : 'ready'
    if (source.state === 'ready') {
      const id = (branches.indexOf(source.branch) + 1).toString(16)
      source.commit = id.padStart(40, 'a')
      source.tree = id.padStart(40, 'b')
      source.lastSuccessAt = new Date(now).toISOString()
    }
  }
  return source
}

/** 开发模式下提供单例绑定、并发修订、分页和同步演示，所有数据留在浏览器内存。 */
export const gitHubSourceHandlers = [
  http.get(API(path), info => requirePlatformAdmin(info) ?? HttpResponse.json(readSource())),
  http.get(API(`${path}/branches`), info => {
    const denied = requirePlatformAdmin(info)
    if (denied) return denied
    const params = new URL(info.request.url).searchParams
    const page = Number(params.get('page') ?? 1)
    const { ownerOk, repoOk, tokenOk } = repositoryValidity({
      owner: params.get('owner') ?? '', repo: params.get('repo') ?? '', tokenEnv: params.get('tokenEnv') ?? '',
    })
    if (!ownerOk || !repoOk || !tokenOk || !Number.isInteger(page) || page < 1) {
      return failure(400, 'INVALID_REQUEST')
    }
    if (params.get('tokenEnv')?.endsWith('_MISSING')) return failure(422, 'REFERENCE_UNAVAILABLE')
    if (params.get('tokenEnv')?.endsWith('_OFFLINE')) return failure(502, 'GITHUB_UNAVAILABLE')
    if (params.get('tokenEnv')?.endsWith('_LIMITED')) return failure(502, 'GITHUB_RATE_LIMITED')
    if (params.get('repo') === 'missing') return failure(502, 'BRANCH_NOT_FOUND')
    return HttpResponse.json({ branches: branches.slice((page - 1) * 50, page * 50), hasMore: page * 50 < branches.length })
  }),
  http.put(API(path), async info => {
    const denied = requirePlatformAdmin(info)
    if (denied) return denied
    const data = await info.request.arrayBuffer()
    if (data.byteLength > 16 * 1024) return failure(413, 'PAYLOAD_TOO_LARGE')
    let binding: GitHubBinding
    try {
      binding = JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(data))
    } catch {
      return failure(400, 'INVALID_REQUEST')
    }
    if (!binding || Object.keys(binding).length !== 8 || !Number.isSafeInteger(binding.revision) || binding.revision < 0 ||
        typeof binding.enabled !== 'boolean' || [binding.owner, binding.repo, binding.branch, binding.tokenEnv, binding.webhookEnv].some(value => typeof value !== 'string') ||
        !Object.values(bindingValidity(binding)).every(Boolean)) return failure(400, 'INVALID_REQUEST')
    if (binding.enabled && [binding.tokenEnv, binding.webhookEnv].some(name => name.endsWith('_MISSING'))) {
      return failure(422, 'REFERENCE_UNAVAILABLE')
    }
    const old = sources.get(1)?.source
    if (binding.revision !== (old?.revision ?? 0)) return failure(409, 'SOURCE_CHANGED')
    const same = old && old.owner.toLowerCase() === binding.owner.toLowerCase() &&
      old.repo.toLowerCase() === binding.repo.toLowerCase() && old.branch === binding.branch
    const source: GitHubSource = {
      ...binding, revision: binding.revision + 1, state: binding.enabled ? 'pending' : 'disabled',
      trigger: same ? old.trigger : '', lastAttemptAt: same ? old.lastAttemptAt : null,
      lastSuccessAt: same ? old.lastSuccessAt : null, commit: same ? old.commit : '', tree: same ? old.tree : '',
      lastErrorCode: '', retryAt: old?.tokenEnv === binding.tokenEnv ? old.retryAt : null,
    }
    if (old) sources.update(1, { source, manualQueued: false })
    else sources.insert({ id: 1, source })
    return HttpResponse.json(source)
  }),
  http.post(API(`${path}/sync`), info => {
    const denied = requirePlatformAdmin(info)
    if (denied) return denied
    const record = sources.get(1)
    if (!record) return failure(404, 'NOT_FOUND')
    if (!record.source.enabled) return failure(409, 'SOURCE_DISABLED')
    record.manualQueued = true
    readSource()
    return HttpResponse.json({ accepted: true }, { status: 202 })
  }),
]
