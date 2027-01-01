/** @file SidebarResourcePanel 交互测：分组树编辑、菜单、标签保留、拖拽与权限。 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useEffect, useState } from 'react'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { renderWithProviders } from '@/test/render'
import { http, HttpResponse } from 'msw'
import { server } from '@jianmanager/devmock/server'
import { API } from '@jianmanager/devmock/api'
import { SERVER_DRAG_MIME } from '@/lib/assistant/server-drag'
import * as sidebarSections from '@/lib/console/sidebar-sections'
import { GROUP_DRAG_MIME, PIN_SCOPE_DRAG_MIME } from '@/lib/console/sidebar-sections'
import { FREE_LAYOUT_MIME, type SidebarFreeLayout } from '@/lib/console/free-layout'
import { FOLDER_PINS_KEY } from '@/lib/console/folder-pins'
import { FAVORITES_KEY } from '@/lib/console/server-selection'
import type { InstanceGroupNode } from '@/lib/instances/instance-group'
import type { InstanceInfo } from '@/lib/instances/instance-types'
import type { NodeInfo } from '@/lib/nodes/node-types'
import {
  SidebarResourcePanel,
  type SidebarResourceActions,
  type SidebarResourcePanelProps,
} from './SidebarResourcePanel'

function makeInstance(id: number, name: string, patch: Partial<InstanceInfo> = {}): InstanceInfo {
  return {
    id,
    uuid: `u-${id}`,
    nodeId: 1,
    name,
    type: 'minecraft_java',
    role: 'backend',
    processType: 'direct',
    status: 'RUNNING',
    startCommand: 'java -jar server.jar',
    workDir: `/srv/${name}`,
    serverPort: 25565 + id,
    autoStart: false,
    autoRestart: true,
    tags: null,
    createdAt: '2026-01-01T00:00:00Z',
    ...patch,
  } as InstanceInfo
}

function makeGroup(
  id: number,
  name: string,
  parentId: number | null,
  members: number[] = [],
  patch: Partial<InstanceGroupNode> = {},
): InstanceGroupNode {
  return {
    id,
    uuid: `g-${id}`,
    name,
    parentId,
    sort: id,
    instanceCount: members.length,
    memberInstanceIds: members,
    ...patch,
  }
}

const nodes = [{ id: 1, name: 'node-main', host: '10.0.0.8' } as NodeInfo]

function makeActions(overrides: Partial<SidebarResourceActions> = {}): SidebarResourceActions {
  return {
    collapsedGroups: {},
    onToggleGroupCollapsed: vi.fn(),
    onCreateGroup: vi.fn(async () => undefined),
    onUpdateGroup: vi.fn(async () => undefined),
    onDeleteGroup: vi.fn(async () => undefined),
    onMergeGroups: vi.fn(async () => ({ movedMembers: 1, duplicateMembers: 0, movedChildren: 0 })),
    onAddGroupMembers: vi.fn(async () => ({ added: 1 })),
    onRemoveGroupMembers: vi.fn(async () => undefined),
    onUpdateTags: vi.fn(async () => undefined),
    onStartInstance: vi.fn(),
    onStopInstance: vi.fn(),
    onRestartInstance: vi.fn(),
    canWrite: true,
    canOperate: true,
    notify: vi.fn(),
    ...overrides,
  }
}

function panelProps(overrides: Partial<SidebarResourcePanelProps> = {}) {
  const actions = overrides.actions ?? makeActions()
  const onOpen = vi.fn()
  const props: SidebarResourcePanelProps = {
    instances: [makeInstance(7, 'lobby-01', { tags: '["env:prod","region:r1","zone:z1","自由"]' })],
    nodes,
    query: '',
    onQueryChange: vi.fn(),
    loadedCount: 1,
    totalCount: 1,
    networkOf: new Map(),
    groupTree: [],
    onOpen,
    actions,
    ...overrides,
  }
  return { actions, onOpen, props }
}

function renderPanel(overrides: Partial<SidebarResourcePanelProps> = {}) {
  const panel = panelProps(overrides)
  renderWithProviders(<SidebarResourcePanel {...panel.props} />)
  return panel
}

const waitForMenu = () => screen.findByRole('menu')

beforeEach(() => {
  localStorage.clear()
  vi.restoreAllMocks()
})

describe('SidebarResourcePanel 分组工具条与分段折叠', () => {
  it('分组方式常驻显示并可直接切换', async () => {
    const user = userEvent.setup()
    renderPanel()

    const selector = screen.getByRole('combobox', { name: '分组方式' })
    expect(selector).toBeInTheDocument()
    await user.click(selector)
    await user.click(await screen.findByRole('option', { name: '按分组' }))
    expect(localStorage.getItem('jm.sidebar.groupMode')).toBe('groupTree')
  })

  it('同名节点只折叠所选节点，重新载入后仍可单独展开', async () => {
    const user = userEvent.setup()
    const first = makeInstance(7, 'lobby-01')
    const second = makeInstance(8, 'lobby-02', { nodeId: 2 })
    const sharedNodes = [1, 2].map((id) => ({ ...nodes[0]!, id, name: 'shared' }))
    const onToggleGroupCollapsed = vi.fn()
    const panel = panelProps({
      instances: [second, first],
      nodes: sharedNodes,
      actions: makeActions({ onToggleGroupCollapsed }),
    })
    const initial = renderWithProviders(<SidebarResourcePanel {...panel.props} />)
    const headers = screen.getAllByRole('button', { name: /shared.*展开\/折叠/ })
    expect(headers).toHaveLength(2)
    await user.click(headers[0]!)
    const key = onToggleGroupCollapsed.mock.calls[0]![0] as string
    initial.unmount()
    renderPanel({
      instances: [first, second],
      nodes: [{ ...sharedNodes[0]!, name: 'renamed' }, sharedNodes[1]!],
      actions: makeActions({ collapsedGroups: { [key]: true }, onToggleGroupCollapsed }),
    })
    expect(screen.queryByText(first.name)).not.toBeInTheDocument()
    expect(screen.getByText(second.name)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: /renamed.*展开\/折叠/ }))
    expect(onToggleGroupCollapsed).toHaveBeenLastCalledWith(key)
  })

  it('节点分段支持折叠并通过 console store 回调持久化', async () => {
    const user = userEvent.setup()
    const { actions } = renderPanel({
      instances: [makeInstance(7, 'lobby-01'), makeInstance(8, 'lobby-02')],
      nodes,
    })

    const head = screen.getByRole('button', { name: /node-main.*展开\/折叠/ })
    expect(screen.getAllByTestId('sidebar-resource-row')).toHaveLength(2)
    await user.click(head)
    expect(actions.onToggleGroupCollapsed).toHaveBeenCalledWith('section:node:1')
  })
})

describe('SidebarResourcePanel 分组树', () => {
  beforeEach(() => {
    localStorage.setItem('jm.sidebar.groupMode', 'groupTree')
  })

  it('空组可见、折叠态来自注入，点击折叠箭头调用持久化回调', async () => {
    const user = userEvent.setup()
    const groupTree = [
      makeGroup(100, '集群', null, []),
      makeGroup(101, '大区', 100, [7]),
      makeGroup(102, '空组', null, []),
    ]
    const { actions } = renderPanel({ groupTree })
    expect(screen.getByText('集群')).toBeInTheDocument()
    expect(screen.getByText('大区')).toBeInTheDocument()
    expect(screen.getByText('空组')).toBeInTheDocument()
    // 空组计数为 0，无子组时不渲染折叠箭头。
    expect(within(screen.getByTestId('sidebar-group-row-102')).getByText('0')).toBeInTheDocument()

    const row = screen.getByTestId('sidebar-group-row-100')
    const toggle = within(row).getByRole('button', { name: '展开/折叠' })
    await user.click(toggle)
    expect(actions.onToggleGroupCollapsed).toHaveBeenCalledWith('igroup:100')
  })

  it('分组树无需为隐藏的实例构造另一套标签分段', () => {
    const sections = vi.spyOn(sidebarSections, 'buildSections')
    renderPanel({
      groupTree: [makeGroup(100, '集群', null, [7])],
      actions: makeActions({ collapsedGroups: { 'igroup:100': true } }),
    })
    expect(screen.getByTestId('sidebar-group-row-100')).toBeInTheDocument()
    expect(screen.queryByTestId('sidebar-resource-row')).toBeNull()
    expect(sections).not.toHaveBeenCalled()
  })

  it('折叠的组只显示组头，不渲染其子组与成员', () => {
    const groupTree = [
      makeGroup(100, '集群', null, [7]),
      makeGroup(101, '大区', 100, []),
    ]
    renderPanel({
      groupTree,
      actions: makeActions({ collapsedGroups: { 'igroup:100': true } }),
    })
    expect(screen.getByTestId('sidebar-group-row-100')).toBeInTheDocument()
    expect(screen.queryByTestId('sidebar-group-row-101')).toBeNull()
    expect(screen.queryByTestId('sidebar-resource-row')).toBeNull()
  })

  it('工具栏新建分组：打开对话框并提交到 mutation', async () => {
    const user = userEvent.setup()
    const { actions } = renderPanel()
    await user.click(screen.getByTestId('sidebar-resource-new-group'))
    const input = await screen.findByTestId('sidebar-group-name-input')
    await user.type(input, '新区')
    await user.click(screen.getByTestId('sidebar-group-name-submit'))
    await waitFor(() => expect(actions.onCreateGroup).toHaveBeenCalledWith({ name: '新区' }))
    expect(actions.notify).toHaveBeenCalledWith('success', '分组已创建')
  })

  it('分组更多菜单：重命名、标记颜色、删除', async () => {
    const user = userEvent.setup()
    const groupTree = [makeGroup(100, '集群', null, []), makeGroup(101, '大区', 100, [])]
    const { actions } = renderPanel({ groupTree })
    await user.click(screen.getByTestId('sidebar-group-more-101'))
    await waitForMenu()
    await user.click(screen.getByTestId('sidebar-group-menu-rename'))
    const input = await screen.findByTestId('sidebar-group-name-input')
    await user.clear(input)
    await user.type(input, '新大区')
    await user.click(screen.getByTestId('sidebar-group-name-submit'))
    await waitFor(() => expect(actions.onUpdateGroup).toHaveBeenCalledWith({ id: 101, name: '新大区' }))

    await user.click(screen.getByTestId('sidebar-group-more-101'))
    await waitForMenu()
    await user.click(screen.getByTestId('sidebar-group-menu-delete'))
    await waitFor(() => expect(actions.onDeleteGroup).toHaveBeenCalledWith(101))
  })

  it('标记颜色子菜单：选择颜色调用 update marker', async () => {
    const user = userEvent.setup()
    const groupTree = [makeGroup(100, '集群', null, [])]
    const { actions } = renderPanel({ groupTree })
    await user.click(screen.getByTestId('sidebar-group-more-100'))
    await waitForMenu()
    const trigger = screen.getByTestId('sidebar-group-menu-marker')
    trigger.focus()
    await user.keyboard('{ArrowRight}')
    const red = await screen.findByTestId('sidebar-group-menu-marker-red')
    fireEvent.click(red)
    await waitFor(() =>
      expect(actions.onUpdateGroup).toHaveBeenCalledWith({ id: 100, marker: 'red' }),
    )
  })

  it('仅打开分组菜单时计算合并目标，父组无合法目标时保持禁用', async () => {
    const candidates = vi.spyOn(sidebarSections, 'mergeTargetGroups')
    try {
      const groupTree = [makeGroup(100, '集群', null), makeGroup(101, '子组', 100)]
      renderPanel({ groupTree })
      expect(screen.getByTestId('sidebar-group-row-100')).toBeVisible()
      expect(candidates).not.toHaveBeenCalled()
      fireEvent.contextMenu(screen.getByTestId('sidebar-group-row-100'))
      expect(within(await waitForMenu()).getByTestId('sidebar-group-menu-merge')).toHaveAttribute('data-disabled')
      expect(candidates).toHaveBeenCalledWith(groupTree, 100)
    } finally {
      candidates.mockRestore()
    }
  })

  it('分组合并：打开确认对话框、选择目标组并调用 merge', async () => {
    const user = userEvent.setup()
    const groupTree = [makeGroup(100, '集群', null, []), makeGroup(101, '大区', 100, []), makeGroup(102, '其它', null, [])]
    const { actions } = renderPanel({ groupTree })
    await user.click(screen.getByTestId('sidebar-group-more-101'))
    await waitForMenu()
    await user.click(screen.getByTestId('sidebar-group-menu-merge'))
    const dialog = await screen.findByRole('dialog', { name: '将「大区」合并到…' })
    await user.click(within(dialog).getByRole('combobox', { name: '目标分组' }))
    await user.click(await screen.findByRole('option', { name: /其它/ }))
    await user.click(screen.getByTestId('sidebar-group-merge-submit'))
    await waitFor(() =>
      expect(actions.onMergeGroups).toHaveBeenCalledWith({ id: 101, targetGroupId: 102 }),
    )
  })

  it('拖实例到分组行：调用 add members', async () => {
    const groupTree = [makeGroup(102, '生存', null, [])]
    const { actions } = renderPanel({ groupTree })
    const target = screen.getByTestId('sidebar-group-row-102')
    const dataTransfer = {
      types: [SERVER_DRAG_MIME],
      getData: (type: string) => (type === SERVER_DRAG_MIME ? '7' : ''),
      dropEffect: '',
    }
    fireEvent.dragOver(target, { dataTransfer })
    fireEvent.drop(target, { dataTransfer })
    await waitFor(() =>
      expect(actions.onAddGroupMembers).toHaveBeenCalledWith({ id: 102, instanceIds: [7] }),
    )
  })

  it('拖分组：合法嵌套调用 update parentId；拖到自身后代被前端防环拒绝', async () => {
    const groupTree = [
      makeGroup(100, '集群', null, []),
      makeGroup(101, '大区', 100, []),
      makeGroup(102, '其它', null, []),
    ]
    const { actions } = renderPanel({ groupTree })

    const target = screen.getByTestId('sidebar-group-row-101')
    const cycleTransfer = {
      types: [GROUP_DRAG_MIME],
      getData: (type: string) => (type === GROUP_DRAG_MIME ? '100' : ''),
      dropEffect: '',
    }
    fireEvent.dragOver(target, { dataTransfer: cycleTransfer })
    fireEvent.drop(target, { dataTransfer: cycleTransfer })
    await waitFor(() =>
      expect(actions.notify).toHaveBeenCalledWith('error', '不能移到自身或自己的子分组下'),
    )
    expect(actions.onUpdateGroup).not.toHaveBeenCalled()

    const okTransfer = {
      types: [GROUP_DRAG_MIME],
      getData: (type: string) => (type === GROUP_DRAG_MIME ? '102' : ''),
      dropEffect: '',
    }
    fireEvent.dragOver(target, { dataTransfer: okTransfer })
    fireEvent.drop(target, { dataTransfer: okTransfer })
    await waitFor(() =>
      expect(actions.onUpdateGroup).toHaveBeenCalledWith({ id: 102, parentId: 101 }),
    )
  })

  it('无写权限：新建按钮与分组菜单禁用', async () => {
    const user = userEvent.setup()
    const groupTree = [makeGroup(100, '集群', null, [])]
    renderPanel({ groupTree, actions: makeActions({ canWrite: false }) })
    expect(screen.getByTestId('sidebar-resource-new-group')).toBeDisabled()
    await user.click(screen.getByTestId('sidebar-group-more-100'))
    await waitForMenu()
    expect(screen.getByTestId('sidebar-group-menu-rename')).toHaveAttribute('data-disabled')
    expect(screen.getByTestId('sidebar-group-menu-delete')).toHaveAttribute('data-disabled')
  })
})

describe('SidebarResourcePanel 实例右键菜单', () => {
  it('右键菜单打开：启停按状态/权限禁用，复制 ID 走剪贴板回执', async () => {
    const writeText = vi.fn(async () => undefined)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    const { actions, onOpen } = renderPanel({
      instances: [makeInstance(7, 'lobby-01', { status: 'RUNNING' })],
    })
    const row = screen.getByTestId('sidebar-resource-row')
    fireEvent.contextMenu(row)
    const menu = await waitForMenu()
    // 运行中：启动禁用，停止/重启可用。
    expect(within(menu).getByTestId('sidebar-row-menu-start')).toHaveAttribute('data-disabled')
    expect(within(menu).getByTestId('sidebar-row-menu-stop')).not.toHaveAttribute('data-disabled')
    expect(within(menu).getByTestId('sidebar-row-menu-restart')).not.toHaveAttribute('data-disabled')

    await userEvent.click(within(menu).getByTestId('sidebar-row-menu-stop'))
    // 生命周期操作需二次确认：点击菜单先弹出确认框，不直接调用 action。
    expect(actions.onStopInstance).not.toHaveBeenCalled()
    const stopDialog = await screen.findByRole('dialog')
    expect(within(stopDialog).getByText('停止实例「lobby-01」？')).toBeInTheDocument()
    expect(
      within(stopDialog).getByText('停止会立即断开全部在线玩家，未保存的世界数据可能丢失。'),
    ).toBeInTheDocument()
    await userEvent.click(within(stopDialog).getByRole('button', { name: '停止' }))
    expect(actions.onStopInstance).toHaveBeenCalledWith(7)
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    fireEvent.contextMenu(row)
    const menu2 = await waitForMenu()
    await userEvent.click(within(menu2).getByTestId('sidebar-row-menu-copy-id'))
    await waitFor(() => expect(writeText).toHaveBeenCalledWith('7'))
    expect(actions.notify).toHaveBeenCalledWith('success', '已复制 ID')

    fireEvent.contextMenu(row)
    const menu3 = await waitForMenu()
    await userEvent.click(within(menu3).getByTestId('sidebar-row-menu-open'))
    expect(onOpen).toHaveBeenCalled()
  })

  it.each([
    { status: 'STOPPED', action: 'start', offline: true, inFlight: false },
    { status: 'RUNNING', action: 'restart', offline: false, inFlight: true },
  ] as const)('进程待确认时禁用侧栏 $action 入口', async ({ status, action, offline, inFlight }) => {
    renderPanel({
      nodes: nodes.map((node) => ({ ...node, status: offline ? 0 : 1 })),
      instances: [makeInstance(7, 'lobby-01', {
        status,
        lifecycle: {
          business: 'unknown', wrapper: 'unknown', connected: !offline, autoRestart: false,
          checkedAtMs: 0, confirmedAtMs: 0, inFlight,
        },
      })],
    })
    fireEvent.contextMenu(screen.getByTestId('sidebar-resource-row'))
    const menu = within(await waitForMenu())
    expect(menu.getByTestId(`sidebar-row-menu-${action}`)).toHaveAttribute('data-disabled')
    if (status === 'RUNNING') expect(menu.getByTestId('sidebar-row-menu-stop')).not.toHaveAttribute('data-disabled')
  })

  it.each([
    ['STOPPED', 'start'],
    ['RUNNING', 'restart'],
  ])('旧实例没有生命周期记录时，离线节点仍禁用侧栏 %s 对应的 %s 操作', async (status, action) => {
    renderPanel({
      nodes: nodes.map(node => ({ ...node, status: 0 })),
      instances: [makeInstance(7, 'offline-legacy', { status })],
    })
    fireEvent.contextMenu(screen.getByTestId('sidebar-resource-row'))
    const menu = await waitForMenu()
    expect(within(menu).getByTestId('sidebar-row-menu-' + action)).toHaveAttribute('data-disabled')
  })

  it('生产实例不能在侧栏直接启动、停止或重启', async () => {
    const { actions } = renderPanel({
      instances: [makeInstance(7, 'lobby-01', { tags: '["env:prod"]' })],
    })
    fireEvent.contextMenu(screen.getByTestId('sidebar-resource-row'))
    const menu = within(await waitForMenu())
    for (const op of ['start', 'stop', 'restart']) {
      expect(menu.getByTestId('sidebar-row-menu-' + op)).toHaveAttribute('data-disabled')
    }
    expect(actions.onRestartInstance).not.toHaveBeenCalled()
  })

  it('侧栏重启确认期间收到待核对状态，不再发出重启', async () => {
    const user = userEvent.setup()
    const { actions, props } = panelProps({
      instances: [makeInstance(7, 'lobby-01', { tags: '["env:test"]' })],
    })
    let updateInstances: (next: InstanceInfo[]) => void
    function LivePanel() {
      const [instances, setInstances] = useState(props.instances)
      useEffect(() => { updateInstances = setInstances }, [])
      return <SidebarResourcePanel {...props} instances={instances} />
    }
    renderWithProviders(<LivePanel />)
    fireEvent.contextMenu(screen.getByTestId('sidebar-resource-row'))
    await user.click(within(await waitForMenu()).getByTestId('sidebar-row-menu-restart'))
    const dialog = await screen.findByRole('dialog')
    const waiting = makeInstance(7, 'lobby-01', {
      lifecycle: {
        business: 'unknown', wrapper: 'unknown', connected: false, autoRestart: false,
        checkedAtMs: 0, confirmedAtMs: 0, pendingReason: '等待 Worker 重连',
      },
    })
    act(() => updateInstances([waiting]))
    await user.click(within(dialog).getByRole('button', { name: '重启' }))
    expect(actions.onRestartInstance).not.toHaveBeenCalled()
  })

  it('启动需二次确认：取消不调用 action，确认后调用 onStartInstance', async () => {
    const user = userEvent.setup()
    const { actions } = renderPanel({
      instances: [makeInstance(7, 'lobby-01', { status: 'STOPPED' })],
    })
    fireEvent.contextMenu(screen.getByTestId('sidebar-resource-row'))
    const menu = await waitForMenu()
    expect(within(menu).getByTestId('sidebar-row-menu-start')).not.toHaveAttribute('data-disabled')
    await user.click(within(menu).getByTestId('sidebar-row-menu-start'))
    expect(actions.onStartInstance).not.toHaveBeenCalled()

    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText('启动实例「lobby-01」？')).toBeInTheDocument()
    expect(
      within(dialog).getByText('启动会占用该实例配置的 CPU/内存，并立即对玩家开放连接。'),
    ).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: '取消' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(actions.onStartInstance).not.toHaveBeenCalled()

    fireEvent.contextMenu(screen.getByTestId('sidebar-resource-row'))
    const menu2 = await waitForMenu()
    await user.click(within(menu2).getByTestId('sidebar-row-menu-start'))
    const dialog2 = await screen.findByRole('dialog')
    await user.click(within(dialog2).getByRole('button', { name: '启动' }))
    expect(actions.onStartInstance).toHaveBeenCalledWith(7)
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('重启需二次确认：下拉菜单同样弹出确认框，确认后调用 onRestartInstance', async () => {
    const user = userEvent.setup()
    const { actions } = renderPanel({
      instances: [makeInstance(7, 'lobby-01', { status: 'RUNNING' })],
    })
    const row = screen.getByTestId('sidebar-resource-row')
    await user.click(within(row).getByTestId('sidebar-resource-more'))
    const menu = await waitForMenu()
    await user.click(within(menu).getByTestId('sidebar-row-menu-restart'))
    expect(actions.onRestartInstance).not.toHaveBeenCalled()

    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText('重启实例「lobby-01」？')).toBeInTheDocument()
    expect(
      within(dialog).getByText('重启会断开全部在线玩家，服务器随后自动恢复运行。'),
    ).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: '取消' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(actions.onRestartInstance).not.toHaveBeenCalled()

    await user.click(within(screen.getByTestId('sidebar-resource-row')).getByTestId('sidebar-resource-more'))
    const menu2 = await waitForMenu()
    await user.click(within(menu2).getByTestId('sidebar-row-menu-restart'))
    const dialog2 = await screen.findByRole('dialog')
    await user.click(within(dialog2).getByRole('button', { name: '重启' }))
    expect(actions.onRestartInstance).toHaveBeenCalledWith(7)
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('全局置顶行复用同一菜单：重启同样先弹确认框', async () => {
    localStorage.setItem(
      'server-selector.favorites',
      JSON.stringify([{ id: 7, uuid: 'u-7', nodeId: 1, name: 'lobby-01', status: 'RUNNING' }]),
    )
    const { actions } = renderPanel({ instances: [makeInstance(7, 'lobby-01')] })
    const pinned = await screen.findByTestId('sidebar-pinned-row')
    fireEvent.contextMenu(pinned)
    const menu = await waitForMenu()
    await userEvent.click(within(menu).getByTestId('sidebar-row-menu-restart'))
    expect(actions.onRestartInstance).not.toHaveBeenCalled()
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText('重启实例「lobby-01」？')).toBeInTheDocument()
    await userEvent.click(within(dialog).getByRole('button', { name: '重启' }))
    expect(actions.onRestartInstance).toHaveBeenCalledWith(7)
  })

  it('无 instance.operate 时启停重启均禁用；无 instance.write 时编辑标签禁用', async () => {
    renderPanel({
      instances: [makeInstance(7, 'lobby-01', { status: 'STOPPED' })],
      actions: makeActions({ canOperate: false, canWrite: false }),
    })
    fireEvent.contextMenu(screen.getByTestId('sidebar-resource-row'))
    const menu = await waitForMenu()
    for (const id of ['sidebar-row-menu-start', 'sidebar-row-menu-stop', 'sidebar-row-menu-restart', 'sidebar-row-menu-tags']) {
      expect(within(menu).getByTestId(id)).toHaveAttribute('data-disabled')
    }
  })

  it('编辑标签对话框保留 env:/region:/zone:，只更新 tags', async () => {
    const user = userEvent.setup()
    const { actions } = renderPanel({
      instances: [makeInstance(7, 'lobby-01', { tags: '["env:prod","region:r1","zone:z1","自由"]' })],
    })
    fireEvent.contextMenu(screen.getByTestId('sidebar-resource-row'))
    const menu = await waitForMenu()
    await user.click(within(menu).getByTestId('sidebar-row-menu-tags'))
    const dialog = await screen.findByRole('dialog')
    // 保留标签只读展示；自由标签仍在编辑区。
    expect(within(screen.getByTestId('tags-dialog-locked')).getByText('region:r1')).toBeInTheDocument()
    expect(within(screen.getByTestId('tags-dialog-locked')).getByText('zone:z1')).toBeInTheDocument()
    expect(within(dialog).getByText('自由')).toBeInTheDocument()

    await user.type(within(dialog).getByPlaceholderText('输入标签后回车'), '新增')
    await user.click(within(dialog).getByRole('button', { name: '添加' }))
    await user.click(within(dialog).getByRole('button', { name: '保存' }))
    await waitFor(() =>
      expect(actions.onUpdateTags).toHaveBeenCalledWith({
        id: 7,
        expectedTags: ['env:prod', 'region:r1', 'zone:z1', '自由'],
        tags: ['env:prod', 'region:r1', 'zone:z1', '自由', '新增'],
      }),
    )
  })

  it('分组内实例行提供「从当前分组移除」并调用成员 API', async () => {
    localStorage.setItem('jm.sidebar.groupMode', 'groupTree')
    const groupTree = [makeGroup(102, '生存', null, [7])]
    const { actions } = renderPanel({
      groupTree,
      instances: [makeInstance(7, 'lobby-01')],
    })
    fireEvent.contextMenu(screen.getByTestId('sidebar-resource-row'))
    const menu = await waitForMenu()
    await userEvent.click(within(menu).getByTestId('sidebar-row-menu-remove-current-group'))
    await waitFor(() =>
      expect(actions.onRemoveGroupMembers).toHaveBeenCalledWith({ id: 102, instanceIds: [7] }),
    )
  })

  it('置顶实例行同样有右键菜单与「更多」按钮入口', async () => {
    localStorage.setItem(
      'server-selector.favorites',
      JSON.stringify([{ id: 7, uuid: 'u-7', nodeId: 1, name: 'lobby-01', status: 'RUNNING' }]),
    )
    renderPanel({ instances: [makeInstance(7, 'lobby-01')] })
    const pinned = await screen.findByTestId('sidebar-pinned-row')
    fireEvent.contextMenu(pinned)
    const menu = await waitForMenu()
    expect(within(menu).getByTestId('sidebar-row-menu-copy-id')).toBeInTheDocument()
    // 窄屏/触屏入口：常驻「更多」按钮。
    expect(within(pinned).getByTestId('sidebar-pinned-more')).toBeInTheDocument()
  })
})


/** 构造可控的拖拽 dataTransfer 桩：支持 types/getData/setData/dropEffect。 */
function makeDataTransfer(data: Record<string, string> = {}) {
  const store = new Map(Object.entries(data))
  return {
    get types() {
      return [...store.keys()]
    },
    getData: (type: string) => store.get(type) ?? '',
    setData: (type: string, value: string) => {
      store.set(type, value)
    },
    dropEffect: '',
    effectAllowed: '',
  }
}

