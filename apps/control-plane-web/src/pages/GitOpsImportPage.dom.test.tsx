import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { db } from '@jianmanager/devmock/db'
import type { User } from '@jianmanager/devmock/handlers/domains/auth'
import type { UserRoleBinding } from '@jianmanager/devmock/handlers/domains/rbac'
import api from '@/api/client'
import { ROLE_GROUP_OPERATOR, ROLE_PLATFORM_ADMIN } from '@/lib/shared/roles'
import Workspace from '@/components/console/Workspace'
import { usePermissionsStore } from '@/stores/permissions'
import { flushAuthDynamicImports } from '@/stores/auth'
import { loginMockUser, loginMockUserAs } from '@/test/auth'
import { renderWithProviders } from '@/test/render'

const route = '/gitops/imports'
const commit = 'a'.repeat(40)
const hash = '1'.repeat(64)
const now = '2026-03-05T05:06:07Z'
const collectionId = 'b83d8867-e675-4a62-a800-283aaea15bda'
const hashes = { gitHash: hash, legacyHash: '2'.repeat(64), instanceHash: '3'.repeat(64), targetHash: '4'.repeat(64) }
const entry = {
  id: 51, targetPath: 'server.properties', repoPath: 'environments/live/instances/7/server.properties',
  instanceId: 7, targetKind: 'instance_override', state: 'preview', selected: false, sizeBytes: 8,
  sourceKind: 'flat_git', sourceHash: hash, gitHash: hash, safety: { readOnlySource: true, contentOmitted: true },
}
const preview = {
  id: 15, sourceType: 'flat_git', sourceId: 1, sourceRevision: commit, sourceCommit: commit, sourceTree: 'b'.repeat(40),
  bindingRevision: 4, environment: 'live', revision: 5, state: 'preview', createdAt: now, hashAlgorithm: 'sha256', entries: [entry],
}
const conflict = { id: 18, batchId: 15, entryId: 51, path: entry.targetPath, state: 'open', revision: 9, ...hashes }
const first = { ...entry, ...hashes, sourceKind: '', sourceHash: '', state: 'open', conflictId: 18 }
const second = { ...entry, id: 52, targetPath: 'config/extra.yml', repoPath: 'environments/live/instances/7/config/extra.yml' }
const safety = { readOnly: true, noWriteRPC: true, contentOmitted: true }
const allowlist = { instanceId: 7, revision: 13, paths: ['server.properties', 'config/'], rules: ['仅采集配置文本'], safety }
const drift = {
  id: 3, instanceId: 7, environment: 'live', path: 'config/paper.yml', state: 'unknown', reason: 'offline', safety,
  expectedHash: hash, actualHash: hash, sourceType: 'flat_git', sourceRevision: commit, updatedAt: now, sampledAt: now,
}
const button = (name: string) => screen.getByRole('button', { name })
const change = (name: string, value: string) => fireEvent.change(screen.getByLabelText(name), { target: { value } })
const fail = (error: string, status: number) => HttpResponse.json({ error, message: 'PRIVATE_SERVER_DETAIL' }, { status })
function renderPage(at = route) {
  renderWithProviders(<Workspace />, { route: at })
  return userEvent.setup()
}
async function startPreview() {
  const user = renderPage()
  await user.click(await screen.findByRole('button', { name: '新建预览' }))
  expect(screen.getByRole('dialog').querySelector('[data-slot="scrollable-dialog-body"]')).toBeInTheDocument()
  return user
}
function grant(...permissions: string[]) {
  act(() => usePermissionsStore.setState({ loaded: true, isPlatformAdmin: false, nodes: new Set(permissions) }))
}

