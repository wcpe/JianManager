import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import Workspace from '@/components/console/Workspace'
import { gitHubSourceHandlers } from '@/components/devtools/gitHubSourceMock'
import { usePermissionsStore } from '@/stores/permissions'
import { flushAuthDynamicImports, useAuthStore } from '@/stores/auth'
import { loginMockUserAs } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import { ROLE_PLATFORM_ADMIN } from '@/lib/shared/roles'
import api from '@/api/client'

vi.mock('@/api/sidebarFreeLayout', () => ({
  useSidebarFreeLayout: () => ({ data: { version: 1, root: [] } }),
  useSaveSidebarFreeLayout: () => ({ mutateAsync: vi.fn(async (layout: unknown) => layout) }),
}))

const route = '/gitops/workspaces'
const single = `${route}/1`
const path = 'environments/test/types/lobby/空 格#1.properties'
const button = (name: string) => screen.findByRole('button', { name }, { timeout: 5000 })
const field = (name: string, value: string) => fireEvent.change(screen.getByLabelText(name), { target: { value } })
const closed = () => waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
const create = (branch = 'release/test') => api.post(route, { sourceId: 1, branch })
const tab = (name: string) => screen.findByRole('tab', { name })

function renderPage() {
  renderWithProviders(<Workspace />, { route })
  return userEvent.setup()
}

function allow(...nodes: string[]) {
  act(() => usePermissionsStore.setState({ loaded: true, isPlatformAdmin: false, roleKey: 'custom', nodes: new Set(nodes) }))
}