/** 实例行拖拽载荷（可选置顶来源标记）。 */
function serverTransfer(id: number, scope?: 'global' | `folder:${number}` | `folder:${string}`) {
  const data: Record<string, string> = { [SERVER_DRAG_MIME]: String(id) }
  if (scope) data[PIN_SCOPE_DRAG_MIME] = scope
  return makeDataTransfer(data)
}

/** 自由模式实例拖拽载荷（同时携带旧 SERVER_DRAG_MIME 兼容全局置顶）。 */
function freeInstanceTransfer(id: number, extra: Record<string, string> = {}) {
  return makeDataTransfer({
    [FREE_LAYOUT_MIME]: JSON.stringify({ kind: 'instance', instanceId: id }),
    [SERVER_DRAG_MIME]: String(id),
    ...extra,
  })
}

/** 自由模式文件夹拖拽载荷。 */
function freeFolderTransfer(folderId: string) {
  return makeDataTransfer({
    [FREE_LAYOUT_MIME]: JSON.stringify({ kind: 'folder', folderId }),
  })
}

/** jsdom 没有 DragEvent 构造器（退化成 Event 会丢掉 clientY）：用 MouseEvent 补 clientY。 */
function firePointerDragEvent(
  type: 'dragover' | 'drop',
  el: Element,
  opts: { dataTransfer: unknown; clientY?: number },
) {
  const event = new MouseEvent(type, {
    bubbles: true,
    cancelable: true,
    clientX: 0,
    clientY: opts.clientY ?? 0,
  })
  Object.defineProperty(event, 'dataTransfer', { value: opts.dataTransfer })
  fireEvent(el, event)
}