describe('GitOps 导入与漂移', () => {
  beforeEach(async () => {
    loginMockUser()
    await flushAuthDynamicImports()
  })

  it('直达等待权限，仅读工作区不能采集、读漂移、裁决或确认', async () => {
    const get = vi.fn(() => HttpResponse.json({ ...preview, entries: [{ ...entry, instanceId: undefined }] }))
    server.use(http.get(API(`${route}/15`), get))
    usePermissionsStore.setState({ loaded: false, isPlatformAdmin: false })
    const user = renderPage(`${route}?batchId=15`)
    grant('instance.read', 'workspace.write')
    // 首次经工作区懒加载页面，冷编译也应有足够时间挂载权限守卫。
    expect(await screen.findByText(/无权访问/, {}, { timeout: 5_000 })).toBeVisible()
    expect(get).not.toHaveBeenCalled()
    grant('workspace.read')
    expect(await screen.findByText(entry.repoPath)).toBeVisible()
    expect(screen.queryByRole('tab', { name: '配置漂移' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '确认写入个人草稿' })).not.toBeInTheDocument()
    await user.click(button('新建预览'))
    expect(screen.queryByLabelText('实例编号')).not.toBeInTheDocument()
    expect(screen.queryByLabelText('旧平台层版本')).not.toBeInTheDocument()
    grant()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(screen.queryByText(entry.repoPath)).not.toBeInTheDocument()
  })

  it('平铺 Git 合并旧层与只读采集：展示四源，不默认裁决；即使跳过冲突也须先裁决，再以新批次修订仅确认所选项', async () => {
    const writes: unknown[] = []
    const reads: string[] = []
    let resolved = false
    const initial = { ...preview, collectionId, entries: [first, second] }
    server.use(
      http.get(API('/gitops/collection-allowlists/7'), () => HttpResponse.json(allowlist)),
      http.post(API('/gitops/collections'), async ({ request }) => {
        writes.push(await request.json())
        return HttpResponse.json({ collectionId, state: 'finished' }, { status: 201 })
      }),
      http.get(API(`/gitops/collections/${collectionId}`), () => HttpResponse.json({
        id: collectionId, allowlistRevision: 13, state: 'finished', startedAt: now, finishedAt: now, safety,
        snapshots: [{ instanceId: 7, path: 'server.properties', status: 'checked', source: 'worker', sampledAt: now, sha256: hashes.instanceHash, sizeBytes: 6 }],
      })),
      http.post(API(`${route}/preview`), async ({ request }) => {
        writes.push(await request.json())
        return HttpResponse.json(initial)
      }),
      http.get(API('/gitops/conflicts'), ({ request }) => {
        reads.push(new URL(request.url).search)
        return HttpResponse.json({ items: [resolved ? { ...conflict, state: 'resolved', decision: 'target', revision: 10 } : conflict], total: 1 })
      }),
      http.post(API('/gitops/conflicts/18/resolve'), async ({ request }) => {
        writes.push(await request.json())
        resolved = true
        return HttpResponse.json({ ...conflict, state: 'resolved', decision: 'target', revision: 10 })
      }),
      http.get(API(`${route}/15`), () => {
        reads.push(resolved ? 'refreshed' : 'first')
        return HttpResponse.json(resolved ? { ...initial, revision: 23, state: 'draft', entries: [{ ...first, state: 'resolved' }, second] } : initial)
      }),
      http.post(API(`${route}/15/confirm`), async ({ request }) => {
        writes.push(await request.json())
        return HttpResponse.json({ ...initial, revision: 24, state: 'confirmed', workspaceId: 42,
          entries: [{ ...first, state: 'resolved' }, { ...second, state: 'confirmed', selected: true }] })
      }),
    )
    const user = await startPreview()
    change('提交 SHA', 'abc')
    expect(button('生成预览')).toBeDisabled()
    change('提交 SHA', commit)
    change('环境', 'live')
    change('附加旧层版本编号', '2,3')
    change('实例编号', '7')
    await user.click(screen.getByLabelText('附加实例采集'))
    expect(await screen.findByText('仅采集配置文本')).toBeVisible()
    expect(screen.getByText('config/')).toBeVisible()
    expect(button('生成预览')).toBeDisabled()
    await user.click(button('只读采集'))
    expect(await screen.findByText(collectionId)).toBeVisible()
    await user.click(button('生成预览'))
    expect(await screen.findByText(first.repoPath)).toBeVisible()
    expect(window.location.search).toBe('?batchId=15')
    const select = await screen.findByRole('checkbox', { name: '选择 config/extra.yml' })
    expect(select).not.toBeChecked()
    await user.click(select)
    expect(button('确认写入个人草稿')).toBeDisabled()
    await user.click(button('裁决 server.properties'))
    const dialog = within(screen.getByRole('dialog'))
    for (const value of Object.values(hashes)) expect(dialog.getByText(value)).toBeVisible()
    for (const label of ['平铺 Git', '旧平台层版本', '实例采集', '保留仓库目标', '手工合并']) {
      expect(dialog.getByRole('radio', { name: label })).not.toBeChecked()
    }
    expect(button('保存裁决')).toBeDisabled()
    await user.click(dialog.getByRole('radio', { name: '保留仓库目标' }))
    await user.click(button('保存裁决'))
    await waitFor(() => expect(button('确认写入个人草稿')).toBeEnabled())
    expect(reads).toContain('refreshed')
    expect(reads).toContain('?batchId=15')
    expect(screen.getByRole('checkbox', { name: '选择 config/extra.yml' })).toBeChecked()
    await user.click(button('确认写入个人草稿'))
    expect(await screen.findByRole('link', { name: '打开个人工作区' })).toHaveAttribute('href', '/gitops/workspaces?workspaceId=42')
    expect(writes).toEqual([
      { instanceIds: [7], allowlistRevision: 13 },
      { sourceType: 'flat_git', sourceId: 1, revision: commit, environment: 'live', legacyVersionIds: [2, 3], instanceId: 7, collectionId },
      { revision: 9, decision: 'target' },
      { revision: 23, entries: [{ entryId: 52, selected: true }] },
    ])
  })

  it('旧平台采用文件编号与层版本主键，手工裁决保留原始换行，刷新失败不能按旧修订提交', async () => {
    const writes: unknown[] = []
    let failed = false
    const batch = { ...preview, sourceType: 'legacy', sourceId: 27, sourceRevision: '33', entries: [first] }
    server.use(
      http.post(API(`${route}/preview`), async ({ request }) => {
        writes.push(await request.json())
        return HttpResponse.json(batch)
      }),
      http.get(API(`${route}/15`), () => failed ? fail('INTERNAL_ERROR', 500) : HttpResponse.json(batch)),
      http.get(API('/gitops/conflicts'), () => HttpResponse.json({ items: [{ ...conflict, gitHash: undefined }], total: 1 })),
      http.post(API('/gitops/conflicts/18/resolve'), async ({ request }) => {
        writes.push(await request.json())
        failed = true
        return HttpResponse.json({ ...conflict, state: 'resolved', decision: 'manual', revision: 10 })
      }),
    )
    const user = await startPreview()
    await user.click(screen.getByLabelText('旧平台层版本'))
    change('配置文件编号', '27')
    change('层版本编号', '33')
    change('配置类型', 'paper')
    change('附加旧层版本编号', '33,55')
    expect(button('生成预览')).toBeDisabled()
    change('附加旧层版本编号', '55')
    await user.click(button('生成预览'))
    await user.click(await screen.findByRole('checkbox', { name: '选择 server.properties' }))
    await user.click(await screen.findByRole('button', { name: '裁决 server.properties' }))
    expect(screen.getByRole('radio', { name: '平铺 Git' })).toBeDisabled()
    await user.click(screen.getByRole('radio', { name: '手工合并' }))
    expect(button('保存裁决')).toBeDisabled()
    change('合并内容', 'port=1234\n')
    await user.click(button('保存裁决'))
    expect(await screen.findByRole('alert')).not.toHaveTextContent('PRIVATE_SERVER_DETAIL')
    expect(screen.queryByRole('button', { name: '确认写入个人草稿' })).not.toBeInTheDocument()
    expect(writes).toEqual([
      { sourceType: 'legacy', sourceId: 27, revision: '33', legacyVersionIds: [55], type: 'paper' },
      { revision: 9, decision: 'manual', content: 'port=1234\n' },
    ])
  })

  it('采集结果含未知快照时禁止附加；切换实例不能沿用上一实例的允许清单或快照', async () => {
    server.use(
      http.get(API('/gitops/collection-allowlists/7'), () => HttpResponse.json(allowlist)),
      http.get(API('/gitops/collection-allowlists/8'), () => fail('FORBIDDEN', 403)),
      http.post(API('/gitops/collections'), () => HttpResponse.json({ collectionId, state: 'finished' }, { status: 201 })),
      http.get(API(`/gitops/collections/${collectionId}`), () => HttpResponse.json({
        id: collectionId, state: 'finished', allowlistRevision: 13, safety,
        snapshots: [{ instanceId: 7, path: '', status: 'unknown', errorCode: 'WORKER_UNAVAILABLE', source: 'worker', sampledAt: now }],
      })),
    )
    const user = await startPreview()
    change('提交 SHA', commit)
    change('实例编号', '7')
    await user.click(screen.getByLabelText('附加实例采集'))
    await user.click(await screen.findByRole('button', { name: '只读采集' }))
    expect(await screen.findByText(/节点离线/)).toBeVisible()
    expect(button('生成预览')).toBeDisabled()
    change('实例编号', '8')
    expect(await screen.findByText(/无权访问/)).toBeVisible()
    expect(screen.queryByText('config/')).not.toBeInTheDocument()
    expect(button('生成预览')).toBeDisabled()
    expect(screen.queryByText(/PRIVATE_SERVER_DETAIL/)).not.toBeInTheDocument()
  })

  it('撤回实例读取权限后，立即清除当前批次详情并复验授权', async () => {
    server.use(http.get(API(`${route}/15`), () => HttpResponse.json({ ...preview, instanceId: 7 }), { once: true }),
      http.get(API(`${route}/15`), () => fail('FORBIDDEN', 403)))
    renderPage(`${route}?batchId=15`)
    expect(await screen.findByText(entry.repoPath)).toBeVisible()
    grant('workspace.read', 'workspace.write')
    expect(screen.queryByText(entry.repoPath)).not.toBeInTheDocument()
    expect(await screen.findByText(/无权访问/)).toBeVisible()
    expect(screen.queryByRole('button', { name: '确认写入个人草稿' })).not.toBeInTheDocument()
  })

  it('管理员读取当前提交后可直接预览；无效工作区编号不生成跳转', async () => {
    const writes: unknown[] = []
    server.use(
      http.get(API('/gitops/source'), () => HttpResponse.json({ enabled: true, commit })),
      http.post(API(`${route}/preview`), async ({ request }) => {
        writes.push(await request.json())
        return HttpResponse.json({ ...preview, state: 'confirmed', workspaceId: -1, entries: [{ ...entry, selected: true }] })
      }),
    )
    const user = await startPreview()
    await user.click(button('使用当前提交'))
    await waitFor(() => expect(screen.getByLabelText('提交 SHA')).toHaveValue(commit))
    await user.click(button('生成预览'))
    expect(await screen.findByText(/已将 1 项写入个人草稿/)).toBeVisible()
    expect(screen.queryByRole('link', { name: '打开个人工作区' })).not.toBeInTheDocument()
    expect(writes).toEqual([{ sourceType: 'flat_git', revision: commit, sourceId: 1 }])
  })

  it('确认时来源过期，阻止重复确认并提示重新预览', async () => {
    server.use(
      http.get(API(`${route}/15`), () => HttpResponse.json(preview)),
      http.post(API(`${route}/15/confirm`), () => fail('SOURCE_CHANGED', 409)),
    )
    const user = renderPage(`${route}?batchId=15`)
    await user.click(await screen.findByRole('checkbox', { name: '选择 server.properties' }))
    await user.click(button('确认写入个人草稿'))
    expect(await screen.findByText(/重新生成预览/)).toBeVisible()
    expect(button('确认写入个人草稿')).toBeDisabled()
    expect(screen.queryByRole('link', { name: '打开个人工作区' })).not.toBeInTheDocument()
    expect(screen.queryByText(/PRIVATE_SERVER_DETAIL/)).not.toBeInTheDocument()
  })

  it('组运维用模拟接口导入后打开指定工作区，暂存并提交所选配置，历史保留导入来源且未推送', async () => {
    // 使用真实角色模板和两域的默认处理器，不能给交接接口单独打桩。
    db<User>('users').update(1, { role: ROLE_GROUP_OPERATOR })
    db<UserRoleBinding>('rbac_bindings').update(1, { roleId: ROLE_GROUP_OPERATOR })
    await usePermissionsStore.getState().loadFromAuthMe()
    const user = await startPreview()
    const parent = 'c'.repeat(40)
    expect(screen.queryByRole('button', { name: '使用当前提交' })).not.toBeInTheDocument()
    change('提交 SHA', parent)
    change('环境', 'live')
    change('实例编号', '7')
    await user.click(button('生成预览'))
    await user.click(await screen.findByRole('checkbox', { name: '选择 server.properties' }))
    await waitFor(() => expect(button('裁决 server.properties')).toBeEnabled())
    await user.click(button('裁决 server.properties'))
    await user.click(screen.getByRole('radio', { name: '平铺 Git' }))
    await user.click(button('保存裁决'))
    await waitFor(() => expect(button('确认写入个人草稿')).toBeEnabled())
    await user.click(button('确认写入个人草稿'))
    const open = await screen.findByRole('link', { name: '打开个人工作区' })
    await user.click(open)
    expect(await screen.findByRole('button', { name: entry.repoPath }, { timeout: 5000 })).toBeVisible()
    expect(window.location.pathname + window.location.search).toBe('/gitops/workspaces?workspaceId=1')
    expect(screen.queryByRole('button', { name: 'environments/live/instances/7/config/paper.yml' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '推送' })).not.toBeInTheDocument()
    expect(await screen.findByText('待首次推送')).toBeVisible()
    await user.click(await screen.findByRole('button', { name: '暂存' }))
    await waitFor(() => expect(button('提交暂存')).toBeEnabled())
    await user.click(button('提交暂存'))
    change('提交说明', '导入实例配置')
    await user.click(button('创建提交'))
    expect(await screen.findByText(/已创建提交/)).toHaveTextContent(`父提交 ${parent}`)
    expect(await screen.findByText('没有待提交的改动')).toBeVisible()
    const { data: ws } = await api.get('/gitops/workspaces/1')
    expect(ws).toMatchObject({ ownerId: 1, branch: 'import/1', branchPending: true, baseCommit: parent, state: 'ready' })
    expect(ws.headCommit).not.toBe(parent)
    const { data: history } = await api.get('/gitops/workspaces/1/history')
    expect(history.items).toMatchObject([{ commit: ws.headCommit, parent }, { commit: parent }])
    const { data: diff } = await api.get('/gitops/workspaces/1/diff', { params: { base: parent, target: ws.headCommit } })
    expect(diff.items).toMatchObject([{ path: entry.repoPath, before: 'view-distance=10\n', after: 'view-distance=8\n' }])
  }, 20_000)

  it('受管基准差异需明确确认，提交时绑定用户审阅的旧版本', async () => {
    loginMockUserAs(ROLE_PLATFORM_ADMIN)
    await flushAuthDynamicImports()
    const writes: unknown[] = []
    const previousCommit = 'c'.repeat(40)
    const previousHash = 'd'.repeat(64)
    const repoPath = 'environments/test/instances/sample/files/server.properties'
    const old = {
      id: 8, instanceId: 7, path: entry.targetPath, environment: 'test', repoPath, batchId: 9, entryId: 11,
      sourceId: 1, bindingRevision: 4, sourceCommit: previousCommit, sourceTree: 'e'.repeat(40),
      expectedHash: previousHash, createdBy: 1, createdAt: now,
    }
    server.use(
      http.get(API(`${route}/15`), () => HttpResponse.json({
        ...preview, sourceType: 'instance_git', instanceId: 7, environment: 'test', state: 'confirmed', workspaceId: 42,
        entries: [{ ...entry, repoPath, state: 'confirmed', selected: true, sourceKind: 'instance_git' }],
      })),
      http.get(API('/gitops/managed-files/7'), () => HttpResponse.json({ items: [old] })),
      http.post(API('/gitops/managed-files/7/adopt'), async ({ request }) => {
        writes.push(await request.json())
        return HttpResponse.json({ ...old, expectedHash: hash, sourceCommit: commit })
      }),
    )
    const user = renderPage(`${route}?batchId=15`)
    await user.click(await screen.findByRole('tab', { name: '受管文件' }))
    change('实例编号', '7')
    await user.click(await screen.findByRole('button', { name: '更新受管基准' }))
    const dialog = await screen.findByRole('dialog')
    expect(dialog).toHaveTextContent(previousHash.slice(0, 12))
    expect(dialog).toHaveTextContent(hash.slice(0, 12))
    expect(writes).toEqual([])
    await user.click(button('确认更新基准'))
    await waitFor(() => expect(writes).toEqual([{
      batchId: 15, entryId: 51, sourceCommit: commit, previousId: 8, previousEntryId: 11, previousCommit, previousHash,
    }]))
  })

  it('受管文件只展示已确认条目，不自动接管；接管需要显式确认', async () => {
    loginMockUserAs(ROLE_PLATFORM_ADMIN)
    await flushAuthDynamicImports()
    const writes: unknown[] = []
    const managed = {
      id: 8, instanceId: 7, path: 'server.properties', environment: 'live', repoPath: entry.repoPath,
      batchId: 15, entryId: 51, sourceId: 1, bindingRevision: 4, sourceCommit: commit, sourceTree: 'b'.repeat(40),
      expectedHash: hash, createdBy: 1, createdAt: now,
    }
    let current: typeof managed | null = managed
    db('gitOpsManagedFiles').insert(managed)
    server.use(
      http.get(API(`${route}/15`), () => HttpResponse.json({ ...preview, state: 'confirmed', workspaceId: 42, entries: [{ ...entry, state: 'confirmed', selected: true }] })),
      http.get(API('/gitops/managed-files/7'), () => HttpResponse.json({ items: current ? [current] : [] })),
      http.post(API('/gitops/managed-files/7/adopt'), async ({ request }) => {
        writes.push(await request.json())
        current = managed
        return HttpResponse.json(managed)
      }),
      http.post(API('/gitops/managed-files/7/release'), async ({ request }) => {
        writes.push(await request.json())
        current = null
        return HttpResponse.json({ id: managed.id, instanceId: 7 })
      }),
    )
    const user = renderPage(`${route}?batchId=15`)
    await user.click(await screen.findByRole('tab', { name: '受管文件' }))
    change('实例编号', '7')
    expect(await screen.findByText('已确认条目')).toBeVisible()
    expect(screen.getAllByText('server.properties').length).toBeGreaterThan(0)
    expect(writes).toEqual([])
    await user.click(button('接管文件'))
    expect(await screen.findByRole('dialog')).toBeVisible()
    expect(writes).toEqual([])
    await user.click(button('确认接管'))
    await waitFor(() => expect(writes).toEqual([{ batchId: 15, entryId: 51, sourceCommit: commit }]))
  })

  it('漂移游标不透明、筛选重置页；采样失败回读，不把旧摘要相等或离线当成一致', async () => {
    const pages: Record<string, string>[] = []
    const sampleBody: string[] = []
    let offline = false
    server.use(
      http.get(API('/gitops/drift'), ({ request }) => {
        const params = new URL(request.url).searchParams
        pages.push(Object.fromEntries(params))
        if (params.has('cursor')) return HttpResponse.json({ items: [{ ...drift, path: 'other.yml', state: 'mismatch', actualHash: hashes.targetHash, reason: 'hash_mismatch' }], nextCursor: null })
        const checked = { ...drift, state: 'checked', reason: 'matched' }
        return HttpResponse.json({ items: [!offline && params.has('instanceId') ? checked : drift], nextCursor: 'next+1/=' })
      }),
      http.post(API('/gitops/drift/7/sample'), async ({ request }) => {
        sampleBody.push(await request.text())
        offline = true
        return fail('WORKER_UNAVAILABLE', 502)
      }),
    )
    const user = renderPage()
    await user.click(await screen.findByRole('tab', { name: '配置漂移' }))
    expect(await screen.findByText('config/paper.yml')).toBeVisible()
    expect(screen.getByText('未知', { selector: 'span' })).toBeVisible()
    expect(screen.queryByText('一致', { selector: 'span' })).not.toBeInTheDocument()
    expect(button('上一页')).toBeDisabled()
    await user.click(button('下一页'))
    expect(await screen.findByText('other.yml')).toBeVisible()
    expect(button('下一页')).toBeDisabled()
    change('实例编号', '7')
    change('环境', 'live')
    await user.click(button('筛选'))
    expect(await screen.findByText('一致', { selector: 'span' })).toBeVisible()
    await user.click(button('采样实例 #7'))
    expect(await screen.findByRole('alert')).toHaveTextContent(/节点离线/)
    await waitFor(() => expect(pages).toEqual([{}, { cursor: 'next+1/=' }, { instanceId: '7', environment: 'live' }, { instanceId: '7', environment: 'live' }]))
    expect(sampleBody).toEqual([''])
    expect(screen.getByText('未知', { selector: 'span' })).toBeVisible()
    expect(screen.queryByText('一致', { selector: 'span' })).not.toBeInTheDocument()
  })
})

