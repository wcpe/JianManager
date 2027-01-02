import { useCallback, useEffect, useMemo, useState } from 'react'
import { Link, useLocation, useNavigate } from 'react-router'
import { toast } from 'sonner'
import type { WorkspaceSidebarProps } from '@/components/views/console/WorkspaceSidebar'
import { WorkspaceSidebar as WorkspaceSidebarView } from '@/components/views/console/WorkspaceSidebar'
import {
  SidebarResourcePanel,
  type SidebarResourceActions,
} from '@/components/views/console/SidebarResourcePanel'
import {
  useInstanceAggregate,
  useInstanceSearch,
  useRestartInstance,
  useStartInstance,
  useStopInstance,
  useUpdateInstance,
} from '@/api/instances'
import {
  useAddInstanceGroupMembers,
  useCreateInstanceGroup,
  useDeleteInstanceGroup,
  useInstanceGroups,
  useMergeInstanceGroups,
  useRemoveInstanceGroupMembers,
  useUpdateInstanceGroup,
} from '@/api/instanceGroups'
import { useNodes, type NodeInfo } from '@/api/nodes'
import { useSaveSidebarFreeLayout, useSidebarFreeLayout } from '@/api/sidebarFreeLayout'
import { useTopology } from '@/api/topology'
import { useConsoleStore } from '@/stores/console'
import { clampSidebarWidth } from '@/lib/console/sidebar-layout'
import { usePermissionsStore } from '@/stores/permissions'
import { useThemeStore } from '@/stores/theme'
import { useDebounced } from '@/lib/hooks/use-debounced'
import { usePhoneScreen } from '@/lib/hooks/use-narrow-workspace'
import { recordRecentServer, type StorableInstance } from '@/lib/console/server-selection'
import { firstNetworkByInstance } from '@/lib/console/sidebar-sections'
import { useAuthStore } from '@/stores/auth'
import { layoutKey, readLayout } from '@/lib/instances/instance-layout'
import { buildInstanceConsolePath } from '@/lib/instances/instance-tab-preferences'
import { activeInstanceIdFromPath } from '@/lib/console/workspace-navigation'
import { useWorkspaceNavigation } from './use-workspace-navigation'
import i18n, { changeLanguage } from '@/i18n'

/** 
 * 资源面板的实例窗口上限。
 * 侧栏是**有界窗口**（服务端 `q` 搜索 + 截断提示），不是千级全量列举；
 * 千级浏览在 `/instances` 页（虚拟化 + 无限分页）里做。
 */
const RESOURCE_PANEL_INSTANCE_LIMIT = 100

/** 资源搜索防抖（键入落定后才下发服务端 q）。 */
const RESOURCE_SEARCH_DEBOUNCE_MS = 300

/** 
 * 工作区侧栏的应用接线层。
 *
 * 视图本体是受控视图（见 components/views）；本层注入：折叠态与权限快照（store）、工作区解析与当前路径
 * （路由）、资源面板数据（节点 / 聚合计数 / 实例搜索窗口 / 拓扑成员映射）与资源面板组件本身。
 * 保留同路径的默认导出与零 props，调用点无需改动。
 */
export default function WorkspaceSidebar() {
  // 手机只在运维抽屉切到服务器时挂载资源面板，避免隐藏侧栏重复请求与监听快捷键。
  return usePhoneScreen() ? null : <DesktopWorkspaceSidebar />
}