/** 给行元素伪造 getBoundingClientRect 高度（jsdom 默认全 0）。 */
function mockRect(el: Element, top: number, height: number) {
  Object.defineProperty(el, 'getBoundingClientRect', {
    configurable: true,
    value: () => ({
      top,
      height,
      bottom: top + height,
      left: 0,
      right: 0,
      width: 0,
      x: 0,
      y: top,
      toJSON: () => ({}),
    }),
  })
}

const favoriteSeed = (id: number, name: string) => ({
  id,
  uuid: `u-${id}`,
  nodeId: 1,
  name,
  status: 'RUNNING',
})

describe('SidebarResourcePanel 实例卡片与置顶增强', () => {
  it('实例卡片行高 56px：名称/在线人数、徽标/备注/标签、紧凑指标三行信息可见', () => {
    renderPanel({
      instances: [
        makeInstance(7, 'lobby-01', {
          tags: '["env:prod","region:r1","zone:z1","自由"]',
          statusReason: '启动参数缺失',
        }),
      ],
    })
    const row = screen.getByTestId('sidebar-resource-row')
    expect(row.className).toContain('h-[56px]')
    expect(within(row).getByText('插件服')).toBeInTheDocument()
    expect(within(row).getByText('启动参数缺失')).toBeInTheDocument()
    expect(within(row).getByTestId('sidebar-row-environment')).toHaveTextContent('生产环境')
    expect(within(row).getByTestId('sidebar-row-tags')).toHaveTextContent('自由')
    const metrics = within(row).getByTestId('sidebar-row-metrics')
    expect(metrics).toHaveTextContent('暂无实时指标')
    expect(metrics).toHaveAttribute('title', '暂无实时指标（实例可能已停止或未部署探针）')
  })

  it('兼容旧环境元数据并用可理解的文案替代 environment/namespace 技术标签', () => {
    renderPanel({
      instances: [
        makeInstance(7, 'dev-velocity', {
          tags: '["environment:dev","namespace:dev"]',
        }),
      ],
    })
    const row = screen.getByTestId('sidebar-resource-row')
    expect(within(row).getByTestId('sidebar-row-environment')).toHaveTextContent('开发环境')
    expect(within(row).queryByTestId('sidebar-row-tags')).not.toBeInTheDocument()
    expect(within(row).getByTestId('sidebar-row-environment')).toHaveAttribute('title', '环境: dev')
  })

  it('没有环境标签时，服务器行保留两个不同的自由标签', () => {
    renderPanel({ instances: [makeInstance(7, 'tagged', { tags: '["大厅","大厅","测试服","其他"]' })] })
    const row = within(screen.getByTestId('sidebar-resource-row'))
    expect(row.queryByTestId('sidebar-row-environment')).toBeNull()
    expect(row.getByTestId('sidebar-row-tags')).toHaveTextContent(/^大厅 · 测试服$/)
  })

  it('自由标签与环境译名相同时，列表和预览各显示一次并保留其他标签', async () => {
    const user = userEvent.setup()
    renderPanel({
      instances: [
        makeInstance(7, 'imported-dev', { tags: '["environment:dev","开发环境","微型服"]' }),
      ],
    })
    const row = within(screen.getByTestId('sidebar-resource-row'))
    await user.hover(row.getByText('imported-dev'))
    const peek = within(await screen.findByTestId('sidebar-resource-peek'))
    for (const surface of [row, peek]) {
      expect(surface.getAllByText('开发环境')).toHaveLength(1)
      expect(surface.getByText('微型服')).toBeInTheDocument()
    }
  })

  it('全局置顶实例卡片与普通卡片一致：展示名称/在线、徽标/备注/标签与指标', () => {
    localStorage.setItem(FAVORITES_KEY, JSON.stringify([favoriteSeed(8, 'survival-01')]))
    renderPanel({
      instances: [
        makeInstance(8, 'survival-01', {
          tags: '["env:prod","region:r1","zone:z1","自由"]',
          statusReason: '启动参数缺失',
        }),
      ],
    })
    const pinned = screen.getByTestId('sidebar-pinned-row')
    expect(pinned.className).toContain('h-[56px]')
    expect(within(pinned).getByText('插件服')).toBeInTheDocument()
    expect(within(pinned).getByText('启动参数缺失')).toBeInTheDocument()
    const tags = within(pinned).getByTestId('sidebar-row-tags')
    expect(within(pinned).getByTestId('sidebar-row-environment')).toHaveTextContent('生产环境')
    expect(tags).toHaveTextContent('自由')
    const metrics = within(pinned).getByTestId('sidebar-row-metrics')
    expect(metrics).toHaveTextContent('暂无实时指标')
    expect(metrics).toHaveAttribute('title', '暂无实时指标（实例可能已停止或未部署探针）')
  })

  it('全局置顶实例会进入指标取数集合并展示与普通卡片一致的实时指标', async () => {
    const uuid = 'u-pinned-metrics-8'
    localStorage.setItem(FAVORITES_KEY, JSON.stringify([favoriteSeed(8, 'survival-01')]))
    server.use(
      http.post(API('/metrics/series/batch'), async ({ request }) => {
        const body = (await request.json()) as { targetIds?: string[] }
        if (!body.targetIds?.includes(uuid)) {
          return HttpResponse.json({ resolution: '5m', from: '', to: '', series: {}, skipped: [] })
        }
        const point = (avg: number) => [{ ts: '2026-12-24T07:00:00Z', avg }]
        return HttpResponse.json({
          resolution: '5m',
          from: '',
          to: '',
          series: {
            [uuid]: [
              { metricKey: 'inst_tps', unit: '', world: '', points: point(20.5) },
              { metricKey: 'inst_cpu_pct', unit: '%', world: '', points: point(42) },
              { metricKey: 'inst_heap_used', unit: 'bytes', world: '', points: point(2 * 1024 ** 3) },
              { metricKey: 'inst_players_online', unit: '', world: '', points: point(1) },
              { metricKey: 'inst_players_max', unit: '', world: '', points: point(100) },
            ],
          },
          skipped: [],
        })
      }),
    )
    renderPanel({
      instances: [makeInstance(8, 'survival-01', { uuid })],
    })
    const pinned = screen.getByTestId('sidebar-pinned-row')
    const metrics = within(pinned).getByTestId('sidebar-row-metrics')
    await waitFor(() => expect(metrics).toHaveTextContent('CPU 42%'))
    expect(metrics).toHaveTextContent('内存 2.00G')
    expect(metrics).toHaveTextContent('TPS 20.5')
  })

  it('全局置顶：拖入置顶区幂等收藏，行高 56px；拖回自身置顶区不取消', async () => {
    const { actions } = renderPanel()
    const row = screen.getByTestId('sidebar-resource-row')
    const startDt = makeDataTransfer()
    fireEvent.dragStart(row, { dataTransfer: startDt })
    expect(startDt.getData(SERVER_DRAG_MIME)).toBe('7')
    // 普通实例行拖拽不带置顶来源 scope。
    expect(startDt.getData(PIN_SCOPE_DRAG_MIME)).toBe('')
    const zone = screen.getByTestId('sidebar-pinned-zone')
    const dropDt = serverTransfer(7)
    fireEvent.dragOver(zone, { dataTransfer: dropDt })
    expect(zone).toHaveAttribute('data-active', 'true')
    fireEvent.drop(zone, { dataTransfer: dropDt })
    await waitFor(() =>
      expect(JSON.parse(localStorage.getItem(FAVORITES_KEY) ?? '[]')).toHaveLength(1),
    )
    const pinned = await screen.findByTestId('sidebar-pinned-row')
    expect(pinned.className).toContain('h-[56px]')
    // 置顶区不再有可见标题：置顶行在上，下方是独立分隔线，再下方是列表。
    expect(screen.queryByText('全局置顶')).toBeNull()
    const divider = screen.getByTestId('sidebar-pinned-divider')
    expect(divider.textContent).toBe('')
    expect(
      pinned.compareDocumentPosition(divider) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
    const resourceList = screen
      .getByTestId('sidebar-resource-panel')
      .querySelector('[data-slot="sidebar-resource-list"]') as HTMLElement
    expect(
      divider.compareDocumentPosition(resourceList) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
    expect(actions.notify).toHaveBeenCalledWith('success', '已全局置顶')

    // 从全局置顶拖回全局置顶区：幂等，不得把已置顶行 toggle 掉。
    const pinnedDt = makeDataTransfer()
    fireEvent.dragStart(pinned, { dataTransfer: pinnedDt })
    expect(pinnedDt.getData(PIN_SCOPE_DRAG_MIME)).toBe('global')
    fireEvent.drop(screen.getByTestId('sidebar-pinned-zone'), {
      dataTransfer: serverTransfer(7, 'global'),
    })
    await waitFor(() =>
      expect(JSON.parse(localStorage.getItem(FAVORITES_KEY) ?? '[]')).toHaveLength(1),
    )
    // 拖到自身置顶行：仅停止冒泡，不取消置顶、不合并。
    fireEvent.dragStart(screen.getByTestId('sidebar-pinned-row'), { dataTransfer: makeDataTransfer() })
    fireEvent.drop(screen.getByTestId('sidebar-pinned-row'), {
      dataTransfer: serverTransfer(7, 'global'),
    })
    await new Promise((resolve) => setTimeout(resolve, 0))
    expect(JSON.parse(localStorage.getItem(FAVORITES_KEY) ?? '[]')).toHaveLength(1)
  })

  it('置顶区无收藏拖动实例：仅显示无文字虚线占位与分隔线', () => {
    renderPanel()
    const row = screen.getByTestId('sidebar-resource-row')
    fireEvent.dragStart(row, { dataTransfer: makeDataTransfer() })
    const zone = screen.getByTestId('sidebar-pinned-zone')
    expect(zone.textContent).toBe('')
    // 不能插入占位高度，否则开拖后「首行之前」的落点变成置顶区。
    expect(zone).toHaveClass('absolute')
    const divider = screen.getByTestId('sidebar-pinned-divider')
    expect(divider).toHaveClass('hidden')
    expect(divider.textContent).toBe('')
  })

  it('从全局置顶拖到列表空白：取消全局收藏并 toast 回执', async () => {
    localStorage.setItem(FAVORITES_KEY, JSON.stringify([favoriteSeed(7, 'lobby-01')]))
    const { actions } = renderPanel()
    const pinned = await screen.findByTestId('sidebar-pinned-row')
    fireEvent.dragStart(pinned, { dataTransfer: makeDataTransfer() })
    const list = screen
      .getByTestId('sidebar-resource-panel')
      .querySelector('[data-slot="sidebar-resource-list"]') as HTMLElement
    const dt = serverTransfer(7, 'global')
    fireEvent.dragOver(list, { dataTransfer: dt })
    fireEvent.drop(list, { dataTransfer: dt })
    await waitFor(() =>
      expect(JSON.parse(localStorage.getItem(FAVORITES_KEY) ?? '[]')).toHaveLength(0),
    )
    expect(actions.notify).toHaveBeenCalledWith('success', '已取消全局置顶')
  })

  it('从全局置顶拖到分组行：加入分组并同时取消全局置顶', async () => {
    localStorage.setItem('jm.sidebar.groupMode', 'groupTree')
    localStorage.setItem(FAVORITES_KEY, JSON.stringify([favoriteSeed(7, 'lobby-01')]))
    const groupTree = [makeGroup(102, '生存', null, [7])]
    const { actions } = renderPanel({ groupTree })
    const pinned = await screen.findByTestId('sidebar-pinned-row')
    fireEvent.dragStart(pinned, { dataTransfer: makeDataTransfer() })
    const target = screen.getByTestId('sidebar-group-row-102')
    const dt = serverTransfer(7, 'global')
    fireEvent.dragOver(target, { dataTransfer: dt })
    fireEvent.drop(target, { dataTransfer: dt })
    await waitFor(() =>
      expect(actions.onAddGroupMembers).toHaveBeenCalledWith({ id: 102, instanceIds: [7] }),
    )
    await waitFor(() =>
      expect(JSON.parse(localStorage.getItem(FAVORITES_KEY) ?? '[]')).toHaveLength(0),
    )
    expect(actions.notify).toHaveBeenCalledWith('success', '已取消全局置顶')
  })

  it('从全局置顶拖入 folder-pin zone：非成员先入组、置顶到文件夹并取消全局收藏', async () => {
    localStorage.setItem('jm.sidebar.groupMode', 'groupTree')
    localStorage.setItem(FAVORITES_KEY, JSON.stringify([favoriteSeed(7, 'lobby-01')]))
    const groupTree = [makeGroup(102, '生存', null, [])]
    const { actions } = renderPanel({ groupTree })
    const pinned = await screen.findByTestId('sidebar-pinned-row')
    fireEvent.dragStart(pinned, { dataTransfer: makeDataTransfer() })
    const head = screen.getByTestId('sidebar-folder-pin-head-102')
    const dt = serverTransfer(7, 'global')
    fireEvent.dragOver(head, { dataTransfer: dt })
    expect(head).toHaveAttribute('data-drop-target', 'true')
    expect(head.textContent).toBe('')
    expect(head.querySelector('[data-slot="folder-pin-divider"]')).not.toBeNull()
    fireEvent.drop(head, { dataTransfer: dt })
    await waitFor(() =>
      expect(actions.onAddGroupMembers).toHaveBeenCalledWith({ id: 102, instanceIds: [7] }),
    )
    await waitFor(() =>
      expect(JSON.parse(localStorage.getItem(FOLDER_PINS_KEY) ?? '{}')).toEqual({ '102': [7] }),
    )
    await waitFor(() =>
      expect(JSON.parse(localStorage.getItem(FAVORITES_KEY) ?? '[]')).toHaveLength(0),
    )
    expect(actions.notify).toHaveBeenCalledWith('success', '已置顶到文件夹「生存」')
    expect(actions.notify).toHaveBeenCalledWith('success', '已取消全局置顶')
  })

  it('文件夹树实例行菜单：右键与下拉均可置顶/取消文件夹置顶', async () => {
    const user = userEvent.setup()
    localStorage.setItem('jm.sidebar.groupMode', 'groupTree')
    const groupTree = [makeGroup(102, '生存', null, [7])]
    const { actions } = renderPanel({ groupTree })
    const row = screen.getByTestId('sidebar-resource-row')
    fireEvent.contextMenu(row)
    const menu = await waitForMenu()
    const pinItem = within(menu).getByTestId('sidebar-row-menu-folder-pin')
    expect(pinItem).toHaveTextContent('置顶到文件夹')
    await user.click(pinItem)
    await waitFor(() =>
      expect(JSON.parse(localStorage.getItem(FOLDER_PINS_KEY) ?? '{}')).toEqual({ '102': [7] }),
    )
    expect(actions.notify).toHaveBeenCalledWith('success', '已置顶到文件夹「生存」')

    const pinRow = await screen.findByTestId('sidebar-folder-pin-row')
    expect(pinRow).toHaveAttribute('data-pin-scope', 'folder')
    const pinHead = screen.getByTestId('sidebar-folder-pin-head-102')
    expect(pinHead.textContent).toBe('')
    // 置顶成员行在分隔线上方。
    expect(
      pinRow.compareDocumentPosition(pinHead) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
    expect(within(pinRow).getByTestId('sidebar-folder-pin-mark')).toBeInTheDocument()

    await user.click(within(pinRow).getByTestId('sidebar-resource-more'))
    const menu2 = await waitForMenu()
    const unpinItem = within(menu2).getByTestId('sidebar-row-menu-folder-pin')
    expect(unpinItem).toHaveTextContent('取消文件夹置顶')
    await user.click(unpinItem)
    await waitFor(() =>
      expect(JSON.parse(localStorage.getItem(FOLDER_PINS_KEY) ?? '{}')).toEqual({}),
    )
    expect(actions.notify).toHaveBeenCalledWith('success', '已取消文件夹置顶')
    await waitFor(() => expect(screen.queryByTestId('sidebar-folder-pin-row')).toBeNull())
  })

  it('拖普通实例到 folder-pin zone：非成员先入组再置顶；已入组仅置顶不重复入组', async () => {
    localStorage.setItem('jm.sidebar.groupMode', 'groupTree')
    const groupTree = [makeGroup(102, '生存', null, [7]), makeGroup(103, '其他', null, [])]
    const { actions } = renderPanel({ groupTree })
    const row = screen.getByTestId('sidebar-resource-row')
    fireEvent.dragStart(row, { dataTransfer: makeDataTransfer() })
    const head = screen.getByTestId('sidebar-folder-pin-head-103')
    fireEvent.drop(head, { dataTransfer: serverTransfer(7) })
    await waitFor(() =>
      expect(actions.onAddGroupMembers).toHaveBeenCalledWith({ id: 103, instanceIds: [7] }),
    )
    await waitFor(() =>
      expect(JSON.parse(localStorage.getItem(FOLDER_PINS_KEY) ?? '{}')).toEqual({ '103': [7] }),
    )
    expect(actions.notify).toHaveBeenCalledWith('success', '已置顶到文件夹「其他」')
  })

  it('拖实例到已所在分组的 folder-pin zone：不再调 add members，仅置顶', async () => {
    localStorage.setItem('jm.sidebar.groupMode', 'groupTree')
    const groupTree = [makeGroup(102, '生存', null, [7])]
    const { actions } = renderPanel({ groupTree })
    const row = screen.getByTestId('sidebar-resource-row')
    fireEvent.dragStart(row, { dataTransfer: makeDataTransfer() })
    const head = screen.getByTestId('sidebar-folder-pin-head-102')
    fireEvent.drop(head, { dataTransfer: serverTransfer(7) })
    await waitFor(() =>
      expect(JSON.parse(localStorage.getItem(FOLDER_PINS_KEY) ?? '{}')).toEqual({ '102': [7] }),
    )
    expect(actions.onAddGroupMembers).not.toHaveBeenCalled()
    expect(actions.notify).toHaveBeenCalledWith('success', '已置顶到文件夹「生存」')
  })

  it('从文件夹内置顶拖出：载荷带 folder scope，拖到列表空白取消文件夹置顶', async () => {
    localStorage.setItem('jm.sidebar.groupMode', 'groupTree')
    localStorage.setItem(FOLDER_PINS_KEY, JSON.stringify({ '102': [7] }))
    const groupTree = [makeGroup(102, '生存', null, [7])]
    const { actions } = renderPanel({ groupTree })
    const pinRow = await screen.findByTestId('sidebar-folder-pin-row')
    const startDt = makeDataTransfer()
    fireEvent.dragStart(pinRow, { dataTransfer: startDt })
    expect(startDt.getData(SERVER_DRAG_MIME)).toBe('7')
    expect(startDt.getData(PIN_SCOPE_DRAG_MIME)).toBe('folder:102')
    expect(startDt.effectAllowed).toBe('copyMove')
    const list = screen
      .getByTestId('sidebar-resource-panel')
      .querySelector('[data-slot="sidebar-resource-list"]') as HTMLElement
    const dt = serverTransfer(7, 'folder:102')
    fireEvent.dragOver(list, { dataTransfer: dt })
    fireEvent.drop(list, { dataTransfer: dt })
    await waitFor(() =>
      expect(JSON.parse(localStorage.getItem(FOLDER_PINS_KEY) ?? '{}')).toEqual({}),
    )
    expect(actions.notify).toHaveBeenCalledWith('success', '已取消文件夹置顶')
    await waitFor(() => expect(screen.queryByTestId('sidebar-folder-pin-row')).toBeNull())
    expect(screen.getByTestId('sidebar-resource-row')).toBeInTheDocument()
  })

  it('从文件夹内置顶拖到分组行：加入分组并移除该文件夹置顶', async () => {
    localStorage.setItem('jm.sidebar.groupMode', 'groupTree')
    localStorage.setItem(FOLDER_PINS_KEY, JSON.stringify({ '102': [7] }))
    const groupTree = [makeGroup(102, '生存', null, [7])]
    const { actions } = renderPanel({ groupTree })
    await screen.findByTestId('sidebar-folder-pin-row')
    const target = screen.getByTestId('sidebar-group-row-102')
    fireEvent.drop(target, { dataTransfer: serverTransfer(7, 'folder:102') })
    await waitFor(() =>
      expect(actions.onAddGroupMembers).toHaveBeenCalledWith({ id: 102, instanceIds: [7] }),
    )
    await waitFor(() =>
      expect(JSON.parse(localStorage.getItem(FOLDER_PINS_KEY) ?? '{}')).toEqual({}),
    )
    expect(actions.notify).toHaveBeenCalledWith('success', '已取消文件夹置顶')
  })

  it('从文件夹 A 置顶拖到文件夹 B 的 folder-pin zone：B 置顶并移除 A 置顶', async () => {
    localStorage.setItem('jm.sidebar.groupMode', 'groupTree')
    localStorage.setItem(FOLDER_PINS_KEY, JSON.stringify({ '102': [7] }))
    const groupTree = [makeGroup(102, '甲区', null, [7]), makeGroup(103, '乙区', null, [])]
    const { props, actions } = panelProps({ groupTree })
    const panel = renderWithProviders(<SidebarResourcePanel {...props} />)
    const pinRow = await screen.findByTestId('sidebar-folder-pin-row')
    fireEvent.dragStart(pinRow, { dataTransfer: makeDataTransfer() })
    const head = screen.getByTestId('sidebar-folder-pin-head-103')
    fireEvent.drop(head, { dataTransfer: serverTransfer(7, 'folder:102') })
    await waitFor(() =>
      expect(actions.onAddGroupMembers).toHaveBeenCalledWith({ id: 103, instanceIds: [7] }),
    )
    await waitFor(() =>
      expect(JSON.parse(localStorage.getItem(FOLDER_PINS_KEY) ?? '{}')).toEqual({ '103': [7] }),
    )
    expect(actions.notify).toHaveBeenCalledWith('success', '已取消文件夹置顶')
    expect(actions.notify).toHaveBeenCalledWith('success', '已置顶到文件夹「乙区」')

    // 加入乙区不会删除甲区成员关系。重新打开后，核对置顶实际出现的位置。
    panel.unmount()
    renderPanel({ groupTree: [makeGroup(102, '甲区', null, [7]), makeGroup(103, '乙区', null, [7])] })
    expect(screen.getAllByTestId('sidebar-folder-pin-row')).toHaveLength(1)
    expect(screen.queryByTestId('sidebar-resource-row')).toBeNull()
    expect(screen.queryByTestId('sidebar-folder-pin-head-102')).toBeNull()
    expect(screen.getByTestId('sidebar-folder-pin-head-103')).toBeInTheDocument()
    expect(within(screen.getByTestId('sidebar-group-row-102')).getByText('0')).toBeInTheDocument()
    expect(within(screen.getByTestId('sidebar-group-row-103')).getByText('1')).toBeInTheDocument()
  })

  it('拖动分组落在实例上不应误移到根目录', () => {
    localStorage.setItem('jm.sidebar.groupMode', 'groupTree')
    const groupTree = [makeGroup(100, '集群', null, [7]), makeGroup(101, '大区', 100, [])]
    const { actions } = renderPanel({ groupTree })
    const dt = makeDataTransfer({ [GROUP_DRAG_MIME]: '101' })
    const row = screen.getByTestId('sidebar-resource-row')
    fireEvent.dragOver(row, { dataTransfer: dt })
    fireEvent.drop(row, { dataTransfer: dt })
    expect(actions.onUpdateGroup).not.toHaveBeenCalled()
  })

  it('拖分组到列表空白根区域：仍按 GROUP_DRAG_MIME 移回根分组', async () => {
    localStorage.setItem('jm.sidebar.groupMode', 'groupTree')
    const groupTree = [makeGroup(100, '集群', null, []), makeGroup(101, '大区', 100, [])]
    const { actions } = renderPanel({ groupTree })
    const list = screen
      .getByTestId('sidebar-resource-panel')
      .querySelector('[data-slot="sidebar-resource-list"]') as HTMLElement
    const dt = makeDataTransfer({ [GROUP_DRAG_MIME]: '101' })
    fireEvent.dragOver(list, { dataTransfer: dt })
    fireEvent.drop(list, { dataTransfer: dt })
    await waitFor(() =>
      expect(actions.onUpdateGroup).toHaveBeenCalledWith({ id: 101, parentId: null }),
    )
  })

  it('从文件夹置顶拖到全局置顶区：全局收藏并移除文件夹置顶', async () => {
    localStorage.setItem('jm.sidebar.groupMode', 'groupTree')
    localStorage.setItem(FOLDER_PINS_KEY, JSON.stringify({ '102': [7] }))
    const groupTree = [makeGroup(102, '生存', null, [7])]
    const { actions } = renderPanel({ groupTree })
    const pinRow = await screen.findByTestId('sidebar-folder-pin-row')
    fireEvent.dragStart(pinRow, { dataTransfer: makeDataTransfer() })
    const zone = screen.getByTestId('sidebar-pinned-zone')
    const dt = serverTransfer(7, 'folder:102')
    fireEvent.dragOver(zone, { dataTransfer: dt })
    fireEvent.drop(zone, { dataTransfer: dt })
    await waitFor(() =>
      expect(JSON.parse(localStorage.getItem(FAVORITES_KEY) ?? '[]')).toHaveLength(1),
    )
    await waitFor(() =>
      expect(JSON.parse(localStorage.getItem(FOLDER_PINS_KEY) ?? '{}')).toEqual({}),
    )
    expect(actions.notify).toHaveBeenCalledWith('success', '已取消文件夹置顶')
    expect(actions.notify).toHaveBeenCalledWith('success', '已全局置顶')
  })

  it('默认模式下拖实例 A 到实例 B：自动切到自由模式并创建自由文件夹保存，不调用后端分组接口', async () => {
    const actions = makeActions({ onCreateGroup: vi.fn(async () => ({ id: 555 })) })
    const onSaveFreeLayout = vi.fn(async (layout: SidebarFreeLayout) => {
      if (layout.version !== 1) throw new Error('unexpected layout version')
    })
    renderSavedPanel({
      instances: [makeInstance(7, 'lobby-01'), makeInstance(8, 'survival-01')],
      actions,
      freeLayout: { version: 1, root: [] },
      onSaveFreeLayout,
    })
    const rows = screen.getAllByTestId('sidebar-resource-row')
    const source = rows.find((row) => row.textContent?.includes('survival-01')) as HTMLElement
    const target = rows.find((row) => row.textContent?.includes('lobby-01')) as HTMLElement
    fireEvent.dragStart(source, { dataTransfer: makeDataTransfer() })
    fireEvent.dragOver(target, { dataTransfer: serverTransfer(8) })
    expect(target).toHaveAttribute('data-drop-target', 'true')
    fireEvent.drop(target, { dataTransfer: serverTransfer(8) })
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalled())
    const saved = onSaveFreeLayout.mock.calls[0]?.[0] as SidebarFreeLayout
    expect(saved.root).toHaveLength(1)
    expect(saved.root[0]).toMatchObject({
      type: 'folder',
      name: 'survival-01 + lobby-01',
      items: [8, 7],
      pinned: [],
    })
    expect(localStorage.getItem('jm.sidebar.groupMode')).toBe('free')
    expect(actions.onCreateGroup).not.toHaveBeenCalled()
    expect(actions.onAddGroupMembers).not.toHaveBeenCalled()
    expect(actions.notify).toHaveBeenCalledWith('success', '已创建文件夹「survival-01 + lobby-01」')
    // UI 自动切到自由模式并展示新文件夹。
    await waitFor(() =>
      expect(screen.getByRole('combobox', { name: '分组方式' })).toHaveTextContent('自由模式'),
    )
    expect(await screen.findByText('survival-01 + lobby-01')).toBeInTheDocument()
  })

  it('全局置顶行作为拖放目标：创建自由文件夹并取消双方全局收藏', async () => {
    localStorage.setItem(FAVORITES_KEY, JSON.stringify([favoriteSeed(8, 'survival-01')]))
    const actions = makeActions({ onCreateGroup: vi.fn(async () => ({ id: 555 })) })
    const onSaveFreeLayout = vi.fn(async (layout: SidebarFreeLayout) => {
      if (layout.version !== 1) throw new Error('unexpected layout version')
    })
    renderSavedPanel({
      instances: [makeInstance(7, 'lobby-01'), makeInstance(8, 'survival-01')],
      actions,
      freeLayout: { version: 1, root: [] },
      onSaveFreeLayout,
    })
    const source = screen.getByTestId('sidebar-resource-row')
    const pinnedRow = screen.getByTestId('sidebar-pinned-row')
    fireEvent.dragStart(source, { dataTransfer: makeDataTransfer() })
    fireEvent.dragOver(pinnedRow, { dataTransfer: serverTransfer(7) })
    expect(pinnedRow).toHaveAttribute('data-drop-target', 'true')
    fireEvent.drop(pinnedRow, { dataTransfer: serverTransfer(7) })
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalled())
    const saved = onSaveFreeLayout.mock.calls[0]?.[0] as SidebarFreeLayout
    expect(saved.root).toHaveLength(1)
    expect(saved.root[0]).toMatchObject({
      type: 'folder',
      name: 'lobby-01 + survival-01',
      items: [7, 8],
      pinned: [],
    })
    await waitFor(() =>
      expect(JSON.parse(localStorage.getItem(FAVORITES_KEY) ?? '[]')).toEqual([]),
    )
    expect(localStorage.getItem('jm.sidebar.groupMode')).toBe('free')
    expect(actions.onCreateGroup).not.toHaveBeenCalled()
    expect(actions.onAddGroupMembers).not.toHaveBeenCalled()
    expect(actions.notify).toHaveBeenCalledWith('success', '已创建文件夹「lobby-01 + survival-01」')
  })

  it('无写权限：文件夹置顶菜单禁用，拖放不触发加入/取消置顶', async () => {
    localStorage.setItem('jm.sidebar.groupMode', 'groupTree')
    localStorage.setItem(FAVORITES_KEY, JSON.stringify([favoriteSeed(8, 'survival-01')]))
    localStorage.setItem(FOLDER_PINS_KEY, JSON.stringify({ '102': [7] }))
    const actions = makeActions({ canWrite: false })
    renderPanel({
      instances: [makeInstance(7, 'lobby-01'), makeInstance(8, 'survival-01')],
      groupTree: [makeGroup(102, '生存', null, [7])],
      actions,
    })
    const pinRow = await screen.findByTestId('sidebar-folder-pin-row')
    fireEvent.contextMenu(pinRow)
    const menu = await waitForMenu()
    expect(within(menu).getByTestId('sidebar-row-menu-folder-pin')).toHaveAttribute('data-disabled')

    const pinned = screen.getByTestId('sidebar-pinned-row')
    fireEvent.dragStart(pinned, { dataTransfer: makeDataTransfer() })
    const groupRow = screen.getByTestId('sidebar-group-row-102')
    fireEvent.dragOver(groupRow, { dataTransfer: serverTransfer(8, 'global') })
    fireEvent.drop(groupRow, { dataTransfer: serverTransfer(8, 'global') })
    const head = screen.getByTestId('sidebar-folder-pin-head-102')
    fireEvent.drop(head, { dataTransfer: serverTransfer(8, 'global') })
    const list = screen
      .getByTestId('sidebar-resource-panel')
      .querySelector('[data-slot="sidebar-resource-list"]') as HTMLElement
    fireEvent.drop(list, { dataTransfer: serverTransfer(8, 'global') })
    await new Promise((resolve) => setTimeout(resolve, 0))
    expect(actions.onAddGroupMembers).not.toHaveBeenCalled()
    expect(JSON.parse(localStorage.getItem(FAVORITES_KEY) ?? '[]')).toHaveLength(1)
    expect(JSON.parse(localStorage.getItem(FOLDER_PINS_KEY) ?? '{}')).toEqual({ '102': [7] })
  })
})

/** 用最近一次成功保存的回执驱动受控面板，与正式接线一致。 */
function renderSavedPanel({
  onSaveFreeLayout,
  freeLayout,
  ...rest
}: Partial<Omit<SidebarResourcePanelProps, 'onSaveFreeLayout'>> & {
  freeLayout: SidebarFreeLayout
  onSaveFreeLayout: (layout: SidebarFreeLayout) => Promise<void>
}) {
  const panel = panelProps(rest)
  function SavedPanel() {
    const [current, setCurrent] = useState(freeLayout)
    return (
      <SidebarResourcePanel
        {...panel.props}
        freeLayout={current}
        onSaveFreeLayout={async (edit) => {
          const next = edit(current)
          if (JSON.stringify(next) === JSON.stringify(current)) return
          await onSaveFreeLayout(next)
          setCurrent(next)
        }}
      />
    )
  }
  renderWithProviders(<SavedPanel />)
  return panel
}

/** 渲染自由模式面板：统一注入空布局与保存回调。 */
function renderFreePanel(args: {
  instances?: InstanceInfo[]
  layout?: SidebarFreeLayout
  actions?: SidebarResourceActions
  activeInstanceId?: number | null
}) {
  const onSaveFreeLayout = vi.fn(async (layout: SidebarFreeLayout) => {
    if (layout.version !== 1) throw new Error('unexpected layout version')
  })
  const result = renderSavedPanel({
    instances: args.instances ?? [
      makeInstance(7, 'lobby-01'),
      makeInstance(8, 'survival-01'),
      makeInstance(9, 'mini-01'),
    ],
    freeLayout: args.layout ?? { version: 1, root: [] },
    onSaveFreeLayout,
    activeInstanceId: args.activeInstanceId,
    actions: args.actions ?? makeActions(),
  })
  return { ...result, onSaveFreeLayout }
}

describe('SidebarResourcePanel 自由模式', () => {
  beforeEach(() => {
    localStorage.setItem('jm.sidebar.groupMode', 'free')
  })

  it('空布局时显示全部可见实例', () => {
    renderFreePanel({})
    const rows = screen.getAllByTestId('sidebar-resource-row')
    expect(rows).toHaveLength(3)
    expect(rows.map((row) => row.textContent ?? '')).toEqual([
      expect.stringContaining('lobby-01'),
      expect.stringContaining('survival-01'),
      expect.stringContaining('mini-01'),
    ])
  })

  it('按持久化布局显示自定义顺序：根实例 / 文件夹成员 / 未纳入实例追加末尾', () => {
    const layout: SidebarFreeLayout = {
      version: 1,
      root: [
        { type: 'instance', instanceId: 9 },
        { type: 'folder', id: 'f1', name: '常用', items: [7], pinned: [] },
      ],
    }
    renderFreePanel({ layout })
    const rows = screen.getAllByTestId('sidebar-resource-row')
    expect(rows.map((row) => row.textContent ?? '')).toEqual([
      expect.stringContaining('mini-01'),
      expect.stringContaining('lobby-01'),
      expect.stringContaining('survival-01'),
    ])
    const folder = screen.getByTestId('sidebar-free-folder-row-f1')
    expect(folder.className).toContain('h-8')
    expect(folder).toHaveTextContent('常用')
    expect(screen.getByTestId('sidebar-free-folder-count-f1')).toHaveTextContent('1')
  })

  it('实例拖到另一实例中间：聚合创建自由文件夹并保存，不调用旧分组接口', async () => {
    const actions = makeActions({ onCreateGroup: vi.fn(async () => ({ id: 555 })) })
    const { onSaveFreeLayout } = renderFreePanel({
      actions,
      instances: [makeInstance(7, 'lobby-01'), makeInstance(8, 'survival-01')],
    })
    const rows = screen.getAllByTestId('sidebar-resource-row')
    const source = rows.find((row) => row.textContent?.includes('lobby-01')) as HTMLElement
    const target = rows.find((row) => row.textContent?.includes('survival-01')) as HTMLElement
    const startDt = makeDataTransfer()
    fireEvent.dragStart(source, { dataTransfer: startDt })
    expect(JSON.parse(startDt.getData(FREE_LAYOUT_MIME))).toEqual({ kind: 'instance', instanceId: 7 })
    expect(startDt.getData(SERVER_DRAG_MIME)).toBe('7')
    fireEvent.drop(target, { dataTransfer: freeInstanceTransfer(7) })
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalled())
    const saved = onSaveFreeLayout.mock.calls[0]?.[0] as SidebarFreeLayout
    expect(saved.version).toBe(1)
    expect(saved.root).toHaveLength(1)
    expect(saved.root[0]).toMatchObject({
      type: 'folder',
      name: 'lobby-01 + survival-01',
      items: [7, 8],
      pinned: [],
    })
    expect(actions.onCreateGroup).not.toHaveBeenCalled()
    expect(actions.onAddGroupMembers).not.toHaveBeenCalled()
    expect(await screen.findByText('lobby-01 + survival-01')).toBeInTheDocument()
    // 两个实例都成为该文件夹的成员行（不再作为根行）。
    const folderRows = screen.getAllByTestId('sidebar-resource-row')
    expect(folderRows).toHaveLength(2)
    expect(folderRows.every((row) => row.closest('[data-slot="sidebar-free-folder-row"]') === null)).toBe(true)
  })

  it('两实例聚合建文件夹名称按字符截断到 64', async () => {
    const longA = '甲'.repeat(40)
    const longB = '乙'.repeat(40)
    const expectedName = Array.from(`${longA} + ${longB}`).slice(0, 64).join('')
    const { onSaveFreeLayout } = renderFreePanel({
      instances: [makeInstance(1, longA), makeInstance(2, longB)],
    })
    const rows = screen.getAllByTestId('sidebar-resource-row')
    const source = rows.find((row) => row.textContent?.includes(longA)) as HTMLElement
    const target = rows.find((row) => row.textContent?.includes(longB)) as HTMLElement
    fireEvent.dragStart(source, { dataTransfer: makeDataTransfer() })
    fireEvent.drop(target, { dataTransfer: freeInstanceTransfer(1) })
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalled())
    const saved = onSaveFreeLayout.mock.calls[0]?.[0] as SidebarFreeLayout
    expect(saved.root[0]).toMatchObject({ type: 'folder', name: expectedName })
    expect(Array.from(expectedName)).toHaveLength(64)
  })

  it('实例拖到另一实例上/下半区：显示插入线并在根列表 before/after 重排', async () => {
    const layout: SidebarFreeLayout = {
      version: 1,
      root: [
        { type: 'instance', instanceId: 7 },
        { type: 'instance', instanceId: 8 },
        { type: 'instance', instanceId: 9 },
      ],
    }
    const { onSaveFreeLayout } = renderFreePanel({ layout })
    const rows = screen.getAllByTestId('sidebar-resource-row')
    const source = rows.find((row) => row.textContent?.includes('mini-01')) as HTMLElement
    const target = rows.find((row) => row.textContent?.includes('lobby-01')) as HTMLElement
    mockRect(target, 0, 56)
    fireEvent.dragStart(source, { dataTransfer: makeDataTransfer() })
    firePointerDragEvent('dragover', target, { dataTransfer: freeInstanceTransfer(9), clientY: 5 })
    expect(target).toHaveAttribute('data-drop-pos', 'before')
    expect(within(target).getByTestId('free-drop-indicator-before')).toBeInTheDocument()
    firePointerDragEvent('drop', target, { dataTransfer: freeInstanceTransfer(9), clientY: 5 })
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalled())
    const saved = onSaveFreeLayout.mock.calls[0]?.[0] as SidebarFreeLayout
    expect(saved.root).toEqual([
      { type: 'instance', instanceId: 9 },
      { type: 'instance', instanceId: 7 },
      { type: 'instance', instanceId: 8 },
    ])
  })

  it('文件夹成员中间落点仅调整顺序，不从原目录移出或另建文件夹', async () => {
    const layout: SidebarFreeLayout = {
      version: 1,
      root: [{ type: 'folder', id: 'f1', name: '常用', items: [7, 8, 9], pinned: [] }],
    }
    const { onSaveFreeLayout } = renderFreePanel({ layout })
    const [target, , source] = screen.getAllByTestId('sidebar-resource-row')
    mockRect(target!, 0, 56)
    fireEvent.dragStart(source!, { dataTransfer: makeDataTransfer() })
    firePointerDragEvent('dragover', target!, { dataTransfer: freeInstanceTransfer(9), clientY: 24 })
    expect(target).toHaveAttribute('data-drop-pos', 'before')
    firePointerDragEvent('drop', target!, { dataTransfer: freeInstanceTransfer(9), clientY: 24 })
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalledOnce())
    expect(onSaveFreeLayout.mock.calls[0]?.[0].root).toMatchObject([{ id: 'f1', items: [9, 7, 8] }])
  })

  it('实例拖到文件夹行主体：高亮并追加进入该文件夹', async () => {
    const layout: SidebarFreeLayout = {
      version: 1,
      root: [{ type: 'folder', id: 'f1', name: '常用', items: [8], pinned: [] }],
    }
    const { onSaveFreeLayout } = renderFreePanel({
      layout,
      instances: [makeInstance(7, 'lobby-01'), makeInstance(8, 'survival-01')],
    })
    const source = screen
      .getAllByTestId('sidebar-resource-row')
      .find((row) => row.textContent?.includes('lobby-01')) as HTMLElement
    const folderRow = screen.getByTestId('sidebar-free-folder-row-f1')
    fireEvent.dragStart(source, { dataTransfer: makeDataTransfer() })
    fireEvent.dragOver(folderRow, { dataTransfer: freeInstanceTransfer(7) })
    expect(folderRow).toHaveAttribute('data-drop-pos', 'inside')
    expect(folderRow).toHaveAttribute('data-drop-target', 'true')
    fireEvent.drop(folderRow, { dataTransfer: freeInstanceTransfer(7) })
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalled())
    const saved = onSaveFreeLayout.mock.calls[0]?.[0] as SidebarFreeLayout
    expect(saved.root).toHaveLength(1)
    expect(saved.root[0]).toMatchObject({ type: 'folder', id: 'f1', items: [8, 7] })
    // 保存后本地布局更新：两行都在文件夹内，文件夹计数 2。
    expect(screen.getByTestId('sidebar-free-folder-count-f1')).toHaveTextContent('2')
  })

  it('文件夹拖到另一文件夹上半区：按落点 before 重排', async () => {
    const layout: SidebarFreeLayout = {
      version: 1,
      root: [
        { type: 'folder', id: 'f1', name: '甲', items: [], pinned: [] },
        { type: 'folder', id: 'f2', name: '乙', items: [], pinned: [] },
      ],
    }
    const { onSaveFreeLayout } = renderFreePanel({ layout, instances: [] })
    const source = screen.getByTestId('sidebar-free-folder-row-f2')
    const target = screen.getByTestId('sidebar-free-folder-row-f1')
    mockRect(target, 0, 28)
    fireEvent.dragStart(source, { dataTransfer: makeDataTransfer() })
    const dt = freeFolderTransfer('f2')
    firePointerDragEvent('dragover', target, { dataTransfer: dt, clientY: 4 })
    expect(target).toHaveAttribute('data-drop-pos', 'before')
    firePointerDragEvent('drop', target, { dataTransfer: dt, clientY: 4 })
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalled())
    const saved = onSaveFreeLayout.mock.calls[0]?.[0] as SidebarFreeLayout
    expect(saved.root.map((node) => (node.type === 'folder' ? node.id : node.instanceId))).toEqual([
      'f2',
      'f1',
    ])
  })

  it('文件夹拖到列表空白：不再移到根末尾（无操作）', async () => {
    const layout: SidebarFreeLayout = {
      version: 1,
      root: [
        { type: 'folder', id: 'f1', name: '甲', items: [], pinned: [] },
        { type: 'folder', id: 'f2', name: '乙', items: [], pinned: [] },
      ],
    }
    const { onSaveFreeLayout } = renderFreePanel({ layout, instances: [] })
    const list = screen
      .getByTestId('sidebar-resource-panel')
      .querySelector('[data-slot="sidebar-resource-list"]') as HTMLElement
    const f1Row = screen.getByTestId('sidebar-free-folder-row-f1')
    fireEvent.dragStart(f1Row, { dataTransfer: makeDataTransfer() })
    expect(screen.queryByTestId('sidebar-free-root-drop-hint')).toBeNull()
    const dt = freeFolderTransfer('f1')
    fireEvent.dragOver(list, { dataTransfer: dt })
    fireEvent.drop(list, { dataTransfer: dt })
    await new Promise((resolve) => setTimeout(resolve, 0))
    expect(onSaveFreeLayout).not.toHaveBeenCalled()
    // 顺序保持不变：f1 仍在 f2 前。
    expect(
      screen
        .getAllByTestId(/^sidebar-free-folder-row-/)
        .map((row) => row.getAttribute('data-testid')),
    ).toEqual(['sidebar-free-folder-row-f1', 'sidebar-free-folder-row-f2'])
  })

  it('自由模式普通实例拖到列表空白：移到根末尾并保存', async () => {
    const layout: SidebarFreeLayout = {
      version: 1,
      root: [
        { type: 'instance', instanceId: 7 },
        { type: 'instance', instanceId: 8 },
      ],
    }
    const { onSaveFreeLayout } = renderFreePanel({
      layout,
      instances: [makeInstance(7, 'lobby-01'), makeInstance(8, 'survival-01')],
    })
    const list = screen
      .getByTestId('sidebar-resource-panel')
      .querySelector('[data-slot="sidebar-resource-list"]') as HTMLElement
    const row = screen
      .getAllByTestId('sidebar-resource-row')
      .find((item) => item.textContent?.includes('lobby-01')) as HTMLElement
    fireEvent.dragStart(row, { dataTransfer: makeDataTransfer() })
    expect(screen.queryByTestId('sidebar-free-root-drop-hint')).toBeNull()
    const dt = freeInstanceTransfer(7)
    fireEvent.dragOver(list, { dataTransfer: dt })
    fireEvent.drop(list, { dataTransfer: dt })
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalled())
    const saved = onSaveFreeLayout.mock.calls[0]?.[0] as SidebarFreeLayout
    expect(saved.root).toEqual([
      { type: 'instance', instanceId: 8 },
      { type: 'instance', instanceId: 7 },
    ])
  })

  it('没有空间时不发送超限布局，显示原因且保留待创建的名称', async () => {
    const user = userEvent.setup()
    const root = Array.from({ length: 2000 }, (_, i) => ({ type: 'instance' as const, instanceId: 10000 + i }))
    const { onSaveFreeLayout, actions } = renderFreePanel({ layout: { version: 1, root } })
    await user.click(screen.getByTestId('sidebar-resource-new-folder'))
    await user.type(await screen.findByTestId('sidebar-free-folder-name-input'), '待创建')
    await user.click(screen.getByTestId('sidebar-free-folder-name-submit'))
    await waitFor(() => expect(actions.notify).toHaveBeenCalledWith('error', expect.stringContaining('上限')))
    expect(onSaveFreeLayout).not.toHaveBeenCalled()
    expect(screen.getByTestId('sidebar-free-folder-name-input')).toHaveValue('待创建')
  })

  it('根列表已有 2000 项时改名，保留窗口外节点且不写入当前窗口未编排的实例', async () => {
    const user = userEvent.setup()
    const hidden = Array.from({ length: 1999 }, (_, i) => ({ type: 'instance' as const, instanceId: 10000 + i }))
    const folder = { type: 'folder' as const, id: 'capacity', name: '常用', items: [12], pinned: [12] }
    const { onSaveFreeLayout } = renderFreePanel({
      layout: { version: 1, root: [folder, ...hidden] },
      instances: Array.from({ length: 100 }, (_, i) => makeInstance(i + 50, `server-${i}`)),
    })
    await user.click(await screen.findByTestId('sidebar-free-folder-more-capacity'))
    await waitForMenu()
    await user.click(screen.getByTestId('sidebar-free-folder-menu-rename'))
    const input = await screen.findByTestId('sidebar-free-folder-name-input')
    await user.clear(input)
    await user.type(input, '常用实例')
    await user.click(screen.getByTestId('sidebar-free-folder-name-submit'))
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalledTimes(1))
    const next = onSaveFreeLayout.mock.calls[0]![0]
    expect(next.root).toHaveLength(2000)
    expect(next.root[0]).toEqual({ ...folder, name: '常用实例' })
    expect(next.root.slice(1)).toEqual(hidden)
    expect(screen.getAllByTestId('sidebar-resource-row').length).toBeGreaterThan(0)
  })

  it('仅剩一个根位置时仍可创建文件夹，额外的可见实例不挤占最后的位置', async () => {
    const user = userEvent.setup()
    const hidden = Array.from({ length: 1999 }, (_, i) => ({ type: 'instance' as const, instanceId: 10000 + i }))
    const { onSaveFreeLayout } = renderFreePanel({ layout: { version: 1, root: hidden } })
    await user.click(screen.getByTestId('sidebar-resource-new-folder'))
    await user.type(await screen.findByTestId('sidebar-free-folder-name-input'), '最后一组')
    await user.click(screen.getByTestId('sidebar-free-folder-name-submit'))
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalledTimes(1))
    const { root } = onSaveFreeLayout.mock.calls[0]![0]
    expect(root).toHaveLength(2000)
    expect(root.slice(0, -1)).toEqual(hidden)
    expect(root.at(-1)).toMatchObject({ type: 'folder', name: '最后一组' })
  })

  it('文件夹写入失败保留输入，用户可在原对话框中重试', async () => {
    const user = userEvent.setup()
    const { onSaveFreeLayout } = renderFreePanel({})
    onSaveFreeLayout.mockRejectedValueOnce(new Error('save failed'))
    await user.click(screen.getByTestId('sidebar-resource-new-folder'))
    await user.type(await screen.findByTestId('sidebar-free-folder-name-input'), '原输入')
    await user.click(screen.getByTestId('sidebar-free-folder-name-submit'))
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalledTimes(1))
    expect(screen.getByTestId('sidebar-free-folder-name-input')).toHaveValue('原输入')
    await user.click(screen.getByTestId('sidebar-free-folder-name-submit'))
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalledTimes(2))
    expect(await screen.findByText('原输入')).toBeVisible()
  })

  it('新建/重命名/解散文件夹：通过对话框与菜单操作并保存完整布局', async () => {
    const user = userEvent.setup()
    const { onSaveFreeLayout } = renderFreePanel({
      instances: [makeInstance(7, 'lobby-01')],
    })
    await user.click(screen.getByTestId('sidebar-resource-new-folder'))
    const input = await screen.findByTestId('sidebar-free-folder-name-input')
    await user.type(input, '我的文件夹')
    await user.click(screen.getByTestId('sidebar-free-folder-name-submit'))
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalledTimes(1))
    const first = onSaveFreeLayout.mock.calls[0]?.[0] as SidebarFreeLayout
    const created = first.root.find((node) => node.type === 'folder')
    expect(created).toMatchObject({ type: 'folder', name: '我的文件夹', items: [], pinned: [] })
    // 当前可见但未纳入布局的实例被纳入保存，不丢已有条目。
    expect(first.root).toContainEqual({ type: 'instance', instanceId: 7 })
    const folderId = created && created.type === 'folder' ? created.id : ''

    await user.click(await screen.findByTestId(`sidebar-free-folder-more-${folderId}`))
    await waitForMenu()
    await user.click(screen.getByTestId('sidebar-free-folder-menu-rename'))
    const renameInput = await screen.findByTestId('sidebar-free-folder-name-input')
    await user.clear(renameInput)
    await user.type(renameInput, '改名了')
    await user.click(screen.getByTestId('sidebar-free-folder-name-submit'))
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalledTimes(2))
    const second = onSaveFreeLayout.mock.calls[1]?.[0] as SidebarFreeLayout
    expect(second.root.find((node) => node.type === 'folder')).toMatchObject({
      id: folderId,
      name: '改名了',
    })
    expect(await screen.findByText('改名了')).toBeInTheDocument()

    await user.click(screen.getByTestId(`sidebar-free-folder-more-${folderId}`))
    await waitForMenu()
    await user.click(screen.getByTestId('sidebar-free-folder-menu-dissolve'))
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalledTimes(3))
    const third = onSaveFreeLayout.mock.calls[2]?.[0] as SidebarFreeLayout
    expect(third.root.some((node) => node.type === 'folder')).toBe(false)
    expect(third.root).toContainEqual({ type: 'instance', instanceId: 7 })
    await waitFor(() => expect(screen.queryByTestId(`sidebar-free-folder-row-${folderId}`)).toBeNull())
  })

  it('解散文件夹：成员按顺序回落到根原位置', async () => {
    const user = userEvent.setup()
    const layout: SidebarFreeLayout = {
      version: 1,
      root: [
        { type: 'instance', instanceId: 9 },
        { type: 'folder', id: 'f1', name: '甲', items: [7, 8], pinned: [8] },
      ],
    }
    const { onSaveFreeLayout } = renderFreePanel({ layout })
    await user.click(screen.getByTestId('sidebar-free-folder-more-f1'))
    await waitForMenu()
    await user.click(screen.getByTestId('sidebar-free-folder-menu-dissolve'))
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalled())
    const saved = onSaveFreeLayout.mock.calls[0]?.[0] as SidebarFreeLayout
    expect(saved.root).toEqual([
      { type: 'instance', instanceId: 9 },
      { type: 'instance', instanceId: 7 },
      { type: 'instance', instanceId: 8 },
    ])
  })

  it('拖实例到文件夹内置顶头：移入文件夹并置顶，随后可从菜单取消置顶', async () => {
    const user = userEvent.setup()
    const layout: SidebarFreeLayout = {
      version: 1,
      root: [{ type: 'folder', id: 'f1', name: '常用', items: [8], pinned: [] }],
    }
    const { onSaveFreeLayout } = renderFreePanel({ layout })
    const source = screen
      .getAllByTestId('sidebar-resource-row')
      .find((row) => row.textContent?.includes('lobby-01')) as HTMLElement
    fireEvent.dragStart(source, { dataTransfer: makeDataTransfer() })
    const head = await screen.findByTestId('free-folder-pin-head-f1')
    fireEvent.dragOver(head, { dataTransfer: freeInstanceTransfer(7) })
    expect(head).toHaveAttribute('data-drop-target', 'true')
    fireEvent.drop(head, { dataTransfer: freeInstanceTransfer(7) })
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalled())
    const saved = onSaveFreeLayout.mock.calls[0]?.[0] as SidebarFreeLayout
    expect(saved.root[0]).toMatchObject({ type: 'folder', id: 'f1', items: [8, 7], pinned: [7] })
    const pinRow = await screen.findByTestId('sidebar-free-folder-pin-row')
    expect(within(pinRow).getByTestId('sidebar-folder-pin-mark')).toBeInTheDocument()
    const pinHead = screen.getByTestId('free-folder-pin-head-f1')
    expect(pinHead.textContent).toBe('')
    expect(pinHead.querySelector('[data-slot="folder-pin-divider"]')).not.toBeNull()
    // 置顶成员行在分隔线上方、普通成员行在下方。
    const normalRow8 = screen
      .getAllByTestId('sidebar-resource-row')
      .find((row) => row.textContent?.includes('survival-01')) as HTMLElement
    expect(
      pinRow.compareDocumentPosition(pinHead) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
    expect(
      pinHead.compareDocumentPosition(normalRow8) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()

    await user.click(within(pinRow).getByTestId('sidebar-resource-more'))
    const menu = await waitForMenu()
    expect(within(menu).getByTestId('sidebar-row-menu-folder-pin')).toHaveTextContent('取消文件夹置顶')
    await user.click(within(menu).getByTestId('sidebar-row-menu-folder-pin'))
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalledTimes(2))
    const saved2 = onSaveFreeLayout.mock.calls[1]?.[0] as SidebarFreeLayout
    expect(saved2.root[0]).toMatchObject({ type: 'folder', id: 'f1', items: [8, 7], pinned: [] })
  })

  it('文件夹内置顶行拖出到根列表空白：移到根末尾并取消置顶', async () => {
    const layout: SidebarFreeLayout = {
      version: 1,
      root: [{ type: 'folder', id: 'f1', name: '常用', items: [7, 8], pinned: [7] }],
    }
    const { onSaveFreeLayout } = renderFreePanel({
      layout,
      instances: [makeInstance(7, 'lobby-01'), makeInstance(8, 'survival-01')],
    })
    const pinRow = await screen.findByTestId('sidebar-free-folder-pin-row')
    const startDt = makeDataTransfer()
    fireEvent.dragStart(pinRow, { dataTransfer: startDt })
    expect(JSON.parse(startDt.getData(FREE_LAYOUT_MIME))).toEqual({ kind: 'instance', instanceId: 7 })
    expect(startDt.getData(SERVER_DRAG_MIME)).toBe('7')
    expect(startDt.getData(PIN_SCOPE_DRAG_MIME)).toBe('folder:f1')
    const list = screen
      .getByTestId('sidebar-resource-panel')
      .querySelector('[data-slot="sidebar-resource-list"]') as HTMLElement
    expect(screen.queryByTestId('sidebar-free-root-drop-hint')).toBeNull()
    fireEvent.drop(list, {
      dataTransfer: freeInstanceTransfer(7, { [PIN_SCOPE_DRAG_MIME]: 'folder:f1' }),
    })
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalled())
    const saved = onSaveFreeLayout.mock.calls[0]?.[0] as SidebarFreeLayout
    expect(saved.root).toEqual([
      { type: 'folder', id: 'f1', name: '常用', items: [8], pinned: [] },
      { type: 'instance', instanceId: 7 },
    ])
    await waitFor(() => expect(screen.queryByTestId('sidebar-free-folder-pin-row')).toBeNull())
  })

  it('自由模式文件夹内选中项高亮，非选中行无 data-selected', () => {
    const layout: SidebarFreeLayout = {
      version: 1,
      root: [{ type: 'folder', id: 'f1', name: '常用', items: [7, 8], pinned: [] }],
    }
    renderFreePanel({
      layout,
      instances: [makeInstance(7, 'lobby-01'), makeInstance(8, 'survival-01')],
      activeInstanceId: 7,
    })
    const rows = screen.getAllByTestId('sidebar-resource-row')
    const selected = rows.find((row) => row.textContent?.includes('lobby-01')) as HTMLElement
    const other = rows.find((row) => row.textContent?.includes('survival-01')) as HTMLElement
    expect(selected).toHaveAttribute('data-selected', 'true')
    expect(selected.className).toContain('bg-primary/10')
    expect(selected.querySelector('[data-slot="sidebar-row-selected-bar"]')).not.toBeNull()
    expect(other).not.toHaveAttribute('data-selected')
  })

  it('全局置顶行选中高亮，普通行不选中', () => {
    localStorage.setItem(FAVORITES_KEY, JSON.stringify([favoriteSeed(8, 'survival-01')]))
    renderPanel({
      activeInstanceId: 8,
      instances: [makeInstance(7, 'lobby-01'), makeInstance(8, 'survival-01')],
    })
    const pinnedRow = screen.getByTestId('sidebar-pinned-row')
    expect(pinnedRow).toHaveAttribute('data-selected', 'true')
    expect(pinnedRow.className).toContain('bg-primary/10')
    expect(pinnedRow.querySelector('[data-slot="sidebar-row-selected-bar"]')).not.toBeNull()
    const normal = screen.getByTestId('sidebar-resource-row')
    expect(normal).not.toHaveAttribute('data-selected')
  })

  it('全局置顶区在自由模式仍可拖入置顶；拖回列表空白取消全局置顶', async () => {
    const actions = makeActions()
    renderFreePanel({ actions })
    const row = screen.getAllByTestId('sidebar-resource-row')[0] as HTMLElement
    fireEvent.dragStart(row, { dataTransfer: makeDataTransfer() })
    const zone = screen.getByTestId('sidebar-pinned-zone')
    const dt = serverTransfer(7)
    fireEvent.dragOver(zone, { dataTransfer: dt })
    expect(zone).toHaveAttribute('data-active', 'true')
    fireEvent.drop(zone, { dataTransfer: dt })
    await waitFor(() =>
      expect(JSON.parse(localStorage.getItem(FAVORITES_KEY) ?? '[]')).toHaveLength(1),
    )
    expect(actions.notify).toHaveBeenCalledWith('success', '已全局置顶')
    const pinned = await screen.findByTestId('sidebar-pinned-row')
    fireEvent.dragStart(pinned, { dataTransfer: makeDataTransfer() })
    const list = screen
      .getByTestId('sidebar-resource-panel')
      .querySelector('[data-slot="sidebar-resource-list"]') as HTMLElement
    fireEvent.drop(list, { dataTransfer: serverTransfer(7, 'global') })
    await waitFor(() =>
      expect(JSON.parse(localStorage.getItem(FAVORITES_KEY) ?? '[]')).toHaveLength(0),
    )
    expect(actions.notify).toHaveBeenCalledWith('success', '已取消全局置顶')
  })
})