describe('个人 GitOps 工作区', () => {
  beforeEach(async () => {
    loginMockUserAs(ROLE_PLATFORM_ADMIN)
    await flushAuthDynamicImports()
    // 浏览器额外挂载配置源模拟接口；不得抢先匹配工作区或基线路径。
    server.use(...gitHubSourceHandlers)
  })

  it('直达先检查读取权限；撤销读取或切换操作员时移除旧会话的内容', async () => {
    const { data } = await create()
    const list = vi.fn(() => HttpResponse.json({ items: [data], total: 1 }))
    server.use(http.get(API(route), list))
    allow('workspace.write')
    renderPage()
    expect(await screen.findByText(/没有工作区访问权限/)).toBeVisible()
    expect(list).not.toHaveBeenCalled()
    allow('workspace.read')
    expect(await screen.findByText(data.headCommit)).toBeVisible()
    expect(await button('environments/test/base/server.properties')).toBeVisible()
    expect(screen.queryByRole('button', { name: /^(新建|编辑|推送|拉取并变基|提交暂存|暂存)/ })).not.toBeInTheDocument()
    expect(screen.queryByRole('tab', { name: '引用预检' })).not.toBeInTheDocument()
    server.use(http.get(API(route), () => HttpResponse.json({ items: [], total: 0 })))
    act(() => useAuthStore.setState({ claimsUserId: 2 }))
    expect(screen.queryByText(data.headCommit)).not.toBeInTheDocument()
    expect(await screen.findByText('还没有工作区')).toBeVisible()
    allow()
    expect(await screen.findByText(/没有工作区访问权限/)).toBeVisible()
  })

  it('导入回执深链可以打开首屏之外的工作区，权限拒绝时不会落回其他空间', async () => {
    const { data } = await create()
    server.use(http.get(API(route), () => HttpResponse.json({ items: [], total: 0 })))
    renderWithProviders(<Workspace />, { route: `${route}?workspaceId=${data.id}` })
    expect(await screen.findByText(data.headCommit)).toBeVisible()
    expect(screen.queryByText('还没有工作区')).not.toBeInTheDocument()
  })

  it('新建工作区和嵌套文件，更新真实差异、暂存和取消暂存，丢弃前必须确认', async () => {
    const user = renderPage()
    await user.click(await button('新建工作区'))
    expect(screen.getByRole('dialog').querySelector('[data-slot="scrollable-dialog-body"]')).toBeInTheDocument()
    field('分支名', 'release/test')
    await user.click(await button('检出工作区'))
    await user.click(await button('新建文件'))
    field('相对路径', '../bad.yml')
    field('文件内容', 'motd=example')
    expect(await button('保存草稿')).toBeDisabled()
    field('相对路径', path)
    field('文件内容', 'password=plain-text')
    expect(await button('保存草稿')).toBeDisabled()
    field('文件内容', 'motd=example')
    await user.click(await button('保存草稿'))
    await closed()
    expect(await button(path)).toBeVisible()
    await user.click(await button('暂存'))
    await user.click(await button('取消暂存'))
    expect(await button('暂存')).toBeEnabled()
    await user.click(await button('丢弃改动'))
    await user.click(await button('取消'))
    expect(await button(path)).toBeVisible()
    await user.click(await button('丢弃改动'))
    await user.click(await button('确认丢弃'))
    await waitFor(() => expect(screen.queryByRole('button', { name: path })).not.toBeInTheDocument())
    expect(await screen.findByText('没有待提交的改动')).toBeVisible()
  })

  it('提交只发送当前头和说明，切换历史前需推送，推送失败不伪造更新或回显原始错误', async () => {
    const { data } = await create()
    await api.put(`${single}/files/new.yml`, { content: 'a: 1', revision: 0 })
    await api.post(`${single}/stage`, { paths: ['new.yml'] })
    const user = renderPage()
    await user.click(await button('提交暂存'))
    field('提交说明', '调整配置')
    await user.click(await button('创建提交'))
    await closed()
    const ws = (await api.get(single)).data
    expect(ws.headCommit).not.toBe(data.headCommit)
    expect(ws.baseCommit).toBe(data.headCommit)
    const push = vi.fn()
    server.use(http.post(API(`${single}/push`), async ({ request }) => {
      push(await request.json())
      return HttpResponse.json({ error: 'BRANCH_PROTECTED', message: 'sensitive-upstream' }, { status: 409 })
    }))
    await user.click(await button('推送'))
    await user.click(await button('确认推送'))
    expect(await screen.findByText(/分支受保护/)).toBeVisible()
    expect(push).toHaveBeenCalledExactlyOnceWith({ expectedHead: ws.headCommit })
    expect(screen.queryByText(/sensitive-upstream/)).not.toBeInTheDocument()
    expect(await screen.findByText(ws.headCommit)).toBeVisible()
    await user.click(await tab('分支与历史'))
    expect((await screen.findAllByRole('button', { name: '检出提交' }))[0]).toBeDisabled()
    await user.click(await button('与父提交比较'))
    expect(await within(screen.getByRole('dialog')).findByText('a: 1')).toBeVisible()
  })

  it('远端分支创建和切换要读取真实工作区状态，受保护分支不可推送', async () => {
    await create('main')
    const user = renderPage()
    expect(await button('推送')).toBeDisabled()
    await user.click(await tab('分支与历史'))
    await user.click(await button('新建分支'))
    field('分支名', 'master')
    expect(await button('创建并切换')).toBeDisabled()
    field('分支名', 'ops/lighting')
    await user.click(await button('创建并切换'))
    await closed()
    expect((await api.get(single)).data.branch).toBe('ops/lighting')
    const name = await screen.findByText('release/staging')
    await user.click(within(name.parentElement!).getByRole('button', { name: '切换分支' }))
    await waitFor(() => expect(screen.getByRole('combobox', { name: '选择个人工作区' })).toHaveTextContent('release/staging'))
    expect((await api.get(single)).data.branch).toBe('release/staging')
  })

  it('受理任务或缺少仓库回执，不得显示变基成功；断网保留最后读取的版本', async () => {
    const { data } = await create()
    const user = renderPage()
    server.use(http.post(API(`${single}/rebase`), () => HttpResponse.json({ accepted: true, taskId: 'pending' })))
    await user.click(await button('拉取并变基'))
    expect(await screen.findByText(/无法完成此次操作/)).toBeVisible()
    expect(screen.queryByText('变基完成。')).not.toBeInTheDocument()
    server.use(http.get(API(single), () => HttpResponse.error()))
    await user.click(await button('刷新'))
    expect(await screen.findByText('上次读取的版本，刷新失败')).toBeVisible()
    expect(screen.getByText(data.headCommit)).toBeVisible()
    expect(screen.queryByRole('button', { name: '编辑文件' })).not.toBeInTheDocument()
  })

  it('版本过期保留输入和原修订，读写没有推送权限不能创建远端分支', async () => {
    await create()
    const original = (await api.get(`${single}/files`)).data.items[0]
    const writes: unknown[] = []
    server.use(http.put(API(`${single}/files/*`), async ({ request }) => {
      writes.push(await request.json())
      return HttpResponse.json({ error: 'REVISION_CONFLICT' }, { status: 409 })
    }))
    allow('workspace.read', 'workspace.write')
    const user = renderPage()
    await user.click(await button('编辑文件'))
    field('文件内容', 'motd=my-draft')
    await user.click(await button('保存草稿'))
    expect(await within(screen.getByRole('dialog')).findByText(/修订已变化/)).toBeVisible()
    expect(screen.getByLabelText('文件内容')).toHaveValue('motd=my-draft')
    expect(writes).toEqual([{ content: 'motd=my-draft', revision: original.revision }])
    await user.click(await button('取消'))
    await user.click(await tab('分支与历史'))
    expect(await screen.findByText('远端分支')).toBeVisible()
    expect(screen.queryByRole('button', { name: /^(推送|新建分支)$/ })).not.toBeInTheDocument()
  })

  it('变基冲突展示三方并按冲突修订保存，继续和撤销均走专用端点', async () => {
    const { data } = await create()
    const current = { ...data }
    const conflict = { path: 'server.properties', baseContent: 'port=1', ours: 'port=2', theirs: 'port=3', content: '', revision: 9, resolved: false }
    const calls: unknown[] = []
    server.use(
      http.get(API(single), () => HttpResponse.json(current)),
      http.post(API(`${single}/rebase`), async ({ request }) => {
        calls.push(await request.json())
        current.state = 'conflict'
        return HttpResponse.json(current)
      }),
      http.get(API(`${single}/conflicts`), () => HttpResponse.json({ items: [conflict] })),
      http.post(API(`${single}/conflicts/resolve`), async ({ request }) => {
        const body = await request.json() as { content: string }
        calls.push(body)
        Object.assign(conflict, { resolved: true, content: body.content, revision: 10 })
        return HttpResponse.json(conflict)
      }),
      http.post(API(`${single}/rebase/cancel`), async ({ request }) => {
        calls.push(await request.json())
        current.state = 'ready'
        return HttpResponse.json(current)
      }),
    )
    const user = renderPage()
    await user.click(await button('拉取并变基'))
    expect(await button('继续变基')).toBeDisabled()
    await user.click(await button('处理冲突'))
    const modal = within(screen.getByRole('dialog'))
    for (const text of [conflict.baseContent, conflict.ours, conflict.theirs]) expect(modal.getByText(text)).toBeVisible()
    field('解决内容', 'port=4')
    await user.click(await button('保存裁决'))
    await closed()
    await user.click(await button('继续变基'))
    await user.click(await button('取消变基'))
    await user.click(await button('确认取消变基'))
    await waitFor(() => expect(screen.queryByRole('button', { name: '继续变基' })).not.toBeInTheDocument())
    expect(calls).toEqual([{}, { path: conflict.path, content: 'port=4', revision: 9 }, {}, {}])
  })

  it('按环境、类型、相对路径和目标预览；增加与移除覆盖后重新继承，只展示脱敏值', async () => {
    const user = renderPage()
    await user.click(await tab('环境基线'))
    await user.click(await button('新建基线'))
    field('环境', 'staging')
    field('类型', 'lobby')
    field('相对路径', 'rules.yml')
    field('文件内容', 'password: ${JM_GITOPS_VALUE_RULE}')
    await user.click(await button('保存基线'))
    await closed()
    field('实例编号', '30')
    await user.click(await button('预览有效配置'))
    expect(await screen.findByText('password: ***')).toBeVisible()
    await user.click(await button('添加覆盖'))
    field('文件内容', 'motd: custom')
    await user.click(await button('保存覆盖'))
    await closed()
    expect(await screen.findByText('motd: custom')).toBeVisible()
    await user.click(await button('移除覆盖'))
    await user.click(await button('确认移除'))
    await closed()
    expect(await screen.findByText('password: ***')).toBeVisible()
    expect(screen.queryByText('motd: custom')).not.toBeInTheDocument()
  })

  it('只读人员可预检专用引用，不通过时清楚阻断，改动目标后清空旧结果', async () => {
    allow('workspace.read', 'instance.read')
    const user = renderPage()
    await user.click(await tab('引用预检'))
    field('目标实例编号', '30')
    field('引用名称', 'JM_GITOPS_TOKEN_TEST')
    expect(await button('检查引用')).toBeDisabled()
    field('引用名称', 'JM_GITOPS_VALUE_RULE\nJM_GITOPS_VALUE_MISSING')
    await user.click(await button('检查引用'))
    expect(await screen.findByText(/预检未通过/)).toBeVisible()
    field('目标实例编号', '31')
    expect(screen.queryByText(/预检未通过/)).not.toBeInTheDocument()
  })
})
