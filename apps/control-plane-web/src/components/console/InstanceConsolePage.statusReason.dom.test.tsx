import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'

import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import { db } from '@jianmanager/devmock/db'
import { flushAuthDynamicImports, useAuthStore } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'
import type { MockInstance } from '@jianmanager/devmock/handlers/domains/instance'
import InstanceConsolePage from './InstanceConsolePage'

/** 
 *：实例启动失败原因可见性——控制台页失败原因横幅。
 * 展示条件只看 statusReason 非空、不看 status（Worker 心跳会把 CRASHED 冲回 STOPPED），
 * 再次启动后 CP transition 清空 reason，横幅随查询刷新消失（纯数据驱动、无本地残留态）。
 */
describe('InstanceConsolePage 失败原因横幅', () => {
  beforeEach(() => {
    loginMockUser()
  })

  it('代理服的进程核对仅位于监控的进程分区，无快照不堆叠待确认占位', async () => {
    const user = userEvent.setup()
    renderWithProviders(<InstanceConsolePage instanceId={2} />, { route: '/instances/2?tab=overview' })
    await screen.findByTestId('instance-status-bar')
    expect(screen.queryByTestId('instance-process-facts')).toBeNull()
    expect(screen.queryByRole('button', { name: '重新核对' })).toBeNull()
    await user.click(screen.getByRole('tab', { name: '监控' }))
    const section = await screen.findByTestId('monitor-section-process')
    const facts = within(section).getByTestId('instance-process-facts')
    expect(facts).toHaveTextContent('暂无进程核对记录')
    expect(facts).not.toHaveTextContent('待确认')
    expect(facts).not.toHaveTextContent('最近核对')
    await user.click(within(facts).getByRole('button', { name: '重新核对' }))
    expect(await within(facts).findByText(/节点未返回进程托管详情/)).toBeVisible()
    await user.click(screen.getByTestId('monitor-subtab-health'))
    expect(screen.queryByTestId('instance-process-facts')).toBeNull()
  })

  it('无操作权限时可以查看托管详情，但不能核对', async () => {
    await flushAuthDynamicImports()
    usePermissionsStore.setState({ loaded: true, isPlatformAdmin: false, roleKey: 'member', nodes: new Set(['instance.read']) })
    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1?tab=monitor&section=server' })
    const section = await screen.findByTestId('monitor-section-server')
    expect(within(section).getByRole('button', { name: '重新核对' })).toBeDisabled()
  })

  it('没有监控分区的实例可在设置概览核对进程', async () => {
    db<MockInstance>('instances').update(2, { type: 'generic', role: 'unknown' })
    renderWithProviders(<InstanceConsolePage instanceId={2} />, { route: '/instances/2?tab=settings&section=overview' })
    const settings = await screen.findByTestId('instance-settings-page')
    expect(screen.queryByRole('tab', { name: '监控' })).toBeNull()
    expect(within(settings).getByTestId('instance-process-facts')).toBeVisible()
  })

  it('单独显示熔断现场与当前进程，业务退出后允许人工启动', async () => {
    const user = userEvent.setup()
    const reason = '持续崩溃已熔断：10m0s 内崩溃 5 次（阈值 5），已停止自动重启等待人工确认'
    db<MockInstance>('instances').update(3, {
      nodeId: 1, processType: 'daemon', status: 'CRASHED', statusReason: reason, crashCount: 0,
      lifecycle: {
        business: 'exited', wrapper: 'running', connected: true, autoRestart: false,
        checkedAtMs: 1712345000000, confirmedAtMs: 1712344000000, circuitReason: reason,
      },
    })
    renderWithProviders(<InstanceConsolePage instanceId={3} />, { route: '/instances/3?tab=overview&keep=1' })
    const bar = await screen.findByTestId('instance-status-bar')
    expect(screen.queryByTestId('instance-process-facts')).toBeNull()
    await user.click(within(bar).getByRole('button', { name: '自动重启已熔断' }))
    const section = await screen.findByTestId('monitor-section-server')
    expect(new URLSearchParams(window.location.search).get('keep')).toBe('1')
    const facts = within(section).getByTestId('instance-process-facts')
    expect(facts).toHaveTextContent('业务进程已退出')
    expect(facts).toHaveTextContent('托管进程存活')
    expect(facts).toHaveTextContent('托管连接已连接')
    expect(facts).toHaveTextContent('自动重启熔断暂停')
    expect(facts).toHaveTextContent('最近核对')
    expect(facts).toHaveTextContent('最近确认')
    expect(facts).toHaveTextContent('10m0s 内崩溃 5 次（阈值 5）')
    expect(facts).toHaveTextContent('历史字段 crash_count 为 0')
    expect(facts).toHaveTextContent('窗口到期不会解除熔断')
    expect(screen.queryByText('上次启动失败')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: '启动' })).toBeEnabled()
    expect(screen.queryByTestId('instance-operate-restart')).not.toBeInTheDocument()
  })

  it('断线后标记待确认，人工复核只推进核对时间，不重放启停', async () => {
    const user = userEvent.setup()
    const initial = {
      business: 'unknown', wrapper: 'unknown', connected: false, workerOffline: true, autoRestart: false,
      checkedAtMs: 1712345000000, confirmedAtMs: 1712344000000, pendingReason: '等待 Worker 重连',
    }
    const instances = db<MockInstance>('instances')
    instances.update(3, { status: 'STOPPING', statusReason: '停止失败', lifecycle: initial })
    renderWithProviders(<InstanceConsolePage instanceId={3} />, { route: '/instances/3?tab=monitor&section=server' })
    const facts = within(await screen.findByTestId('monitor-section-server')).getByTestId('instance-process-facts')
    expect(facts).toHaveTextContent('业务进程待确认')
    expect(facts).toHaveTextContent('Worker 失联')
    expect(screen.getByTestId('instance-lifecycle-banner')).toHaveTextContent('等待 Worker 重连')
    expect(screen.queryByRole('button', { name: '启动' })).not.toBeInTheDocument()
    await user.click(within(facts).getByRole('button', { name: '重新核对' }))
    await waitFor(() => expect(instances.get(3)?.lifecycle?.checkedAtMs).toBeGreaterThan(initial.checkedAtMs))
    expect(instances.get(3)?.lifecycle?.confirmedAtMs).toBe(initial.confirmedAtMs)
    expect(instances.get(3)?.status).toBe('STOPPING')
  })

  it('重启停止阶段的失败单列显示，不能归因于启动', async () => {
    db<MockInstance>('instances').update(3, {
      status: 'RUNNING', nodeId: 1, statusReason: '重启失败: 停止失败，业务仍在运行',
    })
    renderWithProviders(<InstanceConsolePage instanceId={3} />, { route: '/instances/3' })
    const banner = await screen.findByRole('alert')
    expect(banner).toHaveTextContent('上次操作失败')
    expect(banner).not.toHaveTextContent('上次启动失败')
  })

  it('statusReason 非空（CRASHED）时顶部显示「上次启动失败」横幅与原因全文', async () => {
    // creative-1（id=3）种子即 CRASHED + statusReason。
    renderWithProviders(<InstanceConsolePage instanceId={3} />, { route: '/instances/3' })

    const banner = await screen.findByRole('alert')
    expect(banner).toHaveTextContent('上次启动失败')
    expect(banner).toHaveTextContent('实例未绑定 JDK，启动委托失败')
  })

  it('状态被心跳冲回 STOPPED 后横幅仍在（不以 CRASHED 为前置条件）', async () => {
    db<MockInstance>('instances').update(3, { status: 'STOPPED' })
    renderWithProviders(<InstanceConsolePage instanceId={3} />, { route: '/instances/3' })

    const banner = await screen.findByRole('alert')
    expect(banner).toHaveTextContent('上次启动失败')
    expect(banner).toHaveTextContent('实例未绑定 JDK，启动委托失败')
  })

  it('搬迁中断显示导入失败，不提供没有搭建参数的重建操作', async () => {
    db<MockInstance>('instances').update(3, {
      status: 'DAMAGED', importState: 'failed', statusReason: '源目录和目标目录均已保留',
    })
    renderWithProviders(<InstanceConsolePage instanceId={3} />, { route: '/instances/3' })
    const banner = await screen.findByRole('alert')
    expect(banner).toHaveTextContent('导入未完成')
    expect(banner).not.toHaveTextContent('上次启动失败')
    expect(screen.queryByTestId('instance-operate-rebuild')).toBeNull()
  })

  it('运行中的端口检查告警不能误报成启动失败', async () => {
    db<MockInstance>('instances').update(3, { status: 'RUNNING', statusReason: 'TCP 响应检查连续失败' })
    renderWithProviders(<InstanceConsolePage instanceId={3} />, { route: '/instances/3' })
    const banner = await screen.findByRole('alert')
    expect(banner).toHaveTextContent('运行提醒')
    expect(banner).toHaveTextContent('TCP 响应检查连续失败')
    expect(banner).not.toHaveTextContent('上次启动失败')
  })

  it('启动中的阶段说明不显示为上次启动失败', async () => {
    db<MockInstance>('instances').update(3, { status: 'STARTING', statusReason: '正在等待上一代实例退出' })
    renderWithProviders(<InstanceConsolePage instanceId={3} />, { route: '/instances/3' })
    const banner = await screen.findByTestId('instance-lifecycle-banner')
    expect(banner).toHaveAttribute('role', 'status')
    expect(banner).toHaveTextContent('正在等待上一代实例退出')
    expect(banner).not.toHaveTextContent('上次启动失败')
  })

  it('结果待确认单独显示为进行中状态，不能宣称失败', async () => {
    db<MockInstance>('instances').update(3, { status: 'STARTING', statusReason: '操作结果待确认，状态查询/心跳收敛: 连接断开' })
    renderWithProviders(<InstanceConsolePage instanceId={3} />, { route: '/instances/3' })
    const banner = await screen.findByTestId('instance-lifecycle-banner')
    expect(banner).toHaveAttribute('role', 'status')
    expect(banner).toHaveTextContent('操作结果待确认')
    expect(banner).not.toHaveTextContent('上次启动失败')
  })

  it('再次点启动后 reason 被清空，横幅随查询刷新消失', async () => {
    // 启停现在要二次确认（与列表页同口径）。DangerConfirm 的角色门禁读 authStore.role，
    // 而 mock token 解不出 role（为 null 时一律拒），所以这里显式给平台管理员角色。
    useAuthStore.setState({ role: 10 })
    const user = userEvent.setup()
    renderWithProviders(<InstanceConsolePage instanceId={3} />, { route: '/instances/3' })
    await screen.findByRole('alert')

    await user.click(screen.getByRole('button', { name: '启动' }))
    const dialog = await screen.findByRole('dialog')
    await user.click(within(dialog).getByRole('button', { name: '启动' }))

    // 只断言「上次启动失败」横幅消失。不能用 queryByRole('alert')——
    // 确认弹窗自身（以及其它提示）也带 role=alert，会把结果误判成未消失。
    await waitFor(() => expect(screen.queryByText('上次启动失败')).not.toBeInTheDocument())
  })

  describe.each([{ layout: '宽屏', narrow: false }, { layout: '窄屏', narrow: true }])('$layout 操作栏', ({ narrow }) => {
    beforeEach(() => {
      const original = window.matchMedia.bind(window)
      vi.spyOn(window, 'matchMedia').mockImplementation((query) => {
        const media = original(query)
        return query === '(max-width: 767px)' ? { ...media, matches: narrow } : media
      })
    })
    afterEach(() => { vi.restoreAllMocks() })

    it.each(['STOPPED', 'CRASHED'] as const)('%s 只保留可恢复入口，不渲染无意义的运行操作', async (status) => {
      db<MockInstance>('instances').update(3, {
        status,
        statusReason: status === 'CRASHED' ? '实例已崩溃且未开启自动重启' : '',
      })
      renderWithProviders(<InstanceConsolePage instanceId={3} />, { route: '/instances/3' })

      expect(await screen.findByRole('button', { name: '启动' })).toBeEnabled()
      expect(screen.queryByTestId('instance-operate-restart')).not.toBeInTheDocument()
      expect(screen.queryByTestId('instance-operate-stop')).not.toBeInTheDocument()
      expect(screen.queryByTestId('instance-operate-kill')).not.toBeInTheDocument()
      expect(screen.queryByRole('button', { name: '更多操作' })).not.toBeInTheDocument()
    })

    it('运行状态待核对时操作菜单禁止重启，仍可停止或强杀', async () => {
      db<MockInstance>('instances').update(3, {
        nodeId: 1, status: 'RUNNING', statusReason: '',
        lifecycle: {
          business: 'unknown', wrapper: 'unknown', connected: false, workerOffline: true,
          checkedAtMs: 1712345000000, confirmedAtMs: 1712344000000, autoRestart: false,
        },
      })
      const user = userEvent.setup()
      renderWithProviders(<InstanceConsolePage instanceId={3} />, { route: '/instances/3' })
      const bar = await screen.findByTestId('instance-status-bar')
      expect(within(bar).getByText('待确认')).toBeInTheDocument()
      expect(screen.queryByRole('button', { name: '重新核对' })).toBeNull()
      expect(within(bar).getByRole('button', { name: '查看进程状态' })).toBeEnabled()
      await user.click(within(bar).getByTestId('instance-operate-menu'))
      const menu = within(await screen.findByRole('menu'))
      expect(menu.queryByRole('menuitem', { name: '重启' })).toBeNull()
      expect(menu.getByRole('menuitem', { name: '停止' })).not.toHaveAttribute('aria-disabled', 'true')
      expect(menu.getByRole('menuitem', { name: '强杀' })).not.toHaveAttribute('aria-disabled', 'true')
    })

    it('停止中只保留强制终止，不再允许重复停止或重启', async () => {
      db<MockInstance>('instances').update(3, { status: 'STOPPING', statusReason: '' })
      const user = userEvent.setup()
      renderWithProviders(<InstanceConsolePage instanceId={3} />, { route: '/instances/3' })

      await user.click(await screen.findByTestId('instance-operate-menu'))
      const menu = within(await screen.findByRole('menu'))
      expect(menu.getByRole('menuitem', { name: '强杀' })).not.toHaveAttribute('aria-disabled', 'true')
      expect(menu.queryByRole('menuitem', { name: '重启' })).not.toBeInTheDocument()
      expect(menu.queryByRole('menuitem', { name: '停止' })).not.toBeInTheDocument()
      expect(screen.queryByTestId('instance-operate-restart')).not.toBeInTheDocument()
      expect(screen.queryByTestId('instance-operate-stop')).not.toBeInTheDocument()
      expect(screen.queryByRole('button', { name: '重启' })).not.toBeInTheDocument()
    })
  })
})