describe('SidebarResourcePanel 当前选中高亮', () => {
  it('按节点模式选中实例高亮，非选中行无 data-selected', () => {
    renderPanel({
      activeInstanceId: 7,
      instances: [makeInstance(7, 'lobby-01'), makeInstance(8, 'survival-01')],
    })
    const rows = screen.getAllByTestId('sidebar-resource-row')
    const selected = rows.find((row) => row.textContent?.includes('lobby-01')) as HTMLElement
    const other = rows.find((row) => row.textContent?.includes('survival-01')) as HTMLElement
    expect(selected).toHaveAttribute('data-selected', 'true')
    expect(selected.className).toContain('bg-primary/10')
    expect(selected.className).toContain('h-[56px]')
    expect(selected.querySelector('[data-slot="sidebar-row-selected-bar"]')).not.toBeNull()
    expect(other).not.toHaveAttribute('data-selected')
  })
})

describe('SidebarResourcePanel 自由模式文件夹菜单', () => {
  beforeEach(() => {
    localStorage.setItem('jm.sidebar.groupMode', 'free')
  })

  it('右键与更多菜单同源：置顶/取消置顶文件夹、重命名、解散文件夹', async () => {
    const user = userEvent.setup()
    const layout: SidebarFreeLayout = {
      version: 1,
      root: [
        { type: 'folder', id: 'f2', name: '乙', items: [], pinned: [] },
        { type: 'folder', id: 'f1', name: '甲', items: [], pinned: [] },
      ],
    }
    const { onSaveFreeLayout, actions } = renderFreePanel({ layout, instances: [] })
    const row = () => screen.getByTestId('sidebar-free-folder-row-f1')

    fireEvent.contextMenu(row())
    const menu = await waitForMenu()
    expect(within(menu).getByTestId('sidebar-free-folder-menu-rename')).toHaveTextContent('重命名文件夹')
    expect(within(menu).getByTestId('sidebar-free-folder-menu-pin')).toHaveTextContent('置顶文件夹')
    expect(within(menu).getByTestId('sidebar-free-folder-menu-dissolve')).toHaveTextContent('解散文件夹')
    await user.click(within(menu).getByTestId('sidebar-free-folder-menu-pin'))
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalledTimes(1))
    const pinned = onSaveFreeLayout.mock.calls[0]?.[0] as SidebarFreeLayout
    expect(pinned.root.map((node) => (node.type === 'folder' ? node.id : node.instanceId))).toEqual([
      'f1',
      'f2',
    ])
    expect(pinned.root[0]).toMatchObject({ type: 'folder', id: 'f1', folderPinned: true })
    expect(actions.notify).toHaveBeenCalledWith('success', '已置顶文件夹')

    await user.click(screen.getByTestId('sidebar-free-folder-more-f1'))
    const menu2 = await waitForMenu()
    expect(within(menu2).getByTestId('sidebar-free-folder-menu-rename')).toBeInTheDocument()
    expect(within(menu2).getByTestId('sidebar-free-folder-menu-pin')).toHaveTextContent('取消置顶文件夹')
    expect(within(menu2).getByTestId('sidebar-free-folder-menu-dissolve')).toBeInTheDocument()
    await user.click(within(menu2).getByTestId('sidebar-free-folder-menu-pin'))
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalledTimes(2))
    const unpinned = onSaveFreeLayout.mock.calls[1]?.[0] as SidebarFreeLayout
    expect(unpinned.root[0]).toMatchObject({ type: 'folder', id: 'f1', folderPinned: false })
    expect(actions.notify).toHaveBeenCalledWith('success', '已取消置顶文件夹')

    fireEvent.contextMenu(row())
    const menu3 = await waitForMenu()
    await user.click(within(menu3).getByTestId('sidebar-free-folder-menu-rename'))
    const input = await screen.findByTestId('sidebar-free-folder-name-input')
    await user.clear(input)
    await user.type(input, '甲改')
    await user.click(screen.getByTestId('sidebar-free-folder-name-submit'))
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalledTimes(3))
    const renamed = onSaveFreeLayout.mock.calls[2]?.[0] as SidebarFreeLayout
    expect(renamed.root[0]).toMatchObject({ type: 'folder', id: 'f1', name: '甲改' })

    fireEvent.contextMenu(row())
    const menu4 = await waitForMenu()
    await user.click(within(menu4).getByTestId('sidebar-free-folder-menu-dissolve'))
    await waitFor(() => expect(onSaveFreeLayout).toHaveBeenCalledTimes(4))
    const dissolved = onSaveFreeLayout.mock.calls[3]?.[0] as SidebarFreeLayout
    expect(dissolved.root.map((node) => (node.type === 'folder' ? node.id : node.instanceId))).toEqual([
      'f2',
    ])
    expect(actions.notify).toHaveBeenCalledWith('success', '文件夹已解散')
  })
})