function DesktopWorkspaceSidebar() {
  const { activeWorkspace } = useWorkspaceNavigation()
  const collapsed = useConsoleStore((s) => s.sidebarCollapsed)
  const toggleSidebar = useConsoleStore((s) => s.toggleSidebar)
  const sidebarWidth = useConsoleStore((s) => s.sidebarWidth)
  const setSidebarWidth = useConsoleStore((s) => s.setSidebarWidth)
  // 把持久/键盘调整后的宽度同步到外壳 CSS 变量（顶栏品牌列读同一变量）。
  // 拖动过程中视图已实时写 DOM，这里只在挂载与 store 提交后对齐一次。
  useEffect(() => {
    const shell = document.querySelector('[data-slot="console-shell"]') as HTMLElement | null
    shell?.style.setProperty('--sidebar-expanded-width', `${clampSidebarWidth(sidebarWidth)}px`)
  }, [sidebarWidth])
  const { pathname } = useLocation()
  const navigate = useNavigate()

  const permNodes = usePermissionsStore((s) => s.nodes)
  const permAdmin = usePermissionsStore((s) => s.isPlatformAdmin)
  const permLoaded = usePermissionsStore((s) => s.loaded)
  // 底部偏好块的主题切换：与 ThemeSwitcher 接线层同一数据源。
  const colorTheme = useThemeStore((s) => s.colorTheme)
  const setColorTheme = useThemeStore((s) => s.setColorTheme)
  const themeMode = useThemeStore((s) => s.theme)
  const setThemeMode = useThemeStore((s) => s.setTheme)

  const { data: aggregate } = useInstanceAggregate()
  const { data: nodes } = useNodes()
  const renderResourcePanel = useCallback(() => <WorkspaceSidebarResources nodes={nodes} />, [nodes])

  // 注入面保持引用稳定，避免视图每次渲染都重建元素树。
  // 链接激活态：`end` 为真时精确匹配（根路径等），否则前缀匹配——与视图的 end 判定一致。
  const renderLink = useCallback<WorkspaceSidebarProps['renderLink']>(
    ({ to, end, className, ariaCurrent, ariaLabel, title, children }) => {
      const active = end ? pathname === to : pathname === to || pathname.startsWith(to + '/')
      return (
        <Link
          to={to}
          className={typeof className === 'function' ? className(active) : className}
          aria-current={ariaCurrent}
          aria-label={ariaLabel}
          title={title}
        >
          {children}
        </Link>
      )
    },
    // 路径变化时重建，保证回调式 class 拿到最新激活态。
    [pathname],
  )
  const onNavigate = useCallback((to: string) => navigate(to), [navigate])

  return (
    <WorkspaceSidebarView
      collapsed={collapsed}
      activeWorkspace={activeWorkspace}
      data={{
        instanceTotal: aggregate?.total,
        nodes,
      }}
      permissions={{ nodes: permNodes, isPlatformAdmin: permAdmin, loaded: permLoaded }}
      pathname={pathname}
      renderLink={renderLink}
      onNavigate={onNavigate}
      renderResourcePanel={renderResourcePanel}
      themeSwitcher={{
        colorTheme,
        theme: themeMode,
        onColorThemeChange: setColorTheme,
        onThemeChange: setThemeMode,
      }}
      // 语言切换：与 `/settings` 的「外观」共用同一个 `changeLanguage`（写 localStorage +
      // 改 `<html lang>` + 切 i18n），不另造一份状态。
      language={{ current: i18n.language, onChange: (lng) => changeLanguage(lng as 'zh' | 'en') }}
      // 底部折叠/展开开关：顶栏那个在折叠态会卸载，这里必须是常驻出口。
      onToggleSidebar={toggleSidebar}
      // 侧栏宽度受控：store 持久化，拖动结束/键盘调整时提交。
      sidebarWidth={sidebarWidth}
      onSidebarWidthChange={setSidebarWidth}
    />
  )
}

