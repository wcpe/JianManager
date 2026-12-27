import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import Workspace from '@/components/console/Workspace'
import { usePermissionsStore } from '@/stores/permissions'
import { flushAuthDynamicImports } from '@/stores/auth'
import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'

vi.mock('@/api/sidebarFreeLayout', () => ({
  useSidebarFreeLayout: () => ({ data: { version: 1, root: [] } }),
  useSaveSidebarFreeLayout: () => ({ mutateAsync: vi.fn(async (layout: unknown) => layout) }),
}))

const route = '/gitops/source'
const binding = {
  revision: 3, owner: 'team', repo: 'game-config', branch: 'release/main', enabled: true,
  pollSeconds: 300, tokenEnv: 'JM_GITOPS_TOKEN_TEST', webhookEnv: 'JM_GITOPS_WEBHOOK_TEST',
}
const source = {
  ...binding, state: 'ready', trigger: 'webhook', commit: 'a'.repeat(40), tree: 'b'.repeat(40),
  lastAttemptAt: '2026-03-05T05:06:07Z', lastSuccessAt: '2026-03-05T05:06:08Z', lastErrorCode: '',
}
const button = (name: string) => screen.getByRole('button', { name })
const change = (name: string, value: string) => fireEvent.change(screen.getByLabelText(name), { target: { value } })

function renderSource() {
  renderWithProviders(<Workspace />, { route })
  return userEvent.setup()
}

function setSource(data: object | null) {
  server.use(http.get(API(route), () => HttpResponse.json(data)))
}

