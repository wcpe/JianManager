import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { loginMockUserAs } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import { usePermissionsStore } from '@/stores/permissions'
import { flushAuthDynamicImports } from '@/stores/auth'
import BackupsPage from './BackupsPage'

const policyPath = API('/instances/:id/world-backups/policy')
const runsPath = API('/instances/:id/world-backups/runs')
const policy = {
  revision: 4, enabled: true, storageId: 1, worldDirs: ['moon', 'mine'], pluginDirs: ['plugins/Map/tiles'],
  passwordEnv: 'JM_WORLD_BACKUP_ARCHIVE', intervalMinutes: 60, keepLast: 7,
  nextRunAt: '2026-06-01T12:00:00Z', lastSuccessAt: '2026-06-01T11:00:00Z',
}
const run = {
  runId: 'run-one', taskId: 'world-task', createdBy: 1, trigger: 'scheduled', revision: 4, state: 'succeeded',
  snapshotId: 'b'.repeat(64), fileCount: 87, totalBytes: 20480, addedBytes: 512,
  retention: 'failed', errorCode: 'RETENTION_FAILED',
  startedAt: '2026-06-01T10:59:00Z', finishedAt: '2026-06-01T11:00:00Z',
}
const instance = { id: 2, uuid: 'unique-uuid', name: 'survival', status: 'STOPPED' }

async function selectInstance() {
  const user = userEvent.setup()
  renderWithProviders(<BackupsPage />)
  await user.click(screen.getByRole('button', { name: '选择实例' }))
  await user.click(await screen.findByRole('button', { name: instance.name }))
  return user
}

async function openWorld() {
  const user = await selectInstance()
  await user.click(await screen.findByRole('tab', { name: '世界备份' }))
  return user
}

function permissions(...nodes: string[]) {
  usePermissionsStore.setState({ nodes: new Set(nodes), roleKey: 'member', loaded: true, isPlatformAdmin: false })
}

function change(label: string, value: string) {
  fireEvent.change(screen.getByLabelText(label), { target: { value } })
}

async function chooseCombobox(user: ReturnType<typeof userEvent.setup>, label: string, option: string) {
  await user.click(screen.getByRole('combobox', { name: label }))
  await user.click(await screen.findByRole('option', { name: option }))
}

