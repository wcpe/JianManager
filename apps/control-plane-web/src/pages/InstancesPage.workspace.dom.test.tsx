import { beforeEach, describe, expect, it, vi } from 'vitest'
import * as menuActions from '@/components/views/instances/instanceContextMenuActions'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import { flushAuthDynamicImports } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'
import { useConsoleStore } from '@/stores/console'
import { INSTANCE_DND_MIME } from '@/components/console/InstanceGroupTree'
import InstancesPage from './InstancesPage'

const instances = ['east', 'west', 'south'].map((name, index) => ({
  id: index + 1, uuid: name, nodeId: 1, name, role: 'backend', processType: 'daemon',
  status: 'STOPPED', type: 'minecraft_java', serverPort: 26000 + index, tags: [],
  startCommand: 'java -Xmx2G -jar lobby.jar',
}))
const query = () => new URLSearchParams(window.location.search)
const check = (name: string) => screen.getByRole('checkbox', { name: new RegExp(name) })
const transfer = () => {
  const data = new Map<string, string>()
  return {
    setData: (key: string, value: string) => { data.set(key, value) },
    getData: (key: string) => data.get(key) ?? '',
    get types() { return [...data.keys()] },
  }
}

beforeEach(() => {
  loginMockUser()
  useConsoleStore.setState({ selectedNodeId: null })
  server.use(
    http.get(API('/nodes'), () => HttpResponse.json([{ id: 1, name: 'node-a' }])),
    http.get(API('/networks'), () => HttpResponse.json([])),
    http.get(API('/instance-groups'), () => HttpResponse.json([
      { id: 7, parentId: null, name: 'weekly', sort: 0, instanceCount: 2, memberInstanceIds: [1, 3] },
      { id: 8, parentId: null, name: 'daily', sort: 1, instanceCount: 0, memberInstanceIds: [] },
    ])),
    http.get(API('/instances/search'), () => HttpResponse.json({ items: instances, total: 3, page: 1, pageSize: 50 })),
    http.get(API('/instances/aggregate'), () => HttpResponse.json({
      total: 4, byStatus: { STOPPED: 2, RUNNING: 1, STARTING: 1 }, byNode: [], byProcessType: {}, byRole: {},
    })),
  )
})