describe('侧栏个人布局持久化与操作门控', () => {
  it.each(['搭建中', '导入中', '克隆中'])('%s的实例不可启动', async (stage) => {
    renderPanel({ instances: [makeInstance(7, 'lobby-01', { status: 'STOPPED', statusReason: stage + '：请等待' })] })
    fireEvent.contextMenu(screen.getByTestId('sidebar-resource-row'))
    expect(within(await waitForMenu()).getByTestId('sidebar-row-menu-start')).toHaveAttribute('data-disabled')
  })

  it('确认启动期间实例进入导入状态，确认时重新检查', async () => {
    const user = userEvent.setup()
    const { actions, props } = panelProps()
    const stopped = makeInstance(7, 'lobby-01', { status: 'STOPPED' })
    let update: (next: InstanceInfo) => void
    function LivePanel() {
      const [instance, setInstance] = useState(stopped)
      useEffect(() => { update = setInstance }, [])
      return <SidebarResourcePanel {...props} instances={[instance]} />
    }
    renderWithProviders(<LivePanel />)
    fireEvent.contextMenu(screen.getByTestId('sidebar-resource-row'))
    await user.click(within(await waitForMenu()).getByTestId('sidebar-row-menu-start'))
    const dialog = await screen.findByRole('dialog')
    act(() => update({ ...stopped, statusReason: '导入中：请等待' }))
    await user.click(within(dialog).getByRole('button', { name: '启动' }))
    expect(actions.onStartInstance).not.toHaveBeenCalled()
  })

  it('首次读取失败前后都不能用空布局覆盖，允许显式重试', async () => {
    const user = userEvent.setup()
    localStorage.setItem('jm.sidebar.groupMode', 'free')
    const retry = vi.fn()
    const save = vi.fn()
    const { props } = panelProps({ onSaveFreeLayout: save })
    function LoadingPanel() {
      const [failed, setFailed] = useState(false)
      return (
        <>
          <button onClick={() => setFailed(true)}>模拟失败</button>
          <SidebarResourcePanel {...props} onRetryFreeLayout={failed ? retry : undefined} />
        </>
      )
    }
    renderWithProviders(<LoadingPanel />)
    expect(screen.getByTestId('sidebar-resource-new-folder')).toBeDisabled()
    await user.click(screen.getByText('模拟失败'))
    expect(screen.getByTestId('sidebar-resource-new-folder')).toBeDisabled()
    await user.click(screen.getByRole('button', { name: '重试' }))
    expect(retry).toHaveBeenCalledOnce()
    expect(save).not.toHaveBeenCalled()
  })

  it('个人布局还未加载时，默认模式下拖动聚合也不会写入', async () => {
    const save = vi.fn()
    renderPanel({ instances: [makeInstance(7, 'lobby'), makeInstance(8, 'survival')], onSaveFreeLayout: save })
    const [first, second] = screen.getAllByTestId('sidebar-resource-row')
    fireEvent.dragStart(first, { dataTransfer: makeDataTransfer() })
    fireEvent.drop(second, { dataTransfer: serverTransfer(7) })
    expect(save).not.toHaveBeenCalled()
    expect(localStorage.getItem('jm.sidebar.groupMode')).toBeNull()
  })

  it('聚合保存失败时保留两侧的收藏、组内置顶和原展示模式', async () => {
    const favorites = [favoriteSeed(8, 'survival-01')]
    const pins = { '110': [7, 8] }
    localStorage.setItem(FAVORITES_KEY, JSON.stringify(favorites))
    localStorage.setItem(FOLDER_PINS_KEY, JSON.stringify(pins))
    const save = vi.fn().mockRejectedValue(new Error('模拟保存失败'))
    const { actions } = renderPanel({
      instances: [makeInstance(7, 'lobby-01'), makeInstance(8, 'survival-01')],
      freeLayout: { version: 1, root: [] },
      onSaveFreeLayout: save,
    })
    const source = screen.getByTestId('sidebar-resource-row')
    const target = screen.getByTestId('sidebar-pinned-row')
    fireEvent.dragStart(source, { dataTransfer: makeDataTransfer() })
    fireEvent.dragOver(target, { dataTransfer: serverTransfer(7) })
    fireEvent.drop(target, { dataTransfer: serverTransfer(7) })
    await waitFor(() => expect(actions.notify).toHaveBeenCalledWith('error', expect.any(String)))
    expect(save).toHaveBeenCalledOnce()
    expect(JSON.parse(localStorage.getItem(FAVORITES_KEY) ?? '[]')).toEqual(favorites)
    expect(JSON.parse(localStorage.getItem(FOLDER_PINS_KEY) ?? '{}')).toEqual(pins)
    expect(localStorage.getItem('jm.sidebar.groupMode')).toBeNull()
  })
})