/** 桌面侧栏和手机抽屉共用查询、权限与实例跳转逻辑。 */
export function WorkspaceSidebarResources({ nodes, onOpened }: { nodes?: NodeInfo[]; onOpened?: () => void }) {
  const { pathname, search: locationSearch } = useLocation()
  const navigate = useNavigate()
  const canReadInstances = usePermissionsStore(s => s.hasPerm('instance.read'))
  // 写操作门禁：分组维护 / 标签编辑走 instance.write；启停重启走 instance.operate。
  const canWrite = usePermissionsStore((s) => s.hasPerm('instance.write'))
  const canOperate = usePermissionsStore((s) => s.hasPerm('instance.operate'))
  const collapsedGroups = useConsoleStore((s) => s.collapsedGroups)
  const toggleGroup = useConsoleStore((s) => s.toggleGroup)

  // 资源面板的搜索：输入态即时反馈，落定值经防抖后才进服务端 q（护栏：千级走服务端搜索）。
  const [resourceQuery, setResourceQuery] = useState('')
  const debouncedQuery = useDebounced(resourceQuery, RESOURCE_SEARCH_DEBOUNCE_MS)

  const { data: topology } = useTopology()

  const [folderId, setFolderId] = useState<number | null>(null)
  const groups = useInstanceGroups({ enabled: canReadInstances })
  const groupTree = groups.data
  const folder = groupTree?.find(group => group.id === folderId)
  // 进入文件夹才按子树取一页。全局搜索不受当前文件夹限制，清空后重新使用该子树的缓存。
  const keyword = debouncedQuery.trim()
  const { data: search, isPlaceholderData, isLoading, isError } = useInstanceSearch(
    {
      page: 1,
      pageSize: RESOURCE_PANEL_INSTANCE_LIMIT,
      sort: 'name',
      order: 'asc',
      ...(keyword ? { q: keyword } : folder ? { instanceGroupId: folder.id } : {}),
    },
    canReadInstances,
  )

  const networkOf = useMemo(() => firstNetworkByInstance(topology?.networks ?? []), [topology])

  // 自由模式个人布局（`GET /sidebar/free-layout`）；无记录时视为空布局。
  const { data: freeLayout, isError: layoutError, refetch: refetchLayout } = useSidebarFreeLayout(canReadInstances)
  const retryLayout = useCallback(() => { void refetchLayout() }, [refetchLayout])
  const { mutateAsync: saveFreeLayoutAsync } = useSaveSidebarFreeLayout()
  const saveFreeLayout = useCallback(
    (edit: Parameters<typeof saveFreeLayoutAsync>[0]) =>
      saveFreeLayoutAsync(edit).then(() => undefined),
    [saveFreeLayoutAsync],
  )

  // 侧栏的分组/标签/生命周期写动作：mutation 只在此接线层创建，视图经 actions 调用。
  const { mutateAsync: createGroupAsync } = useCreateInstanceGroup()
  const { mutateAsync: updateGroupAsync } = useUpdateInstanceGroup()
  const { mutateAsync: deleteGroupAsync } = useDeleteInstanceGroup()
  const { mutateAsync: mergeGroupsAsync } = useMergeInstanceGroups()
  const { mutateAsync: addMembersAsync } = useAddInstanceGroupMembers()
  const { mutateAsync: removeMembersAsync } = useRemoveInstanceGroupMembers()
  const { mutateAsync: updateInstanceAsync } = useUpdateInstance()
  const { mutate: startInstance } = useStartInstance()
  const { mutate: stopInstance } = useStopInstance()
  const { mutate: restartInstance } = useRestartInstance()

  const resourceActions = useMemo<SidebarResourceActions>(
    () => ({
      collapsedGroups,
      onToggleGroupCollapsed: toggleGroup,
      // 返回新建分组 id：拖拽建文件夹需要拿到新组 id 做后续归属操作。
      onCreateGroup: (payload) => createGroupAsync(payload).then((group) => ({ id: group.id })),
      onUpdateGroup: (payload) => updateGroupAsync(payload).then(() => undefined),
      onDeleteGroup: (id) => deleteGroupAsync(id).then(() => undefined),
      onMergeGroups: (payload) => mergeGroupsAsync(payload),
      onAddGroupMembers: (payload) => addMembersAsync(payload),
      onRemoveGroupMembers: (payload) => removeMembersAsync(payload).then(() => undefined),
      onUpdateTags: (payload) =>
        updateInstanceAsync({ id: payload.id, body: { tags: payload.tags, expectedTags: payload.expectedTags } }).then(() => undefined),
      onStartInstance: (id) => startInstance(id),
      onStopInstance: (id) => stopInstance(id),
      onRestartInstance: (id) => restartInstance(id),
      canWrite,
      canOperate,
      notify: (kind, message) => {
        if (kind === 'success') toast.success(message)
        else toast.error(message)
      },
    }),
    [
      collapsedGroups,
      toggleGroup,
      createGroupAsync,
      updateGroupAsync,
      deleteGroupAsync,
      mergeGroupsAsync,
      addMembersAsync,
      removeMembersAsync,
      updateInstanceAsync,
      startInstance,
      stopInstance,
      restartInstance,
      canWrite,
      canOperate,
    ],
  )

  // 指标取数不在这一层：面板自己按**虚拟可见行**取（见 `SidebarResourcePanel` 的
  // `visibleInstances`）。此前在这里按整个窗口取前 50 台，导致第 51 台以后永远没指标。

  const openFromPanel = useCallback(
    (inst: StorableInstance) => {
      // 从侧栏进入同样计入「最近打开」（与选择器/直接路由同一入口）。
      recordRecentServer(inst)
      const saved = readLayout(layoutKey(useAuthStore.getState().claimsUserId, inst.id))
      navigate(buildInstanceConsolePath(inst.id, pathname, locationSearch, saved.side))
      onOpened?.()
    },
    [navigate, pathname, locationSearch, onOpened],
  )
  const activeInstanceId = useMemo(() => activeInstanceIdFromPath(pathname), [pathname])

  // 收藏快照保存在本机，失去读取权限后也不能渲染旧名称和上次状态。
  if (!canReadInstances) return null

  return (
    <SidebarResourcePanel
      instances={search?.items ?? []}
      nodes={nodes ?? []}
      query={resourceQuery}
      onQueryChange={setResourceQuery}
      folderFocus={{ id: folder?.id ?? null, onChange: setFolderId }}
      pending={isLoading || isPlaceholderData || resourceQuery.trim() !== keyword}
      searchFailed={isError && !search}
      loadedCount={search?.items?.length ?? 0}
      totalCount={search?.total}
      onOpen={openFromPanel}
      networkOf={networkOf}
      groupTree={groupTree ?? []}
      groupState={!groupTree && groups.isError ? 'failed' : groups.isLoading ? 'pending' : 'ready'}
      freeLayout={layoutError ? undefined : freeLayout}
      onRetryFreeLayout={layoutError ? retryLayout : undefined}
      onSaveFreeLayout={saveFreeLayout}
      activeInstanceId={activeInstanceId}
      actions={resourceActions}
    />
  )
}