describe('插件配置继承', () => {
  beforeEach(async () => {
    loginMockUser()
    await flushAuthDynamicImports()
  })
  const plugin = { mode: 'fields', serverType: 'arena', origins: { '/ui/slots': 'instance', '/limit': 'environment', '/enabled': 'global' }, changed: ['/limit'], remove: ['/ui/slots'] }
  const path = 'plugins/Example/config.yml'
  const row = { ...entry, sourceKind: 'plugin_git', repoPath: 'plugin-config/Example/config.yml', targetPath: path, targetKind: 'plugin_config', plugin }
  const batch = { ...preview, sourceType: 'plugin_git', instanceId: 7, environment: 'alpha', entries: [row] }

  it('按实例预览插件来源，明确选择后才进入确认', async () => {
    const writes: unknown[] = []
    server.use(
      http.get(API('/instances'), () => HttpResponse.json([{ id: 7, name: 'Lake', tags: ['environment:alpha', 'namespace:alpha'] },
        { id: 8, name: 'Unbound', tags: ['environment:alpha'] }])),
      http.post(API('/gitops/plugins/impact'), async ({ request }) => {
        writes.push(await request.json())
        return HttpResponse.json({ environment: 'alpha', revision: commit, items: [
          { instanceId: 7, name: 'Lake', serverType: 'arena', changed: 1, entries: { [path]: plugin } },
        ] })
      }),
      http.post(API('/gitops/imports/preview'), async ({ request }) => {
        writes.push(await request.json())
        return HttpResponse.json(batch)
      }),
      http.get(API('/gitops/imports/15'), () => HttpResponse.json(batch)),
    )
    const user = renderPage()
    await user.click(await screen.findByRole('tab', { name: '插件配置' }))
    change('插件配置提交', commit)
    await user.click(await screen.findByRole('checkbox', { name: /Lake/ }))
    expect(screen.queryByText('Unbound')).not.toBeInTheDocument()
    await user.click(button('查看影响'))
    await user.click(await screen.findByRole('button', { name: /审查导入/ }))
    expect(await screen.findByText(path)).toBeVisible()
    await user.click(screen.getByText('字段来源'))
    expect(await screen.findByText('/ui/slots')).toBeVisible()
    expect(screen.getByText('显式删除')).toBeVisible()
    expect(writes).toEqual([{ environment: 'alpha', revision: commit, instanceIds: [7] },
      { sourceType: 'plugin_git', sourceId: 1, environment: 'alpha', revision: commit, instanceId: 7 }])
    expect(button('确认插件范围')).toBeDisabled()
    await user.click(button('选择全部'))
    expect(button('确认插件范围')).toBeEnabled()
  })

  it('只能用已确认条目的编号创建插件清单，单独提交审批', async () => {
    loginMockUserAs(ROLE_PLATFORM_ADMIN)
    await flushAuthDynamicImports()
    const writes: unknown[] = []
    const confirmed = { ...batch, state: 'confirmed', workspaceId: 42, entries: [{ ...row, selected: true, state: 'confirmed' }] }
    const adopted = { id: 23, path, entryId: row.id, batchId: batch.id, instanceId: 7, expectedHash: hash, sourceCommit: commit }
    let ready = false
    server.use(
      http.get(API('/gitops/imports/15'), () => HttpResponse.json(confirmed)),
      http.get(API('/gitops/managed-files/7'), () => HttpResponse.json({ items: ready ? [adopted] : [] })),
      http.post(API('/gitops/managed-files/7/adopt-plugins'), async ({ request }) => {
        writes.push(await request.json()); ready = true
        return HttpResponse.json({ items: [adopted] })
      }),
      http.post(API('/gitops/manifests'), async ({ request }) => {
        writes.push(await request.json())
        return HttpResponse.json({ id: 88, sourceCommit: commit, environment: 'alpha', digest: hash })
      }),
      http.post(API('/gitops/manifests/88/verify'), () => HttpResponse.json({ manifestId: 88, state: 'verified', reasons: [] })),
      http.post(API('/gitops/deliveries'), async ({ request }) => {
        writes.push(await request.json())
        return HttpResponse.json({ id: 95, state: 'awaiting_approval' })
      }),
    )
    const user = renderPage(route + '?batchId=15')
    await user.click(await screen.findByRole('button', { name: '接管所选配置' }))
    await user.click(await screen.findByRole('button', { name: '确认接管插件配置' }))
    const verify = await screen.findByRole('button', { name: '生成并验证清单' })
    await waitFor(() => expect(verify).toBeEnabled())
    await user.click(verify)
    const submit = await screen.findByRole('button', { name: '提交发布审批' })
    expect(writes).toEqual([{ batchId: 15, entryIds: [51], sourceCommit: commit },
      { configScope: 'plugins', pluginEntryIds: [51], sourceCommit: commit, expectedRevision: 4, environment: 'alpha', targetIds: [7] }])
    await user.click(submit)
    expect(await screen.findByRole('link', { name: /查看交付/ })).toHaveAttribute('href', '/gitops/deliveries/95')
    expect(writes[2]).toEqual(expect.objectContaining({ manifestId: '88', targetIds: [7], mode: 'approval' }))
  })
})
