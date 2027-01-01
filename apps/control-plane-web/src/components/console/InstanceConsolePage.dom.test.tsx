import { describe, it, expect, beforeEach, vi } from 'vitest'
import * as logFederationApi from '@/api/logFederation'
import { http, HttpResponse } from 'msw'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'

import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import { server } from '@jianmanager/devmock/server'
import { db } from '@jianmanager/devmock/db'
import { flushAuthDynamicImports, useAuthStore } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'
import InstanceConsolePage from './InstanceConsolePage'

/** 收集发往 /instances/:id/kill 的请求（断言强杀是否被确认框拦住）。 */
function collectKillRequests() {
  const paths: string[] = []
  const listener = ({ request }: { request: Request }) => {
    const url = new URL(request.url)
    if (url.pathname.endsWith('/kill')) paths.push(url.pathname)
  }
  server.events.on('request:start', listener)
  return { paths, stop: () => server.events.removeListener('request:start', listener) }
}

/** 服务器统一控制台 mock-api 原型。 */
describe('InstanceConsolePage', () => {
  beforeEach(() => {
    loginMockUser()
  })

  it.each([true, false])('连续切换两栏时互不覆盖，先点右栏 %s', async rightFirst => {
    renderWithProviders(<InstanceConsolePage instanceId={1} />, {
      route: '/instances/1?tab=plugins&side=overview,bot&keep=1',
    })
    const bot = await screen.findByRole('tab', { name: 'Bot' })
    const players = screen.getByRole('tab', { name: '玩家' })
    // 同一个渲染批次内提交两次导航，模拟上一栏尚未绘制就切换另一栏。
    act(() => {
      for (const tab of rightFirst ? [bot, players] : [players, bot]) tab.click()
    })
    await waitFor(() => {
      expect(bot).toHaveAttribute('aria-selected', 'true')
      expect(players).toHaveAttribute('aria-selected', 'true')
    })
    const params = new URLSearchParams(window.location.search)
    expect(params.get('tab')).toBe('players')
    expect(params.get('side')).toBe('bot,overview')
    expect(params.get('keep')).toBe('1')
  })

  it('渲染服务器状态条、固定分区和概览 KPI', async () => {
    renderWithProviders(<InstanceConsolePage instanceId={1} />)

    // 瘦身顶栏：标题只留实例名，「服务器控制台 /」前缀与副标题已删；
    // 「打开终端」按钮亦删（控制台就是一个页签，无需重复入口）。
    expect(await screen.findByRole('heading', { name: 'survival-1' })).toBeInTheDocument()
    // 「运行」状态文本与运行组标签同形（分组标签化后同屏两处），按存在性断言。
    expect(screen.getAllByText('运行').length).toBeGreaterThanOrEqual(1)
    // 能力可见页签默认全部铺开（空间足够时不显示「更多」）；分组以分隔线而非文字标签呈现。
    for (const g of ['run', 'config', 'observe', 'ops', 'system']) {
      expect(document.querySelector(`[data-tab-group="${g}"]`)).toBeInTheDocument()
    }
    expect(screen.queryByRole('button', { name: /打开终端/ })).not.toBeInTheDocument()

    for (const tab of ['概览', '控制台', '文件配置', '监控', '玩家', '设置', '插件', '业务', 'Bot', '备份定时']) {
      // WAI-ARIA tabs：页签是 tab 角色（不再是裸 button），激活态是 aria-selected。
      expect(screen.getByRole('tab', { name: tab })).toBeInTheDocument()
    }
    expect(screen.queryByRole('tab', { name: '进程' })).toBeNull()
    expect(screen.queryByRole('tab', { name: '健康检查' })).toBeNull()
    expect(screen.queryByTestId('instance-tab-more')).not.toBeInTheDocument()

    // 同一个指标在收起和展开区各有一个读数，同屏只显示一份。
    fireEvent.click(screen.getByTestId('instance-metric-toggle'))
    const compact = screen.getByTestId('instance-compact-metrics')
    expect(compact).toBeVisible()
    expect(screen.getByTestId('instance-metric-strip')).not.toBeVisible()
    for (const label of ['CPU', '内存', 'TPS', 'MSPT']) {
      expect(within(compact).getByText(label)).toBeVisible()
    }
    // 三卡合流：「最近事件 / 关注事项 / 崩溃诊断」并为一条「动态与告警」流。
    expect(screen.getByText('动态与告警')).toBeInTheDocument()
    expect(screen.queryByText('最近事件')).toBeNull()
    expect(screen.queryByText('关注事项')).toBeNull()
    expect(screen.getByText('最近日志')).toBeInTheDocument()
  })

  it('停服可核对启动摘要和展开参数，敏感启动参数不进状态栏', async () => {
    server.use(http.get('*/api/v1/instances/2', () => HttpResponse.json({
      id: 2, name: 'gateway-with-long-name', uuid: 'sample', nodeId: 1, serverPort: 25577,
      type: 'minecraft_java', role: 'proxy', status: 'STOPPED', processType: 'daemon', tags: [],
      javaMajorVersion: 17, startCommand: 'java -Xms512M -Xmx2G -Dprivate=omit-me -jar libs/gateway.jar --key hidden-value',
    })))
    renderWithProviders(<InstanceConsolePage instanceId={2} />)
    const bar = await screen.findByTestId('instance-status-bar')
    expect(bar).toHaveTextContent('gateway-with-long-name')
    expect(bar).toHaveTextContent('gateway.jar')
    expect(bar).toHaveTextContent('2G')
    expect(bar).not.toHaveTextContent('omit-me')
    fireEvent.click(within(bar).getByTestId('instance-metric-toggle'))
    const facts = within(bar).getByTestId('instance-launch-summary')
    expect(facts).toHaveTextContent('-Xms512M')
    expect(facts).toHaveTextContent('-Xmx2G')
    expect(facts).toHaveTextContent('Java 17')
    expect(bar).not.toHaveTextContent('hidden-value')
    expect(within(bar).queryByTestId('instance-metric-strip')).toBeNull()
    fireEvent.click(within(bar).getByTestId('instance-operate-start'))
    const dialog = await screen.findByRole('dialog')
    expect(dialog).toHaveTextContent('启动会占用该实例配置的 CPU/内存')
    expect(dialog).not.toHaveTextContent('结束当前进程')
  })

  it('运行时展开后展示实际 PID、端口和运行指标配置', async () => {
    server.use(http.get('*/api/v1/instances/1', () => HttpResponse.json({
      id: 1, name: 'survival-1', uuid: 'sample', nodeId: 1, serverPort: 25565,
      type: 'minecraft_java', role: 'backend', status: 'RUNNING', processType: 'daemon', pid: 9876,
      tags: [], javaMajorVersion: 17, startCommand: 'java -Xmx2G -jar server.jar',
    })))
    renderWithProviders(<InstanceConsolePage instanceId={1} />)
    const bar = await screen.findByTestId('instance-status-bar')
    const runtime = within(bar).getByTestId('instance-runtime-summary')
    expect(runtime).toHaveTextContent('9876')
    expect(runtime).toHaveTextContent(':25565')
    expect(within(bar).getByTestId('instance-metric-strip')).toHaveTextContent('CPU')
    expect(within(bar).getByTestId('instance-metric-strip')).toHaveTextContent('内存')
  })

  it('运行时的缩略指标和任务条都会显示，进度链接命中当前实例', async () => {
    server.use(http.get('*/api/v1/tasks', ({ request }) => {
      const id = new URL(request.url).searchParams.get('instanceId')
      return HttpResponse.json({ items: id === '1' ? [
        { instanceId: 1, taskId: 'record-1', kind: 'backup_create', progress: 42, state: 'running', title: '归档任务' },
      ] : [], total: 1 })
    }))
    renderWithProviders(<InstanceConsolePage instanceId={1} />)
    const bar = await screen.findByTestId('instance-status-bar')
    fireEvent.click(within(bar).getByTestId('instance-metric-toggle'))
    expect(within(bar).getByTestId('instance-compact-metrics')).toHaveTextContent('CPU')
    await waitFor(() => expect(within(bar).getByTestId('instance-task-summary')).toHaveTextContent('42%'))
    expect(within(bar).getByTestId('instance-task-summary').closest('a')).toHaveAttribute('href', '/tasks?task=record-1')
  })

  it('状态卡身份区与指标条保持紧凑响应式布局', async () => {
    renderWithProviders(<InstanceConsolePage instanceId={1} />)

    await screen.findByRole('heading', { name: 'survival-1' })
    const statusBar = screen.getByTestId('instance-status-bar')
    const actions = screen.getByTestId('instance-operate-actions')
    const metricStrip = screen.getByTestId('instance-metric-strip')

    expect(statusBar).toContainElement(actions)
    expect(statusBar).toContainElement(metricStrip)
    expect(actions).toHaveClass('shrink-0')
    expect(metricStrip).toHaveClass('grid-cols-2', 'sm:grid-cols-3', '@min-[760px]:grid-cols-[repeat(auto-fit,minmax(112px,1fr))]')
    expect(screen.getByRole('button', { name: '实例操作' })).toHaveAttribute('title', '实例操作')
  })

  it('指标曲线默认展开，收起后保留关键读数并能恢复图表', async () => {
    const user = userEvent.setup()
    renderWithProviders(<InstanceConsolePage instanceId={1} />)
    const strip = await screen.findByTestId('instance-metric-strip')
    const toggle = screen.getByRole('button', { name: '收起指标' })
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    expect(strip).toBeVisible()
    expect(strip.querySelector('[data-style="curve"] svg')).toBeInTheDocument()
    await user.click(toggle)
    expect(toggle).toHaveAccessibleName('展开指标')
    expect(strip).not.toBeVisible()
    expect(screen.getByTestId('instance-compact-metrics')).toBeVisible()
    await user.click(toggle)
    expect(strip).toBeVisible()
  })

  it('最近日志正文只出现一次，动态区保留状态和崩溃诊断。', async () => {
    server.use(http.get('*/api/v1/logs/federation', () => HttpResponse.json({
      sourceTag: 'federated',
      federatedReady: true,
      items: [{ id: 12345, level: 'info', message: 'overview startup ready', event_time_utc: new Date().toISOString() }],
      coverage: { complete: true, targets: [] },
    })))
    renderWithProviders(<InstanceConsolePage instanceId={1} />)
    expect(await screen.findAllByText('overview startup ready')).toHaveLength(1)
    expect(screen.getByText('动态与告警')).toBeInTheDocument()
    // 联邦日志和实时指标独立返回，日志到达时探针状态可能仍在加载。
    expect(await screen.findByText('运行状态正常')).toBeInTheDocument()
    expect(await screen.findByTestId('crash-diagnostics')).toBeInTheDocument()
  })

  it('最近日志复用联邦查询的有界一小时快照，未选概览时禁用，入口保留实例范围。', async () => {
    const user = userEvent.setup()
    const query = vi.spyOn(logFederationApi, 'useLogsFederation')
    try {
      renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1?tab=players' })
      await screen.findByRole('heading', { name: 'survival-1' })
      expect(query).toHaveBeenLastCalledWith(expect.objectContaining({ instanceId: 1, limit: 40 }), { enabled: false, refetchInterval: false })

      await user.click(screen.getByRole('tab', { name: '概览' }))
      expect(query).toHaveBeenLastCalledWith(expect.any(Object), { enabled: true, refetchInterval: false })
      const params = query.mock.calls.at(-1)![0]
      expect(Date.parse(String(params.to)) - Date.parse(String(params.from))).toBe(3_600_000)
      expect(Date.parse(String(params.to))).toBeLessThanOrEqual(Date.now())
      expect(screen.getByRole('link', { name: /查看日志/ })).toHaveAttribute('href', '/logs?instanceId=1')
      expect(screen.getByTestId('overview-latest-logs')).toBeInTheDocument()

      await user.click(screen.getByRole('tab', { name: '玩家' }))
      expect(query).toHaveBeenLastCalledWith(expect.any(Object), { enabled: false, refetchInterval: false })
    } finally {
      query.mockRestore()
    }
  })

  it('环境变量切换到启动参数再返回，保留新增的未保存行', async () => {
    const user = userEvent.setup()
    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1?tab=settings&section=env' })
    await user.click(await screen.findByTestId('env-add'))
    const rows = screen.getAllByTestId('env-row')
    const last = within(rows[rows.length - 1]!)
    await user.type(last.getByPlaceholderText('KEY'), 'WORKSPACE_SAMPLE')
    await user.type(last.getByPlaceholderText('value'), 'demo-text')
    expect(screen.getByTestId('env-save')).toBeEnabled()
    await user.click(screen.getByTestId('instance-settings-nav-launch'))
    expect(await screen.findByTestId('instance-settings-launch')).toBeVisible()
    await user.click(screen.getByTestId('instance-settings-nav-env'))
    const env = within(await screen.findByTestId('instance-settings-env'))
    expect(await env.findByDisplayValue('WORKSPACE_SAMPLE')).toBeVisible()
    expect(env.getByDisplayValue('demo-text')).toBeVisible()
    expect(env.getByTestId('env-unsaved-badge')).toBeVisible()
    expect(env.getByTestId('env-save')).toBeEnabled()
  })

  it('只有实例读取权限时，启动命令的原始与结构化字段均不可编辑', async () => {
    // 登录会异步拉取 /auth/me，等它结束后再设置本次用例的只读身份。
    await flushAuthDynamicImports()
    usePermissionsStore.setState({ loaded: true, isPlatformAdmin: false, roleKey: 'member', nodes: new Set(['instance.read']) })
    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1?tab=settings&section=launch' })
    const launch = within(await screen.findByTestId('launch-params-panel'))
    const fields = await launch.findByTestId('jvm-launch-fields')
    for (const field of fields.querySelectorAll('input')) expect(field).toBeDisabled()
    // Radix 下拉框响应 pointerdown，仅禁用外层 fieldset 仍会弹出选项。
    for (const select of within(fields).getAllByRole('combobox')) {
      fireEvent.pointerDown(select, { button: 0, pointerType: 'mouse', pointerId: 1 })
      expect(select).toHaveAttribute('aria-expanded', 'false')
      expect(select).toHaveAttribute('disabled')
    }
    expect(screen.queryByRole('listbox')).toBeNull()
    const user = userEvent.setup()
    await user.click(launch.getByTestId('launch-mode-toggle'))
    const raw = document.querySelector<HTMLInputElement>('#launch-cmd')!
    const original = raw.value
    expect(raw).toHaveAttribute('readonly')
    await user.type(raw, ' --changed')
    expect(raw).toHaveValue(original)
    expect(launch.getByTestId('launch-save')).toBeDisabled()
  })

  it('启动参数下拉菜单打开时失去写权限，关闭选项并禁止保存已有草稿', async () => {
    const user = userEvent.setup()
    await flushAuthDynamicImports()
    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1?tab=settings&section=launch' })
    const fields = await screen.findByTestId('jvm-launch-fields')
    const input = fields.querySelector('input')!
    await user.clear(input)
    await user.type(input, '320')
    expect(screen.getByTestId('launch-save')).toBeEnabled()
    await user.click(within(fields).getAllByRole('combobox')[0]!)
    expect(await screen.findByRole('listbox')).toBeVisible()
    act(() => usePermissionsStore.setState({ isPlatformAdmin: false, roleKey: 'member', nodes: new Set(['instance.read']) }))
    await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
    expect(screen.getByTestId('launch-save')).toBeDisabled()
    expect(input).toHaveValue('320')
    act(() => usePermissionsStore.setState({ nodes: new Set(['instance.read', 'instance.write']) }))
    expect(screen.getByTestId('launch-save')).toBeEnabled()
    expect(input).toHaveValue('320')
  })

  it.each(['tab=resource&seg=config', 'seg=config'])('旧链接 %s 打开关键配置并保留其他参数', async (query) => {
    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: `/instances/1?${query}&keep=abc` })
    expect(await screen.findByTestId('config-surface-row-props.motd')).toBeVisible()
    expect(screen.getByTestId('instance-settings-nav-config')).toHaveAttribute('aria-current', 'page')
    expect(screen.queryByTestId('config-segment')).toBeNull()
    const params = new URLSearchParams(window.location.search)
    expect(params.get('tab')).toBe('settings')
    expect(params.get('section')).toBe('config')
    expect(params.get('keep')).toBe('abc')
    expect(params.has('seg')).toBe(false)
  })

  it('独立配置页签仍打开结构化编辑器', async () => {
    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1?tab=config' })
    expect(await screen.findByTestId('config-segment')).toBeVisible()
    expect(screen.queryByTestId('config-surface-panel')).toBeNull()
    expect(window.location.search).toBe('?tab=config')
  })

  it.each(['probe', 'overview'])('非 Java 实例进入 %s 时仅显示设置概览，不读取探针信息', async (section) => {
    const requests: string[] = []
    const listener = ({ request }: { request: Request }) => {
      const path = new URL(request.url).pathname
      if (/\/(probe\/update|probe-version|probe-versions)$/.test(path)) requests.push(path)
    }
    server.events.on('request:start', listener)
    try {
      renderWithProviders(<InstanceConsolePage instanceId={30} />, {
        route: `/instances/30?tab=settings&section=${section}&keep=abc`,
      })
      expect(await screen.findByTestId('instance-settings-overview')).toBeVisible()
      expect(screen.getByTestId('instance-settings-nav-overview')).toHaveAttribute('aria-current', 'page')
      expect(screen.queryByTestId('instance-settings-nav-probe')).toBeNull()
      expect(screen.queryByTestId('instance-settings-probe')).toBeNull()
      await waitFor(() => expect(window.location.search).toBe('?tab=settings&section=overview&keep=abc'))
      expect(requests).toEqual([])
    } finally {
      server.events.removeListener('request:start', listener)
    }
  })

  it.each([
    ['settings', 'overview'],
    ['env', 'env'],
  ])('页签 %s 遇到无效分区时，地址与实际选中的设置分区一致', async (tab, expected) => {
    renderWithProviders(<InstanceConsolePage instanceId={1} />, {
      route: `/instances/1?tab=${tab}&section=not-existing&keep=abc`,
    })
    await waitFor(() => {
      const params = new URLSearchParams(window.location.search)
      expect(params.get('tab')).toBe('settings')
      expect(params.get('section')).toBe(expected)
      expect(params.get('keep')).toBe('abc')
      expect(screen.getByTestId(`instance-settings-nav-${expected}`)).toHaveAttribute('aria-current', 'page')
      expect(screen.getByTestId(`instance-settings-${expected}`)).toBeVisible()
    })
  })

  it('关键配置与环境变量归入设置页签，?tab=env 旧深链落到设置环境变量分区', async () => {
    const user = userEvent.setup()
    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1?tab=env' })

    const tabBar = await screen.findByRole('tablist', { name: '实例页签' })
    expect(within(tabBar).getByRole('tab', { name: '设置' })).toHaveAttribute('aria-selected', 'true')
    expect(within(tabBar).getByRole('tab', { name: '文件配置' })).toHaveAttribute('aria-selected', 'false')
    expect(within(tabBar).queryByRole('tab', { name: '环境变量' })).toBeNull()
    await waitFor(() => expect(window.location.search).toBe('?tab=settings&section=env'))

    const envSection = await screen.findByTestId('instance-settings-env')
    expect(await within(envSection).findByText('自定义启动环境变量')).toBeInTheDocument()
    expect(screen.queryByTestId('instance-settings-config')).toBeNull()
    expect(screen.queryByTestId('instance-settings-launch')).toBeNull()
    expect(within(tabBar).queryByRole('tab', { name: '进程' })).toBeNull()
    expect(within(tabBar).queryByRole('tab', { name: '健康检查' })).toBeNull()

    await user.click(screen.getByTestId('instance-settings-nav-launch'))
    await waitFor(() => expect(window.location.search).toBe('?tab=settings&section=launch'))
    const launchSection = await screen.findByTestId('instance-settings-launch')
    expect(await within(launchSection).findByTestId('launch-params-panel')).toBeInTheDocument()
    expect(screen.queryByTestId('instance-settings-env')).toBeNull()

    await user.click(screen.getByTestId('instance-settings-nav-config'))
    await waitFor(() => expect(window.location.search).toBe('?tab=settings&section=config'))
    const configSection = await screen.findByTestId('instance-settings-config')
    expect(await within(configSection).findByTestId('config-surface-row-props.query.port')).toBeInTheDocument()

    await user.click(screen.getByTestId('instance-settings-nav-probe'))
    await waitFor(() => expect(window.location.search).toBe('?tab=settings&section=probe'))
    expect(await screen.findByTestId('instance-settings-probe')).toBeInTheDocument()
    expect(screen.queryByTestId('instance-settings-process')).toBeNull()
    expect(screen.queryByTestId('instance-settings-health')).toBeNull()
    expect(screen.queryByTestId('instance-settings-structured-config')).toBeNull()

    // 文件配置不再承载分段：切过去后直接展示文件管理器。
    expect(screen.queryByTestId('resource-segment-trigger')).toBeNull()
    await user.click(within(tabBar).getByRole('tab', { name: '文件配置' }))
    await waitFor(() => expect(window.location.search).toBe('?tab=resource'))
    expect(await screen.findByTestId('resource-explorer')).toBeInTheDocument()
    expect(screen.queryByTestId('resource-segment-trigger')).toBeNull()
  })

  it.each([
    ['metrics', 'metrics', '指标趋势'],
    ['process', 'metrics', '指标趋势'],
    ['health', 'server', '服务端状态'],
  ] as const)(
    '旧 ?tab=%s 深链收拢为 ?tab=monitor&section=%s 并激活二级 Tab',
    async (legacyTab, section, label) => {
      renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: `/instances/1?tab=${legacyTab}` })

      const tabBar = await screen.findByRole('tablist', { name: '实例页签' })
      await waitFor(() => expect(window.location.search).toBe(`?tab=monitor&section=${section}`))
      expect(within(tabBar).getByRole('tab', { name: '监控' })).toHaveAttribute('aria-selected', 'true')
      for (const legacy of ['进程', '健康检查']) {
        expect(within(tabBar).queryByRole('tab', { name: legacy })).toBeNull()
      }
      const segment = await screen.findByTestId('monitor-tab-segment')
      expect(within(segment).getByRole('tab', { name: label })).toHaveAttribute('aria-selected', 'true')
      expect(screen.getByTestId(`monitor-section-${section}`)).toBeInTheDocument()
      for (const other of (['metrics', 'server', 'diagnostics'] as const).filter((key) => key !== section)) {
        expect(screen.queryByTestId(`monitor-section-${other}`)).toBeNull()
      }
    },
  )

  it('旧 ?tab=monitor&section=health 归一为 section=server 并激活服务端状态', async () => {
    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1?tab=monitor&section=health' })

    const segment = await screen.findByTestId('monitor-tab-segment')
    await waitFor(() => expect(window.location.search).toBe('?tab=monitor&section=server'))
    expect(within(segment).getByRole('tab', { name: '服务端状态' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByTestId('monitor-section-server')).toBeInTheDocument()
    expect(screen.queryByTestId('monitor-section-metrics')).toBeNull()
    expect(screen.queryByTestId('monitor-section-diagnostics')).toBeNull()
  })

  it('普通进程的旧 ?tab=health 保留健康分区，不错误跳到服务端状态', async () => {
    renderWithProviders(<InstanceConsolePage instanceId={30} />, { route: '/instances/30?tab=health' })

    const segment = await screen.findByTestId('monitor-tab-segment')
    await waitFor(() => expect(window.location.search).toBe('?tab=monitor&section=health'))
    expect(within(segment).getByRole('tab', { name: '健康检查' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByTestId('monitor-section-health')).toBeInTheDocument()
    expect(screen.queryByTestId('monitor-section-process')).toBeNull()
    expect(screen.queryByTestId('monitor-section-server')).toBeNull()
  })

  it('监控页二级 Tab 切换写入 section 且只显示对应面板、保留其它查询参数', async () => {
    const user = userEvent.setup()
    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1?tab=monitor&section=metrics&keep=1' })

    const segment = await screen.findByTestId('monitor-tab-segment')
    expect(within(segment).getByRole('tab', { name: '指标趋势' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByTestId('monitor-section-metrics')).toBeInTheDocument()
    expect(screen.queryByTestId('monitor-section-server')).toBeNull()
    expect(screen.queryByTestId('monitor-section-diagnostics')).toBeNull()

    await user.click(within(segment).getByRole('tab', { name: '服务端状态' }))
    await waitFor(() => {
      const params = new URLSearchParams(window.location.search)
      expect(params.get('tab')).toBe('monitor')
      expect(params.get('section')).toBe('server')
      expect(params.get('keep')).toBe('1')
    })
    expect(within(segment).getByRole('tab', { name: '服务端状态' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByTestId('monitor-section-server')).toBeInTheDocument()
    expect(screen.queryByTestId('monitor-section-metrics')).toBeNull()
    expect(screen.queryByTestId('monitor-section-diagnostics')).toBeNull()

    await user.click(within(segment).getByRole('tab', { name: '探针诊断' }))
    await waitFor(() => {
      const params = new URLSearchParams(window.location.search)
      expect(params.get('tab')).toBe('monitor')
      expect(params.get('section')).toBe('diagnostics')
      expect(params.get('keep')).toBe('1')
    })
    expect(within(segment).getByRole('tab', { name: '探针诊断' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByTestId('monitor-section-diagnostics')).toBeInTheDocument()
    expect(screen.queryByTestId('monitor-section-metrics')).toBeNull()
    expect(screen.queryByTestId('monitor-section-server')).toBeNull()
  })

  it('从监控页切换其它页签时清理 section 参数', async () => {
    const user = userEvent.setup()
    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1?tab=monitor&section=server' })

    const tabBar = await screen.findByRole('tablist', { name: '实例页签' })
    const segment = await screen.findByTestId('monitor-tab-segment')
    expect(within(segment).getByRole('tab', { name: '服务端状态' })).toHaveAttribute('aria-selected', 'true')

    await user.click(within(tabBar).getByRole('tab', { name: '概览' }))
    await waitFor(() => expect(window.location.search).toBe(''))
    expect(within(tabBar).getByRole('tab', { name: '概览' })).toHaveAttribute('aria-selected', 'true')
  })

  it('从 URL 恢复激活 Tab，切换后同步回 searchParams', async () => {
    const user = userEvent.setup()
    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1?tab=players' })

    expect(await screen.findByRole('tab', { name: '玩家' })).toHaveAttribute('aria-selected', 'true')

    await user.click(screen.getByRole('tab', { name: '概览' }))

    expect(new URLSearchParams(window.location.search).get('tab')).toBeNull()
    expect(screen.getByRole('tab', { name: '概览' })).toHaveAttribute('aria-selected', 'true')
  })

  it('生产目标不显示直接启停或强杀菜单', async () => {
    db<{ id: number; tags: string }>('instances').update(1, { tags: '["env:prod"]' })
    renderWithProviders(<InstanceConsolePage instanceId={1} />)
    await screen.findByRole('heading', { name: 'survival-1' })
    const actions = within(screen.getByTestId('instance-operate-actions'))
    expect(actions.queryByRole('button', { name: '实例操作' })).toBeNull()
    expect(actions.queryByRole('button', { name: /^(启动|停止|重启|强杀)$/ })).toBeNull()
  })

  it('强杀必须经危险操作确认框，确认后才发 kill 请求', async () => {
    // DangerConfirm scope=group 要求 role>=1（loginMockUser 的 token 解不出 role）。
    useAuthStore.setState({ role: 1, isAuthenticated: true })
    const user = userEvent.setup()
    const spy = collectKillRequests()
    try {
      renderWithProviders(<InstanceConsolePage instanceId={1} />)

      // 点「强杀」：操作收在实例操作菜单内，且不得直接发请求，必须先弹危险操作确认框。
      await user.click(await screen.findByRole('button', { name: '实例操作' }))
      await user.click(await screen.findByRole('menuitem', { name: /强杀/ }))
      const dialog = await screen.findByRole('dialog')
      expect(within(dialog).getByText('强制关停实例「survival-1」？')).toBeInTheDocument()
      expect(spy.paths).toHaveLength(0)

      // 确认后才真正调用 POST /instances/1/kill。
      await user.click(within(dialog).getByRole('button', { name: '强制终止' }))
      await waitFor(() => expect(spy.paths).toContain('/api/v1/instances/1/kill'))
    } finally {
      spy.stop()
    }
  })

  it('文件配置占据页眉与标签下的剩余高度并在面板内部滚动', async () => {
    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1?tab=resource' })

    const panel = await screen.findByTestId('instance-resource-panel')
    expect(panel).toHaveClass('flex-1', 'min-h-0', 'overflow-hidden')
    expect(panel.className).not.toContain('100dvh')
    expect(await screen.findByTestId('resource-explorer')).toHaveClass('h-full', 'min-h-0', 'overflow-hidden')
  })

  it('取消危险操作确认框不发 kill 请求', async () => {
    useAuthStore.setState({ role: 1, isAuthenticated: true })
    const user = userEvent.setup()
    const spy = collectKillRequests()
    try {
      renderWithProviders(<InstanceConsolePage instanceId={1} />)

      await user.click(await screen.findByRole('button', { name: '实例操作' }))
      await user.click(await screen.findByRole('menuitem', { name: /强杀/ }))
      const dialog = await screen.findByRole('dialog')
      await user.click(within(dialog).getByRole('button', { name: '取消' }))

      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
      expect(spy.paths).toHaveLength(0)
    } finally {
      spy.stop()
    }
  })
})