describe('实例工作区', () => {
  it.each([
    { memoryMb: 384, expected: '384M' },
    { memoryMb: 0, expected: '—' },
  ])('列表只补取在服代理的实时读数，内存 $memoryMb MB 显示为 $expected', async ({ memoryMb, expected }) => {
    const requests: string[] = []
    const items = [
      { ...instances[0], role: 'proxy', status: 'RUNNING', pid: 3123456 },
      { ...instances[1], role: 'proxy' },
      { ...instances[2], status: 'RUNNING', pid: 3123457 },
    ]
    server.use(
      http.get(API('/instances/search'), () => HttpResponse.json({ items, total: items.length, page: 1, pageSize: 50 })),
      http.post(API('/metrics/series/batch'), () => HttpResponse.json({ series: {}, skipped: [] })),
      http.get(API('/instances/:id/metrics'), ({ params }) => {
        requests.push(String(params.id))
        return HttpResponse.json({ cpuAvailable: true, cpuPercent: 0, memoryMb })
      }),
    )
    renderWithProviders(<InstancesPage />, { route: '/instances?view=list' })
    const row = (await screen.findByRole('checkbox', { name: 'east' })).closest('tr')!
    const config = within(row).getByTestId('instance-row-runtime')
    // 等实时请求完成后再核对内存，避免误把加载中的占位符当成缺测结果。
    await waitFor(() => expect(config).toHaveTextContent('CPU 0%'))
    expect(config).toHaveTextContent('内存 ' + expected)
    expect(config).toHaveTextContent('PID 3123456')
    expect(requests).toEqual(['1'])
  })

  it('点卡片复选框可连续多选和取消，切换视图保留，切换筛选后不再操作上次选择', async () => {
    renderWithProviders(<InstancesPage />, { route: '/instances?groupBy=none' })
    await screen.findByText('west')
    fireEvent.click(check('east'))
    fireEvent.click(check('west'))
    expect(check('east')).toBeChecked()
    expect(check('west')).toBeChecked()
    fireEvent.click(check('west'))
    expect(check('west')).not.toBeChecked()
    fireEvent.click(screen.getByRole('button', { name: '列表视图' }))
    await screen.findByTestId('instances-table-virtual')
    expect(check('east')).toBeChecked()
    fireEvent.click(within(screen.getByRole('group', { name: '实例状态概览' })).getByRole('button', { name: /停止/ }))
    await waitFor(() => expect(check('east')).not.toBeChecked())
  })

  it('组合条件同步到搜索、统计和候选项，点全部只取消状态，口径严格等于 RUNNING', async () => {
    const got = new Map<string, URLSearchParams>()
    for (const endpoint of ['search', 'aggregate', 'filter-options']) {
      server.use(http.get(API('/instances/' + endpoint), async ({ request }) => {
        got.set(endpoint, new URL(request.url).searchParams)
        return undefined
      }))
    }
    renderWithProviders(<InstancesPage />, { route: '/instances?q=east&role=backend&processType=daemon&instanceGroupId=7&sort=serverPort&status=STOPPED' })
    await waitFor(() => expect(got.size).toBe(3))
    for (const params of got.values()) {
      expect(Object.fromEntries(params)).toMatchObject({ q: 'east', role: 'backend', processType: 'daemon', instanceGroupId: '7' })
    }
    expect(got.get('search')?.get('sort')).toBe('serverPort')
    expect(got.get('aggregate')?.has('status')).toBe(false)
    const summary = within(screen.getByRole('group', { name: '实例状态概览' }))
    expect(await summary.findByRole('button', { name: /^运行 1$/ })).toBeVisible()
    fireEvent.click(summary.getByRole('button', { name: /全部/ }))
    await waitFor(() => expect(query().has('status')).toBe(false))
    expect(query().get('q')).toBe('east')
    expect(query().get('instanceGroupId')).toBe('7')
  })

  it('筛选回调保留其他筛选及排序，切换维度清除过期折叠键', async () => {
    const user = userEvent.setup()
    renderWithProviders(<InstancesPage />, { route: '/instances?groupBy=status&collapsed=status:STOPPING' })
    await screen.findByText('east')
    await user.click(screen.getByRole('combobox', { name: '角色' }))
    await user.click(screen.getByRole('option', { name: /后端/ }))
    await user.click(screen.getByRole('combobox', { name: '启动方式' }))
    await user.click(screen.getByRole('option', { name: /daemon/i }))
    await user.click(screen.getByRole('button', { name: '显示' }))
    await user.click(screen.getByRole('menuitemradio', { name: '端口' }))
    await user.click(screen.getByRole('menuitemradio', { name: '组织分组' }))
    await waitFor(() => expect(query().get('groupBy')).toBe('groupTree'))
    expect(query().has('collapsed')).toBe(false)
    expect(Object.fromEntries(query())).toMatchObject({ role: 'backend', processType: 'daemon', sort: 'serverPort' })
  })

  it('不拉取实例全集，多选卡片拖入分组后以当前成员列表为准', async () => {
    const writes: unknown[] = []
    let full = 0
    server.use(
      http.get(API('/instances'), () => { full++; return HttpResponse.json([]) }),
      http.post(API('/instance-groups/8/members'), async ({ request }) => {
        writes.push(await request.json())
        return HttpResponse.json({ added: 2 })
      }),
    )
    renderWithProviders(<InstancesPage />, { route: '/instances' })
    await screen.findByText('east')
    fireEvent.click(screen.getByRole('button', { name: '管理分组' }))
    const target = (await screen.findByText('daily')).closest('[role=treeitem]')!
    fireEvent.click(check('west'))
    fireEvent.click(check('east'))
    const dataTransfer = transfer()
    const card = check('east').closest('[draggable=true]')!
    fireEvent.dragStart(card, { dataTransfer })
    expect(JSON.parse(dataTransfer.getData(INSTANCE_DND_MIME)).sort()).toEqual([1, 2])
    fireEvent.drop(target, { dataTransfer })
    await waitFor(() => expect(writes).toEqual([{ instanceIds: expect.arrayContaining([1, 2]) }]))
    expect(full).toBe(0)
    fireEvent.click(target)
    await waitFor(() => expect(query().get('instanceGroupId')).toBe('8'))
  })

  it('键盘调序跳过固定列，列设置持久化，调整顺序不改变当前筛选', async () => {
    const { container } = renderWithProviders(<InstancesPage />, { route: '/instances?view=list&role=backend' })
    await screen.findByText('east')
    const order = () => [...container.querySelectorAll('th')].map((el) => el.dataset.columnKey)
    const name = container.querySelector('[data-column-key=name]')!
    fireEvent.keyDown(name, { altKey: true, key: 'ArrowLeft' })
    expect(order().slice(0, 3)).toEqual(['select', 'name', 'region'])
    expect(JSON.parse(localStorage.getItem('jm.instances.columnOrder') ?? '[]').slice(0, 3)).toEqual(['select', 'name', 'region'])
    fireEvent.keyDown(name, { altKey: true, key: 'ArrowLeft' })
    expect(order()[0]).toBe('select')
    expect(query().get('role')).toBe('backend')
  })

  it('只读用户仍能浏览分组和切换视图，不能提交运维、创建或批量写入', async () => {
    // 登录后的 /auth/me 会异步回填权限，等默认管理员登录完成再切换只读身份。
    await flushAuthDynamicImports()
    usePermissionsStore.setState({ isPlatformAdmin: false, roleKey: 'group_viewer', loaded: true, nodes: new Set(['instance.read']) })
    renderWithProviders(<InstancesPage />, { route: '/instances' })
    await screen.findByText('east')
    expect(screen.getByRole('button', { name: '创建实例' })).toBeDisabled()
    expect(screen.getAllByRole('button', { name: '启动' })[0]).toBeDisabled()
    expect(screen.queryByRole('button', { name: '打开控制台' })).toBeNull()
    expect(screen.queryByRole('button', { name: '浏览文件' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: '管理分组' }))
    await screen.findByText('weekly')
    expect(screen.queryByRole('button', { name: '新建分组' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: '列表视图' }))
    const table = await screen.findByTestId('instances-table-virtual')
    expect(within(table).getAllByRole('button', { name: '启动' })[0]).toBeDisabled()
    fireEvent.click(check('east'))
    expect(screen.queryByTestId('instances-batch-bar')).toBeNull()
  })

  it('卡片分别按终端与文件权限显示快捷入口，点击后直达目标页签', async () => {
    await flushAuthDynamicImports()
    usePermissionsStore.setState({ isPlatformAdmin: false, roleKey: 'group_viewer', loaded: true, nodes: new Set(['instance.read', 'file.read']) })
    renderWithProviders(<InstancesPage />, { route: '/instances' })
    await screen.findByText('east')
    expect(screen.queryByRole('button', { name: '打开控制台' })).toBeNull()
    fireEvent.click(screen.getAllByRole('button', { name: '浏览文件' })[0]!)
    await waitFor(() => expect(query().get('tab')).toBe('resource'))
    expect(window.location.pathname).toBe('/instances/1')
  })

  it('单台确认期间状态变化，禁用过期操作并说明原因', async () => {
    const { queryClient } = renderWithProviders(<InstancesPage />, { route: '/instances?view=list' })
    const row = (await screen.findByText('east')).closest('tr')!
    fireEvent.click(within(row).getByRole('button', { name: '启动' }))
    const dialog = within(await screen.findByRole('dialog'))
    expect(dialog.getByRole('button', { name: '启动' })).toBeEnabled()
    queryClient.setQueriesData({ queryKey: ['instances', 'search'] }, {
      items: instances.map((inst) => inst.id === 1 ? { ...inst, status: 'STARTING' } : inst),
      total: 3, page: 1, pageSize: 50,
    })
    await waitFor(() => expect(dialog.getByRole('button', { name: '启动' })).toBeDisabled())
    expect(dialog.getByText('目标实例状态已改变，请关闭后重新选择。')).toBeVisible()
  })

  it.each(['STOPPED', 'DAMAGED'])('搬迁失败且状态为 %s 的删除确认明确保留文件，不提示停服和删除目录', async (status) => {
    const user = userEvent.setup()
    server.use(http.get(API('/instances/search'), () => HttpResponse.json({
      items: [{ ...instances[0], status, importState: 'failed' }], total: 1, page: 1, pageSize: 50,
    })))
    renderWithProviders(<InstancesPage />, { route: '/instances?view=list' })
    const row = (await screen.findByText('east')).closest('tr')!
    await user.click(within(row).getByRole('button', { name: '更多操作' }))
    await user.click(await screen.findByRole('menuitem', { name: '删除' }))
    const dialog = await screen.findByRole('dialog')
    expect(dialog).toHaveTextContent('只移除实例登记')
    expect(dialog).not.toHaveTextContent('所有数据将被删除')
    expect(dialog).not.toHaveTextContent('先停止')
  })

  it('仅打开某行菜单时才构造它的操作项', async () => {
    const build = vi.spyOn(menuActions, 'buildContextMenuActions')
    try {
      const user = userEvent.setup()
      renderWithProviders(<InstancesPage />, { route: '/instances?view=list' })
      const row = (await screen.findByText('east')).closest('tr')!
      expect(build).not.toHaveBeenCalled()
      await user.click(within(row).getByRole('button', { name: '更多操作' }))
      await screen.findByRole('menuitem', { name: '启动' })
      expect(build.mock.calls.map(([data]) => data.inst.id)).toEqual(expect.arrayContaining([1]))
      expect(build.mock.calls.every(([data]) => data.inst.id === 1)).toBe(true)
    } finally {
      build.mockRestore()
    }
  })

  it('当前页最后一项消失后退回有效页并保留条件', async () => {
    const pages: string[] = []
    server.use(http.get(API('/instances/search'), ({ request }) => {
      const page = Number(new URL(request.url).searchParams.get('page'))
      pages.push(String(page))
      return HttpResponse.json({ items: page > 1 ? [] : instances, total: 3, page, pageSize: 50 })
    }))
    renderWithProviders(<InstancesPage />, { route: '/instances?page=2&nodeId=1' })
    await screen.findByText('east')
    expect(pages).toEqual(['2', '1'])
    expect(query().get('nodeId')).toBe('1')
  })
})