describe('运维侧栏文件夹导航', () => {
  const instances = [
    makeInstance(7, 'zone-10', { serverPort: 25001 }),
    makeInstance(8, 'zone-2', { serverPort: 25002 }),
    makeInstance(9, 'outside'),
  ]
  const groupTree = [
    makeGroup(1, 'network', null),
    makeGroup(2, 'region', 1),
    makeGroup(3, 'survival', 2, [7, 8]),
  ]
  beforeEach(() => localStorage.setItem('jm.sidebar.groupMode', 'groupTree'))

  it('目录内自然排序，保留未分组实例，叶子文件夹可折叠', async () => {
    const user = userEvent.setup()
    const { actions } = renderPanel({ instances, groupTree })
    const names = () => screen.getAllByTestId('sidebar-resource-row')
      .map(row => within(row).getByText(/^(outside|zone-\d+)$/).textContent)
    expect(names()).toEqual(['zone-2', 'zone-10', 'outside'])
    await user.click(screen.getByRole('button', { name: '筛选与排序' }))
    await user.click(await screen.findByRole('menuitemradio', { name: '按端口' }))
    expect(names()).toEqual(['zone-10', 'zone-2', 'outside'])
    expect(screen.getByText(':25001')).toBeVisible()
    expect(localStorage.getItem('jm.sidebar.sortMode')).toBe('port')
    await user.click(screen.getByText('survival'))
    expect(actions.onToggleGroupCollapsed).toHaveBeenCalledWith('igroup:3')
  })

  it('可以单独打开深层目录、逐级返回或跳到根，浏览不改组织关系', async () => {
    const user = userEvent.setup()
    const { actions } = renderPanel({ instances, groupTree })
    await user.click(screen.getByRole('button', { name: '进入文件夹 survival' }))
    expect(screen.getByText('zone-2')).toBeVisible()
    expect(screen.queryByText('outside')).not.toBeInTheDocument()
    expect(screen.queryByTestId('sidebar-group-row-1')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: '返回上级' }))
    expect(screen.getByTestId('sidebar-group-row-3')).toBeVisible()
    await user.click(screen.getByRole('button', { name: '切换目录' }))
    await user.click(await screen.findByRole('menuitem', { name: '根目录' }))
    expect(screen.getByText('outside')).toBeVisible()
    expect(actions.onToggleGroupCollapsed).not.toHaveBeenCalled()
  })

  it.each(['pending', 'failed'] as const)('组树 %s 时不会把所有服务器当作未分组，也不能误建根目录', groupState => {
    renderPanel({ instances, groupTree: [], groupState })
    expect(screen.queryByText('未分组')).not.toBeInTheDocument()
    expect(screen.queryByText('zone-2')).not.toBeInTheDocument()
    expect(screen.getByTestId('sidebar-resource-new-group')).toBeDisabled()
  })

  it('窗口之外有成员时显示实际数量，点击目录直接进入，状态过滤不显示未命中的文件夹', async () => {
    const user = userEvent.setup()
    const onChange = vi.fn()
    renderPanel({
      instances: [instances[2]!], loadedCount: 1, totalCount: 101,
      groupTree, folderFocus: { id: null, onChange },
    })
    const folder = screen.getByTestId('sidebar-group-row-3')
    expect(within(folder).getByText('2')).toBeVisible()
    await user.click(within(folder).getByText('survival'))
    expect(onChange).toHaveBeenCalledWith(3)
    await user.click(screen.getByRole('button', { name: '筛选与排序' }))
    await user.click(await screen.findByRole('menuitemcheckbox', { name: '异常' }))
    expect(screen.queryByTestId('sidebar-group-row-3')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: '清除状态筛选' }))
    expect(screen.getByTestId('sidebar-group-row-3')).toBeVisible()
  })

  it('搜索直接显示折叠目录内的匹配实例，清空后恢复折叠态', async () => {
    const user = userEvent.setup()
    const { props } = panelProps({ instances, groupTree, actions: makeActions({ collapsedGroups: { 'igroup:1': true } }) })
    function SearchPanel() {
      const [q, setQ] = useState('zone-2')
      return <SidebarResourcePanel {...props} instances={instances.filter(i => i.name.includes(q))} query={q} onQueryChange={setQ} />
    }
    renderWithProviders(<SearchPanel />)
    expect(screen.getByText('zone-2')).toBeVisible()
    expect(screen.queryByText('network')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: '清空搜索' }))
    expect(screen.getByTestId('sidebar-group-row-1')).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByText('zone-2')).not.toBeInTheDocument()
  })
})