describe('GitHub 配置源管理', () => {
  beforeEach(async () => {
    loginMockUser()
    // 等待登录触发的权限拉取结束，避免覆盖用例刻意设置的权限状态。
    await flushAuthDynamicImports()
  })

  it('直达路由等待有效权限，非管理员不读配置或渲染操作入口', async () => {
    const read = vi.fn(() => HttpResponse.json(source))
    server.use(http.get(API(route), read))
    usePermissionsStore.setState({ loaded: false, isPlatformAdmin: false })
    renderSource()
    expect(screen.queryByText(/仅平台管理员/)).not.toBeInTheDocument()
    act(() => usePermissionsStore.setState({ loaded: true }))
    expect(await screen.findByText(/仅平台管理员/)).toBeVisible()
    expect(read).not.toHaveBeenCalled()
    expect(screen.queryByRole('button', { name: /绑定|同步/ })).not.toBeInTheDocument()
    act(() => usePermissionsStore.setState({ isPlatformAdmin: true }))
    expect(await screen.findByText(source.commit)).toBeVisible()
    act(() => usePermissionsStore.setState({ isPlatformAdmin: false }))
    expect(screen.queryByText(source.commit)).not.toBeInTheDocument()
  })

  it('未绑定时用自适应对话框录入，在查询和保存前拦截无效输入，按页选择完整分支名', async () => {
    setSource(null)
    const pages: URLSearchParams[] = []
    let saved: unknown
    server.use(
      http.get(API(`${route}/branches`), ({ request }) => {
        const params = new URL(request.url).searchParams
        pages.push(params)
        const first = params.get('page') === '1'
        return HttpResponse.json({ branches: first ? ['main'] : ['release/test'], hasMore: first })
      }),
      http.put(API(route), async ({ request }) => {
        saved = await request.json()
        const updated = { ...source, branch: 'release/test', revision: 1 }
        setSource(updated)
        return HttpResponse.json(updated)
      }),
    )
    const user = renderSource()
    await user.click(await screen.findByRole('button', { name: '绑定仓库' }))
    const modal = screen.getByRole('dialog')
    expect(modal.querySelector('[data-slot="scrollable-dialog-body"]')).toBeInTheDocument()
    change('仓库所有者', 'team')
    change('仓库名', 'https://example.invalid')
    change('发布分支', 'release/manual')
    expect(button('查询分支')).toBeDisabled()
    change('仓库名', 'game-config')
    change('令牌环境变量名', 'invalid')
    expect(button('查询分支')).toBeDisabled()
    expect(button('保存')).toBeDisabled()
    change('令牌环境变量名', binding.tokenEnv)
    change('签名密钥环境变量名', 'JM_GITOPS_TOKEN_WRONG')
    expect(button('保存')).toBeDisabled()
    change('签名密钥环境变量名', '')
    for (const invalid of ['29', '45.5', '3601', '']) {
      change('轮询间隔（秒）', invalid)
      expect(button('保存')).toBeDisabled()
    }
    change('轮询间隔（秒）', '30')
    expect(pages).toHaveLength(0)
    expect(button('保存')).toBeEnabled()
    await user.click(button('查询分支'))
    expect(await within(modal).findByRole('button', { name: 'main' })).toBeVisible()
    expect(button('上一页')).toBeDisabled()
    await user.click(button('下一页'))
    await user.click(await within(modal).findByRole('button', { name: 'release/test' }))
    expect(screen.getByLabelText('发布分支')).toHaveValue('release/test')
    expect(pages.map(p => Object.fromEntries(p))).toEqual(['1', '2'].map(page => ({
      owner: binding.owner, repo: binding.repo, tokenEnv: binding.tokenEnv, page,
    })))
    await user.click(button('保存'))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(saved).toEqual({ ...binding, branch: 'release/test', revision: 0, webhookEnv: '', pollSeconds: 30 })
    expect(await screen.findByText('release/test')).toBeVisible()
  })

  it('修改仓库后丢弃旧查询结果，分支查询失败仍可手填，切换后不保留旧版本', async () => {
    setSource(source)
    server.use(
      http.get(API(`${route}/branches`), () => HttpResponse.json({ branches: ['legacy'], hasMore: false }), { once: true }),
      http.get(API(`${route}/branches`), () => HttpResponse.json({ error: 'GITHUB_RATE_LIMITED' }, { status: 502 })),
      http.put(API(route), async ({ request }) => {
        const sent = await request.json()
        expect(sent).toEqual({ ...binding, repo: 'new-config', branch: 'release/beta', tokenEnv: '' })
        const next = {
          ...source, ...sent, revision: 4, state: 'pending', trigger: '', commit: '', tree: '',
          lastAttemptAt: null, lastSuccessAt: null,
        }
        setSource(next)
        return HttpResponse.json(next)
      }),
    )
    const user = renderSource()
    await user.click(await screen.findByRole('button', { name: '修改绑定' }))
    await user.click(button('查询分支'))
    expect(await screen.findByRole('button', { name: 'legacy' })).toBeVisible()
    change('仓库名', 'new-config')
    expect(screen.queryByText('legacy')).not.toBeInTheDocument()
    change('令牌环境变量名', '')
    await user.click(button('查询分支'))
    expect(await screen.findByText(/请求频率/)).toBeVisible()
    change('发布分支', 'release/beta')
    await user.click(button('保存'))
    expect(await screen.findByText('等待同步')).toBeVisible()
    expect(screen.queryByText(source.commit)).not.toBeInTheDocument()
    expect(screen.getByText('从未同步成功')).toBeVisible()
  })

  it('同步受理后读取后端状态，停用、启用只发送最新八个绑定字段', async () => {
    let current = source
    const writes: unknown[] = []
    server.use(
      http.get(API(route), () => HttpResponse.json(current)),
      http.post(API(`${route}/sync`), () => {
        current = { ...source, state: 'syncing', trigger: 'manual' }
        return HttpResponse.json({ accepted: true }, { status: 202 })
      }),
      http.put(API(route), async ({ request }) => {
        writes.push(await request.json())
        const enabled = !current.enabled
        current = { ...current, enabled, revision: current.revision + 1, state: enabled ? 'pending' : 'disabled' }
        return HttpResponse.json(current)
      }),
    )
    const user = renderSource()
    expect(await screen.findByText('同步成功')).toBeVisible()
    expect(screen.getByText('GitHub 推送')).toBeVisible()
    expect(screen.getByText(source.tree)).toBeVisible()
    for (const date of [source.lastAttemptAt, source.lastSuccessAt]) {
      expect(document.querySelector(`time[datetime="${date}"]`)).toBeVisible()
    }
    await user.click(button('立即同步'))
    expect(await screen.findByText('同步中')).toBeVisible()
    expect(screen.getByText('手动同步')).toBeVisible()
    await user.click(button('停用'))
    expect(await screen.findByText('已停用')).toBeVisible()
    expect(button('立即同步')).toBeDisabled()
    await user.click(button('启用'))
    expect(await screen.findByText('等待同步')).toBeVisible()
    expect(writes).toEqual([{ ...binding, enabled: false }, { ...binding, revision: 4 }])
  })

  it('修订冲突保留草稿并禁止覆盖，重新加载后采用服务端新修订', async () => {
    setSource(source)
    server.use(http.put(API(route), () => {
      setSource({ ...source, revision: 5, branch: 'other/main' })
      return HttpResponse.json({ error: 'SOURCE_CHANGED', message: 'private-data' }, { status: 409 })
    }))
    const user = renderSource()
    await user.click(await screen.findByRole('button', { name: '修改绑定' }))
    change('发布分支', 'draft/main')
    await user.click(button('保存'))
    expect(await screen.findByText(/绑定已变更/)).toBeVisible()
    expect(screen.getByLabelText('发布分支')).toHaveValue('draft/main')
    expect(button('保存')).toBeDisabled()
    expect(screen.queryByText(/private-data/)).not.toBeInTheDocument()
    await user.click(button('重新加载'))
    expect(await screen.findByDisplayValue('other/main')).toBeVisible()
    expect(button('保存')).toBeEnabled()
  })

  it.each([
    ['GITHUB_UNAVAILABLE', /无法连接 GitHub/], ['GITHUB_TIMEOUT', /超时/],
    ['GITHUB_AUTH', /授权失败/], ['GITHUB_RATE_LIMITED', /请求频率/],
    ['BRANCH_NOT_FOUND', /找不到发布分支/], ['REFERENCE_UNAVAILABLE', /环境变量不可用/],
    ['GITHUB_INVALID_RESPONSE', /响应无效/], ['private-data', /无法完成/],
  ] as const)('同步失败时明确为上次成功版本并显示固定摘要 %s', async (code, summary) => {
    setSource({ ...source, state: 'error', lastErrorCode: code, trigger: 'poll' })
    renderSource()
    expect(await screen.findByText('同步失败')).toBeVisible()
    expect(screen.getByText(summary)).toBeVisible()
    expect(screen.getByText('上次成功版本')).toBeVisible()
    expect(screen.getByText(source.commit)).toBeVisible()
    expect(screen.getByText('自动轮询')).toBeVisible()
    expect(screen.queryByText(/最新|private-data/)).not.toBeInTheDocument()
  })

  it('服务端拒绝访问时隐藏旧数据和操作，仅展示安全原因', async () => {
    setSource(source)
    const user = renderSource()
    expect(await screen.findByText(source.commit)).toBeVisible()
    server.use(http.get(API(route), () => HttpResponse.json({ message: 'private-data' }, { status: 403 })))
    await user.click(button('刷新'))
    expect(await screen.findByText(/仅平台管理员/)).toBeVisible()
    expect(screen.queryByText(source.commit)).not.toBeInTheDocument()
    expect(screen.queryByText(/private-data/)).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '立即同步' })).not.toBeInTheDocument()
  })
})