describe('世界与插件持久数据备份', () => {
  beforeAll(() => {
    // Radix Popover 与滚动对话框在 jsdom 里需要这些浏览器指针 API 的最小替代。
    Object.defineProperty(HTMLElement.prototype, 'hasPointerCapture', { configurable: true, value: () => false })
    Object.defineProperty(HTMLElement.prototype, 'setPointerCapture', { configurable: true, value: () => undefined })
    Object.defineProperty(HTMLElement.prototype, 'releasePointerCapture', { configurable: true, value: () => undefined })
    Object.defineProperty(HTMLElement.prototype, 'scrollIntoView', { configurable: true, value: () => undefined })
  })
  beforeEach(async () => {
    loginMockUserAs(10)
    await flushAuthDynamicImports()
    server.use(
      http.get(API('/instances/search'), () => HttpResponse.json({ items: [instance], total: 1, page: 1, pageSize: 50 })),
      http.get(API('/instances/:id'), () => HttpResponse.json(instance)),
      http.get(policyPath, () => HttpResponse.json(policy)),
      http.get(runsPath, () => HttpResponse.json({ items: [], total: 0, page: 1, pageSize: 20 })),
    )
  })

  it('首次设置只列 S3，展示独立落点，开启保留须在明确范围和数量后再次确认', async () => {
    const save = vi.fn()
    server.use(
      http.get(policyPath, () => HttpResponse.json(null)),
      http.put(policyPath, async ({ request }) => {
        const input = await request.json()
        save(input)
        return HttpResponse.json({ ...policy, revision: 1, keepLast: 3 })
      }),
    )
    const user = await openWorld()
    expect(await screen.findByText('尚未配置世界备份策略')).toBeVisible()
    expect(screen.getByRole('button', { name: '立即备份' })).toBeDisabled()
    await user.click(screen.getByRole('button', { name: '配置策略' }))
    const dialog = within(screen.getByRole('dialog'))
    const storage = dialog.getByRole('combobox', { name: '专用 S3 备份渠道' })
    expect(dialog.queryByRole('option', { name: 'sftp-offsite' })).not.toBeInTheDocument()
    await chooseCombobox(user, '专用 S3 备份渠道', 's3-primary')
    expect(dialog.getByText('prod/world-backups/unique-uuid')).toBeVisible()
    change('世界目录', ' moon \nmine\n')
    change('插件持久数据目录', 'plugins/Map/tiles')
    change('仓库密码环境变量名', 'JM_WORLD_BACKUP_ARCHIVE')
    change('间隔（分钟）', '60')
    change('保留最近快照数', '3')
    await user.click(dialog.getByRole('switch', { name: '定时备份' }))
    await user.click(dialog.getByRole('button', { name: '保存' }))
    const confirmation = within(await screen.findByRole('dialog', { name: '确认保留策略' }))
    expect(confirmation.getByText(/survival.*s3-primary.*最近 3 份/)).toBeVisible()
    expect(save).not.toHaveBeenCalled()
    await user.click(confirmation.getByRole('button', { name: '取消' }))
    expect(save).not.toHaveBeenCalled()
    await user.click(dialog.getByRole('button', { name: '保存' }))
    await user.click(screen.getByRole('button', { name: '确认并保存' }))
    await waitFor(() => expect(save).toHaveBeenCalledWith({
      revision: 0, enabled: true, storageId: 1, worldDirs: ['moon', 'mine'], pluginDirs: ['plugins/Map/tiles'],
      passwordEnv: 'JM_WORLD_BACKUP_ARCHIVE', intervalMinutes: 60, keepLast: 3, confirmRetention: true,
    }))
    expect(await screen.findByRole('button', { name: '编辑策略' })).toBeEnabled()
  })

  it('收紧触发二次确认，放宽和关闭定时保留原修订，冲突后不覆盖服务端新版本', async () => {
    const save = vi.fn()
    server.use(http.put(policyPath, async ({ request }) => {
      save(await request.json())
      return HttpResponse.json({ error: 'POLICY_CHANGED' }, { status: 409 })
    }))
    const user = await openWorld()
    await user.click(await screen.findByRole('button', { name: '编辑策略' }))
    change('保留最近快照数', '4')
    await user.click(screen.getByRole('button', { name: '保存' }))
    await user.click(within(screen.getByRole('dialog', { name: '确认保留策略' })).getByRole('button', { name: '取消' }))
    expect(save).not.toHaveBeenCalled()
    change('保留最近快照数', '8')
    await user.click(screen.getByRole('switch', { name: '定时备份' }))
    await user.click(screen.getByRole('button', { name: '保存' }))
    expect(await screen.findByText(/策略已变更/)).toBeVisible()
    expect(save).toHaveBeenCalledExactlyOnceWith({
      revision: 4, enabled: false, storageId: 1, worldDirs: policy.worldDirs, pluginDirs: policy.pluginDirs,
      passwordEnv: policy.passwordEnv, intervalMinutes: 60, keepLast: 8, confirmRetention: false,
    })
  })

  it('只读权限展示成功快照与保留失败，不暴露编辑、执行、任务和仓库引用', async () => {
    permissions('backup.read')
    server.use(http.get(runsPath, () => HttpResponse.json({ items: [run], total: 1, page: 1, pageSize: 20 })))
    await openWorld()
    expect(await screen.findByText(run.snapshotId)).toBeVisible()
    expect(screen.getByText('快照成功')).toBeVisible()
    expect(screen.getByText(/保留策略执行失败/)).toBeVisible()
    expect(screen.getByText('20.0 KB')).toBeVisible()
    expect(screen.getByText('512 B')).toBeVisible()
    expect(screen.queryByText(policy.passwordEnv)).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /编辑策略|立即备份/ })).not.toBeInTheDocument()
    expect(screen.queryByRole('link', { name: /任务/ })).not.toBeInTheDocument()
  })

  it.each([
    [false, 2, false],
    [true, 2, true],
    [false, 1, true],
  ] as const)('历史任务链接仅对发起人或管理员展示（管理员=%s，发起人=%s）', async (admin, createdBy, visible) => {
    if (!admin) permissions('backup.read', 'task.read')
    server.use(http.get(runsPath, () => HttpResponse.json({ items: [{ ...run, createdBy }], total: 1, page: 1, pageSize: 20 })))
    await openWorld()
    expect(await screen.findByText(run.snapshotId)).toBeVisible()
    if (visible) {
      expect(screen.getByRole('link', { name: /任务/ })).toHaveAttribute('href', '/tasks?task=world-task')
    } else {
      expect(screen.queryByRole('link', { name: /任务/ })).not.toBeInTheDocument()
    }
  })

  it.each([
    ['TRANSPORT_UNTRUSTED', 'failed', /启用 TLS/],
    ['INTERRUPTED', 'interrupted', /确认节点上的备份任务已结束后再重试/],
    ['BACKUP_IN_PROGRESS', 'failed', /等待当前操作结束后重试/],
  ] as const)('历史记录为 %s 提供可执行的处理提示', async (errorCode, state, message) => {
    const item = { ...run, state, errorCode, retention: 'skipped', snapshotId: '' }
    server.use(http.get(runsPath, () => HttpResponse.json({ items: [item], total: 1, page: 1, pageSize: 20 })))
    await openWorld()
    expect(await screen.findByText(message)).toBeVisible()
    expect(screen.queryByText(run.snapshotId)).not.toBeInTheDocument()
  })
  it('没有备份权限时不发起世界备份请求', async () => {
    permissions()
    const read = vi.fn()
    server.use(http.get(policyPath, () => { read(); return HttpResponse.json(null) }))
    await selectInstance()
    await screen.findByText('full-2026-06-03T02:00:00')
    expect(screen.queryByRole('tab', { name: '世界备份' })).not.toBeInTheDocument()
    expect(read).not.toHaveBeenCalled()
  })

  it.each(['RUNNING', 'CRASHED', 'UNKNOWN', 'STARTING', 'STOPPING'])('%s 时阻断手动执行，不自动停服', async (status) => {
    const user = userEvent.setup()
    renderWithProviders(<BackupsPage />, { route: `/backups?instanceId=${instance.id}&tab=world` })
    await waitFor(() => expect(screen.getByRole('tab', { name: '世界备份', selected: true })).toBeVisible())
    server.use(http.get(API('/instances/:id'), () => HttpResponse.json({ ...instance, status })))
    await user.click(screen.getByRole('button', { name: '刷新' }))
    expect(await screen.findByText(/请先停止实例/)).toBeVisible()
    expect(screen.getByRole('button', { name: '立即备份' })).toBeDisabled()
  })

  it('普通运维可手动执行，复用任务进度，运行中禁止重复提交', async () => {
    permissions('backup.read', 'backup.write', 'task.read')
    const start = vi.fn()
    server.use(
      http.get(policyPath, () => HttpResponse.json({ ...policy, enabled: false, nextRunAt: null })),
      http.post(runsPath, async ({ request }) => {
        start(new URL(request.url).pathname, await request.text())
        return HttpResponse.json({ runId: run.runId, taskId: run.taskId }, { status: 202 })
      }),
      http.get(runsPath, () => HttpResponse.json({
        items: start.mock.calls.length ? [{ ...run, state: 'running', trigger: 'manual', errorCode: '', snapshotId: '', retention: 'skipped', finishedAt: null }] : [],
        total: start.mock.calls.length, page: 1, pageSize: 20,
      })),
      http.get(API('/tasks/world-task'), () => HttpResponse.json({ task: { taskId: run.taskId, state: 'running', progress: 42 }, logs: [] })),
    )
    const user = await openWorld()
    expect(screen.queryByRole('button', { name: '编辑策略' })).not.toBeInTheDocument()
    const button = await screen.findByRole('button', { name: '立即备份' })
    await waitFor(() => expect(button).toBeEnabled())
    await user.click(button)
    expect(await screen.findByText('42%')).toBeVisible()
    expect(screen.getByRole('link', { name: /任务/ })).toHaveAttribute('href', '/tasks?task=world-task')
    expect(button).toBeDisabled()
    expect(start).toHaveBeenCalledExactlyOnceWith('/api/v1/instances/2/world-backups/runs', '')
  })

  it('仅写权限不读取策略、历史或存储，手动执行仍遵守停写条件', async () => {
    permissions('backup.write')
    const read = vi.fn()
    const deny = () => { read(); return HttpResponse.json({ error: 'FORBIDDEN' }, { status: 403 }) }
    server.use(http.get(policyPath, deny), http.get(runsPath, deny), http.get(API('/backup-storages'), deny),
      http.post(runsPath, () => HttpResponse.json({ error: 'INSTANCE_NOT_STOPPED' }, { status: 409 })))
    const user = await openWorld()
    const button = await screen.findByRole('button', { name: '立即备份' })
    await waitFor(() => expect(button).toBeEnabled())
    await user.click(button)
    expect(await screen.findByRole('alert')).toHaveTextContent(/请先停止实例/)
    expect(read).not.toHaveBeenCalled()
  })

  it('读取失败与未配置分开，重试能看到分页和异步失败原因', async () => {
    let fail = true
    server.use(
      http.get(policyPath, () => fail ? HttpResponse.json({ error: 'INTERNAL_ERROR' }, { status: 500 }) : HttpResponse.json(policy)),
      http.get(runsPath, ({ request }) => {
        const params = new URL(request.url).searchParams
        const page = Number(params.get('page'))
        const pageSize = Number(params.get('pageSize'))
        const item = page === 1 ? run : { ...run, snapshotId: '', state: 'failed', retention: 'skipped', errorCode: 'TOOL_MISSING' }
        return HttpResponse.json({ items: [item], total: 21, page, pageSize })
      }),
    )
    const user = await openWorld()
    expect(await screen.findByRole('alert')).toHaveTextContent(/策略加载失败/)
    expect(screen.queryByText('尚未配置世界备份策略')).not.toBeInTheDocument()
    fail = false
    await user.click(screen.getByRole('button', { name: '重试' }))
    expect(await screen.findByRole('button', { name: '编辑策略' })).toBeEnabled()
    await user.click(await screen.findByRole('button', { name: '下一页' }))
    expect(await screen.findByText(/未安装 restic/)).toBeVisible()
  })
})