describe('侧栏实例运行状态', () => {
  it.each([
    ['RUNNING', '运行中'],
    ['STOPPED', '已关机'],
    ['STARTING', '开机中'],
    ['STOPPING', '关机中'],
    ['CRASHED', '已崩溃'],
    ['DAMAGED', '已损毁'],
    ['UNRECOGNIZED', '状态未知'],
  ])('%s 始终有文字提示，不依赖悬停', (status, text) => {
    renderPanel({ instances: [makeInstance(7, 'example-1', { status })] })
    const card = within(screen.getByTestId('sidebar-resource-row'))
    expect(card.getByTestId('sidebar-instance-status')).toHaveTextContent(text)
    if (status !== 'RUNNING') {
      expect(card.queryByText('暂无实时指标')).toBeNull()
      expect(card.getByTestId('sidebar-row-metrics')).toHaveTextContent('25572')
    }
  })

  it('当前筛选只命中置顶卡片时不重复显示空结果', async () => {
    const user = userEvent.setup()
    localStorage.setItem(FAVORITES_KEY, JSON.stringify([favoriteSeed(7, 'lobby-01')]))
    renderPanel()
    await user.click(screen.getByRole('button', { name: '筛选与排序' }))
    await user.click(await screen.findByRole('menuitemcheckbox', { name: '运行中' }))
    expect(screen.getByTestId('sidebar-pinned-row')).toBeVisible()
    expect(screen.queryByText('没有匹配的服务器')).not.toBeInTheDocument()
  })

  it('已确认停止时不再显示残留的待核对状态', () => {
    renderPanel({ instances: [makeInstance(7, 'stopped', {
      status: 'STOPPED', statusReason: '操作结果待确认，等待心跳',
      lifecycle: { business: 'exited', wrapper: 'exited', connected: false, autoRestart: false, checkedAtMs: 1, confirmedAtMs: 1 },
    })] })
    const row = screen.getByTestId('sidebar-resource-row')
    expect(row).toHaveTextContent('已关机')
    expect(row).not.toHaveTextContent('待确认')
  })

  it('节点失联时标明最后的进程状态，不能继续展示旧人数', () => {
    renderPanel({
      instances: [makeInstance(7, 'offline-1', { status: 'CRASHED' })],
      nodes: nodes.map(node => ({ ...node, status: 0 })),
    })
    const row = within(screen.getByTestId('sidebar-resource-row'))
    expect(row.getByTestId('sidebar-instance-status')).toHaveTextContent('节点离线')
    expect(row.getByTestId('sidebar-row-metrics')).toHaveTextContent('上次状态 · 已崩溃')
  })

  it('损毁和普通关机不混淆，悬停卡和筛选保持一致', async () => {
    const user = userEvent.setup()
    renderPanel({ instances: [
      makeInstance(7, 'broken', { status: 'DAMAGED', statusReason: '服务端文件缺失' }),
      makeInstance(8, 'rest', { status: 'STOPPED' }),
    ] })
    await user.click(screen.getByRole('button', { name: '筛选与排序' }))
    await user.click(await screen.findByRole('menuitemcheckbox', { name: '异常' }))
    expect(screen.queryByText('rest')).toBeNull()
    expect(screen.getByText('服务端文件缺失')).toBeVisible()
    await user.hover(screen.getByText('broken'))
    expect(await screen.findByTestId('sidebar-resource-peek')).toHaveTextContent('已损毁')
  })

  it('窗口外置顶只展示上次记录，也不请求实时指标', () => {
    localStorage.setItem(FAVORITES_KEY, JSON.stringify([{ ...favoriteSeed(88, 'archive'), status: 'CRASHED' }]))
    renderPanel()
    const pinned = within(screen.getByTestId('sidebar-pinned-row'))
    expect(pinned.getByTestId('sidebar-instance-status')).toHaveTextContent('已崩溃')
    expect(pinned.getByText('上次记录')).toBeVisible()
    expect(pinned.queryByText('暂无实时指标')).toBeNull()
  })
})
