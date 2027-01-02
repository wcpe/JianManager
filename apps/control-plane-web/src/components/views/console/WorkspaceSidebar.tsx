import {
  type KeyboardEvent as ReactKeyboardEvent,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
  useCallback,
  useEffect,
  useRef,
  useState,
} from 'react'
import { useTranslation } from 'react-i18next'
import { Check, ChevronDown, Languages, PanelLeftClose, PanelLeftOpen } from 'lucide-react'

import type { NodeInfo } from '@/lib/nodes/node-types'
import { cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@jianmanager/ui/components/dropdown-menu'
import {
  SidebarFooter,
  SidebarShell,
  SideNavBottom,
  SideNavResource,
  SideNavRow,
  SideNavShortcuts,
} from '@jianmanager/ui/components/nav'
import { ThemeSwitcher } from '@/components/views/console/ThemeSwitcher'
import type { ThemeSwitcherProps } from '@/components/views/console/ThemeSwitcher'
import type { SidebarLinkArgs } from '@/components/views/console/sidebar-link'
import { SidebarPinnedTools, SidebarToolRail } from '@/components/views/console/SidebarToolRail'
import type { NavEntry } from '@/lib/shared/navigation-types'
import { logoToggleLabelKey } from '@/lib/shared/sidebar-logo'
import { resolveWorkspacePath } from '@/lib/console/workspace-navigation'
import type { WorkspaceDef } from '@/lib/console/workspace-navigation'
import {
  clampSidebarWidth,
  SIDEBAR_WIDTH_DEFAULT,
  SIDEBAR_WIDTH_MAX,
  SIDEBAR_WIDTH_MIN,
  widthFromPointer,
} from '@/lib/console/sidebar-layout'
import { isDeepLink } from '@/lib/hooks/use-workspace-navigation'

/** 
 * 工作区外壳侧栏（阶段 6）：把「资源优先工作区」原型的侧栏接进主控台。
 *
 * 【与 `ConsoleSidebar` 的关系：新增，不替换文件】旧侧栏把六域 37 条路由铺成可展开长列表
 * （原型要修的正是这一点），新侧栏把四个工作区各装**自己的**入口，只做两件事：
 * 定位资源（节点 / 群组 / 收藏）+ 少数几个高频目的地，其余入口走 ⌘K 命令面板。
 *
 * 【回迁后的分工】纯展示的侧栏骨架（外壳 / 底栏 / 行）由 `@jianmanager/ui` 的
 * `components/nav` 提供；本文件只留**业务**：工作区解析、权限裁剪、分组树、计数取数、
 * 路由激活判定与链接渲染。判据是 props 类型——通用件只接字符串/数字/布尔/回调/节点，
 * 一旦需要 `WorkspaceDef` / `NavEntry` / 实例数这类业务类型，就必须留在这一侧。
 *
 * 【四段结构】`SideNavShortcuts` 固定入口（服务器运维：平台首页 / 全部实例 / 节点）——
 * 顶部不重复工作区名，GitOps 和观测与自动化按任务显示分组小标题。常用区置回的工具
 * （`SidebarPinnedTools`）；`SideNavResource` 资源区（唯一可伸缩段）；`SideNavBottom`
 * 底部常驻（工具行 + 偏好块）。折叠仍由 `useConsoleStore.sidebarCollapsed` 驱动。
 */

/** 一个分组里可直接导航的目的地（登记顺序不变）。 */
function navigableEntries(group: { children?: NavEntry[] }): NavEntry[] {
  return (group.children ?? []).filter((entry) => !isDeepLink(entry.to))
}

/** 
 * 当前路径命中的登记项（`workspace-navigation.ts` 的匹配结果）。
 * 激活判定统一走它而不是各写一遍 `startsWith`：这样 `/instances/new` 归向导、
 * `/instances/:id` 归实例控制台，与工作区归属判定同一套优先级。
 */
function currentPatternOf(pathname: string): string | null {
  return resolveWorkspacePath(pathname)?.pattern ?? null
}

/** 侧栏资源数据源（应用侧取数后注入；字段为组件所需投影）。 */
export interface WorkspaceSidebarData {
  /** 实例聚合权威总数（`/instances` 计数，与页眉同源）。 */
  instanceTotal?: number
  /** 节点列表。 */
  nodes?: NodeInfo[]
}

/** 权限快照（应用侧注入；`loaded=false` 时不做裁剪，宁可短暂多给也不闪空白）。 */
export interface WorkspaceSidebarPermissions {
  nodes: Set<string>
  isPlatformAdmin: boolean
  loaded: boolean
}

/** 
 * 链接渲染入参：与旧控制台侧栏共用同一份（见 {@link SidebarLinkArgs}），
 * 此处保留旧名以免已引用它的代码改动。
 */
export type WorkspaceLinkArgs = SidebarLinkArgs

export interface WorkspaceSidebarProps {
  /** 折叠态（应用侧 store 驱动）。 */
  collapsed: boolean
  /** 当前工作区（应用侧按权限与路径解析）。 */
  activeWorkspace: WorkspaceDef | null
  data?: WorkspaceSidebarData
  permissions: WorkspaceSidebarPermissions
  /** 当前路径（激活判定用；与工作区归属同一套优先级）。 */
  pathname: string
  /** 链接渲染（应用侧接 react-router 的 Link）。 */
  renderLink: (args: WorkspaceLinkArgs) => ReactNode
  /** 命令式跳转（资源树 / 群组行）。 */
  onNavigate: (to: string) => void
  /** 应用侧接线层组件：资源面板（搜索 + 筛选 + 分组方式 + 服务器列表）。 */
  renderResourcePanel: () => ReactNode
  /** 语言切换（与主题/「更多」并排在同一行）。 */
  language: { current: string; onChange: (lng: string) => void }
  /** 
   * 折叠/展开侧栏。
   *
   * 【为什么底部也要一个】顶栏那个按钮在折叠态是 `{!collapsed && …}`（DOM 卸载），
   * 折叠后**整个页面再也找不到展开入口**——用户实测「缩回去就无法展开」。
   * 侧栏底部这个按钮两种状态都常驻，图标与文案随状态切换（收起 ↔ 展开）。
   */
  onToggleSidebar: () => void
  /** 底部主题切换注入面（透传给受控的 {@link ThemeSwitcher}）。 */
  themeSwitcher: Pick<ThemeSwitcherProps, 'colorTheme' | 'theme' | 'onColorThemeChange' | 'onThemeChange'>
  /**
   * 展开态侧栏宽度（px，受控）。
   * 缺省用 {@link SIDEBAR_WIDTH_DEFAULT}；折叠态宽度仍由 CSS 变量
   * `--sidebar-collapsed-width` 与 `data-state='collapsed'` 控制，与本值无关。
   */
  sidebarWidth?: number
  /** 拖动结束 / 键盘调整后的宽度提交回调（拖动过程只改 DOM，不逐帧触发它）。 */
  onSidebarWidthChange?: (width: number) => void
}

/** 
 * 控制台侧栏（阶段 6）：`ConsoleSidebar` 的接替者。受控视图——数据与路由一律由
 * props 注入，本文件不触达 api / store / 路由。
 *
 * 【折叠动画：宽度过渡只由侧栏自己承担】旧外壳把宽度过渡放在内层 `jm-sidebar-drawer`、
 * 再给内容区加 `clip-path` + `translate3d` 补偿，靠「JS 320ms 定时器 + CSS 320ms 过渡」
 * 两个时钟对齐来假装内容没动。现改为原型 `.sidebar` 的做法：外层 `jm-console-sidebar`
 * 自己过渡宽度（`index.css`），内层抽屉 `width:100%` 跟随，内容区是同一 flex 行的兄弟节点，
 * 宽度变化时自然回流。因此这里只需保留抽屉容器（它带来明暗两套表面样式）。
 */
interface SidebarDragSession {
  shell: HTMLElement | null
  sidebar: HTMLElement | null
  handle: HTMLElement
  startWidth: number
  currentWidth: number
  cleanup: () => void
}

/**
 * 把宽度实时写到外壳/侧栏的 CSS 变量与把手的 aria-valuenow。
 * 拖动过程中不触发 React 重渲染（store 只在 pointerup 提交一次）：
 * - 外壳变量驱动顶栏品牌列宽度；
 * - 侧栏自身变量覆盖 `SidebarShell` 的内联默认值，让侧栏宽度跟手。
 */
function applySidebarDomWidth(
  shell: HTMLElement | null,
  sidebar: HTMLElement | null,
  handle: HTMLElement | null,
  width: number,
): void {
  shell?.style.setProperty('--sidebar-expanded-width', `${width}px`)
  sidebar?.style.setProperty('--sidebar-expanded-width', `${width}px`)
  handle?.setAttribute('aria-valuenow', String(width))
}

export function WorkspaceSidebar({
  collapsed,
  activeWorkspace,
  data,
  pathname,
  renderLink,
  renderResourcePanel,
  themeSwitcher,
  language,
  onToggleSidebar,
  sidebarWidth = SIDEBAR_WIDTH_DEFAULT,
  onSidebarWidthChange,
}: WorkspaceSidebarProps) {
  const { t } = useTranslation()
  const effectiveWidth = clampSidebarWidth(sidebarWidth)
  /** 是否正在拖动调整宽度（置位时禁用宽度过渡，避免跟手迟滞）。 */
  const [resizing, setResizing] = useState(false)
  /** 当前拖动会话；非空表示 window 上挂着 pointermove/up/cancel 监听。 */
  const dragSessionRef = useRef<SidebarDragSession | null>(null)
  /** 回调引用：拖动监听只绑定一次，收尾时必须调到最新一次的 onSidebarWidthChange。 */
  const onWidthChangeRef = useRef(onSidebarWidthChange)
  useEffect(() => {
    onWidthChangeRef.current = onSidebarWidthChange
  }, [onSidebarWidthChange])

  /**
   * 结束当前拖动：移除 window 监听与临时样式；commit 为真时提交当前宽度，
   * 取消或窗口失焦时把 DOM 宽度恢复为拖动起点。
   */
  const endDrag = useCallback((commit: boolean) => {
    const session = dragSessionRef.current
    if (!session) return
    dragSessionRef.current = null
    session.cleanup()
    if (commit) {
      applySidebarDomWidth(session.shell, session.sidebar, session.handle, session.currentWidth)
      onWidthChangeRef.current?.(session.currentWidth)
    } else {
      applySidebarDomWidth(session.shell, session.sidebar, session.handle, session.startWidth)
    }
    setResizing(false)
  }, [])

  // 卸载时若拖动仍在进行，必须摘掉全局监听与 body 临时样式，避免泄漏。
  useEffect(
    () => () => {
      const session = dragSessionRef.current
      if (!session) return
      dragSessionRef.current = null
      session.cleanup()
      applySidebarDomWidth(session.shell, session.sidebar, session.handle, session.startWidth)
    },
    [],
  )

  /** 拖动把手按下：仅展开态响应；记录起点后挂全局监听，期间只改 DOM 不写 store。 */
  const handleResizePointerDown = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (collapsed || dragSessionRef.current || event.button !== 0) return
    event.preventDefault()
    event.stopPropagation()
    const { pointerId } = event

    const handle = event.currentTarget
    const shell = handle.closest('[data-slot="console-shell"]') as HTMLElement | null
    const sidebar = handle.closest('[data-slot="console-sidebar"]') as HTMLElement | null
    const startWidth = effectiveWidth
    const startX = event.clientX
    const prevUserSelect = document.body.style.userSelect
    const prevCursor = document.body.style.cursor

    setResizing(true)
    shell?.setAttribute('data-sidebar-resizing', 'true')
    document.body.style.userSelect = 'none'
    document.body.style.cursor = 'col-resize'
    applySidebarDomWidth(shell, sidebar, handle, startWidth)

    const onMove = (ev: PointerEvent) => {
      if (ev.pointerId !== pointerId) return
      const session = dragSessionRef.current
      if (!session) return
      session.currentWidth = widthFromPointer(startWidth, startX, ev.clientX)
      applySidebarDomWidth(shell, sidebar, handle, session.currentWidth)
    }
    const onUp = (ev: PointerEvent) => {
      if (ev.pointerId !== pointerId) return
      onMove(ev)
      endDrag(true)
    }
    const onCancel = (ev: PointerEvent) => {
      if (ev.pointerId === pointerId) endDrag(false)
    }
    const onBlur = () => endDrag(false)
    const cleanup = () => {
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', onUp)
      window.removeEventListener('pointercancel', onCancel)
      window.removeEventListener('blur', onBlur)
      document.body.style.userSelect = prevUserSelect
      document.body.style.cursor = prevCursor
      shell?.removeAttribute('data-sidebar-resizing')
    }

    dragSessionRef.current = {
      shell,
      sidebar,
      handle,
      startWidth,
      currentWidth: startWidth,
      cleanup,
    }
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', onUp)
    window.addEventListener('pointercancel', onCancel)
    window.addEventListener('blur', onBlur)
  }

  /** 键盘调整：方向键步进 16px，Home/End 直达最小/最大。 */
  const handleResizeKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    if (collapsed) return
    let next: number
    switch (event.key) {
      case 'ArrowLeft':
        next = effectiveWidth - 16
        break
      case 'ArrowRight':
        next = effectiveWidth + 16
        break
      case 'Home':
        next = SIDEBAR_WIDTH_MIN
        break
      case 'End':
        next = SIDEBAR_WIDTH_MAX
        break
      default:
        return
    }
    event.preventDefault()
    const clamped = clampSidebarWidth(next)
    const handle = event.currentTarget
    const shell = handle.closest('[data-slot="console-shell"]') as HTMLElement | null
    const sidebar = handle.closest('[data-slot="console-sidebar"]') as HTMLElement | null
    applySidebarDomWidth(shell, sidebar, handle, clamped)
    onSidebarWidthChange?.(clamped)
  }

  // `permissions` 与 `onNavigate` 仍在契约里：前者由接线层用于解析 `activeWorkspace`
  // 与资源面板的权限收敛（裁剪发生在导航登记侧，不在本视图逐条判断），后者由注入的
  // 资源面板自己消费（`onOpen`）。本视图因此不再读取这两个字段，但保留其声明——
  // 接线层仍在传，删掉会改变公共契约。

  // 工作区切换已并回顶栏 `TopNav` 的 `workspaces` 槽位（顶栏恢复成唯一一条通栏），
  // 本模块不再导出顶栏部件。
  const isOps = activeWorkspace?.key === 'ops'
  // 工具集合（网络拓扑/分组管理/超级工作台/导播台）的真源：ops「群组与工作台」组。
  const toolEntries = isOps
    ? navigableEntries(activeWorkspace.groups.find((group) => group.key === 'opsGroupsWorkbench') ?? {})
    : []

  return (
    <SidebarShell
      collapsed={collapsed}
      expandedWidth={effectiveWidth}
      // 外壳（ui 包）默认写 `data-slot="sidebar-shell"`；主控台的 CSS 与测试都按
      // `console-sidebar` 这套既有钩子定位，故在此覆盖，迁到包里是纯结构迁移。
      data-slot="console-sidebar"
      // 拖动中禁用宽度过渡（`index.css` 按此属性关过渡），松手后再恢复动画。
      data-resizing={resizing ? 'true' : undefined}
      aria-label={activeWorkspace ? `${t(activeWorkspace.labelKey)}导航` : undefined}
      className="jm-console-sidebar hidden h-full min-h-0 w-[var(--sidebar-expanded-width,246px)] shrink-0 sm:flex"
    >
      <div
        data-slot="sidebar-drawer"
        data-state={collapsed ? 'collapsed' : 'expanded'}
        className="jm-sidebar-drawer flex h-full min-h-0 flex-col"
      >
        {/*
          抽屉是 grid（CSS 指定，`grid-template-rows: minmax(0,1fr)`），只能有一个自动放置的
          子项；真正的四段列布局放在这一层。

          【必须有 `h-full` + `min-h-0`】grid 子项默认 `min-height:auto`，本层又是 flex 列容器：
          资源区（`flex-1`）内容再多也会把本层撑到内容高度，底部常驻段随之下移到视口之外——
          这正是「底部的『显示在侧边栏』显示不出来」的成因。`h-full` 把高度钉在抽屉行高上，
          `min-h-0` 允许它收缩，`overflow-hidden` 保证超出部分由资源区自己滚。
        */}
        <div data-slot="console-sidebar-surface" className="flex h-full min-h-0 flex-col overflow-hidden">
          {activeWorkspace && (
            <>
              {isOps ? (
                <>
                  <OpsShortcuts
                    workspace={activeWorkspace}
                    collapsed={collapsed}
                    data={data}
                    renderLink={renderLink}
                    pathname={pathname}
                  />
                  <SideNavResource>{renderResourcePanel()}</SideNavResource>
                </>
              ) : (
                <WorkspaceEntrySections
                  workspace={activeWorkspace}
                  collapsed={collapsed}
                  renderLink={renderLink}
                  pathname={pathname}
                />
              )}

              <SideNavBottom className="py-[6px]">
                {/*
                  两段：
                  1. **显示在侧边栏**的工具行（用户从「更多」里拖回来的，`SidebarPinnedTools`）——
                     这里是它们唯一的落脚点。一个都没放时整段不渲染，底部分隔线也随之消失。
                  2. 偏好块将主题、语言、更多与折叠按钮排在同一行。
                */}
                <SidebarPinnedTools
                  entries={toolEntries}
                  pathname={pathname}
                  renderLink={renderLink}
                  collapsed={collapsed}
                />
                <SidebarPreferences
                  collapsed={collapsed}
                  themeSwitcher={themeSwitcher}
                  language={language}
                  onToggleSidebar={onToggleSidebar}
                  moreMenu={
                    toolEntries.length > 0
                      ? <SidebarToolRail entries={toolEntries} pathname={pathname} renderLink={renderLink} />
                      : undefined
                  }
                />
              </SideNavBottom>
            </>
          )}
        </div>
      </div>
      {/*
        右侧边缘拖动把手：绝对定位贴在侧栏右缘，不影响 aside 内 flex 列布局。
        `role="separator"` 是可聚焦、可键盘调节的语义；折叠态不渲染（窄轨无宽度可调）。
      */}
      {!collapsed && (
        <div
          data-slot="sidebar-resize-handle"
          data-testid="sidebar-resize-handle"
          role="separator"
          aria-orientation="vertical"
          aria-label={t('sidebarResource.resizeSidebar')}
          aria-valuenow={effectiveWidth}
          aria-valuemin={SIDEBAR_WIDTH_MIN}
          aria-valuemax={SIDEBAR_WIDTH_MAX}
          title={t('sidebarResource.resizeHint')}
          tabIndex={0}
          onPointerDown={handleResizePointerDown}
          onKeyDown={handleResizeKeyDown}
          className="group/resize absolute inset-y-0 -right-[3px] z-30 w-[6px] cursor-col-resize touch-none focus-visible:outline-none"
        >
          <span
            aria-hidden="true"
            className={cn(
              'pointer-events-none absolute inset-y-0 left-1/2 w-px -translate-x-1/2 transition-colors duration-[var(--motion-duration-fast)]',
              resizing
                ? 'bg-primary/70'
                : 'bg-transparent group-hover/resize:bg-primary/50 group-active/resize:bg-primary/70',
            )}
          />
        </div>
      )}
    </SidebarShell>
  )
}

/** 服务器运维的固定三段：平台首页 / 全部服务器 / 节点，后两项带计数。 */
function OpsShortcuts({
  workspace,
  collapsed,
  data,
  renderLink,
  pathname,
}: {
  workspace: WorkspaceDef
  collapsed: boolean
  data?: WorkspaceSidebarData
  renderLink: (args: WorkspaceLinkArgs) => ReactNode
  pathname: string
}) {
  // 计数与页眉同一数据源：聚合查询键与 `ConsoleHeader` 一致，命中它的缓存、不额外发请求。
  const counts: Record<string, number | undefined> = {
    '/instances': data?.instanceTotal,
    '/nodes': data?.nodes?.length,
  }
  const resources = workspace.groups.find((group) => group.key === 'opsResources') ?? workspace.groups[0]
  const entries = resources ? navigableEntries(resources) : []
  if (entries.length === 0) return null

  return (
    // 紧凑高度（重构件要求）：行高 36→30、字号 11px；标题行移除后顶部补回一点留白。
    <SideNavShortcuts className="pb-[10px] pt-[10px] [&_[data-slot=side-nav-row]]:min-h-[30px] [&_[data-slot=side-nav-row]]:text-[11px]">
      {entries.map((entry) => (
        <WorkspaceNavRow
          key={entry.to}
          entry={entry}
          collapsed={collapsed}
          count={counts[entry.to]}
          renderLink={renderLink}
          pathname={pathname}
        />
      ))}
    </SideNavShortcuts>
  )
}

/** 
 * 非服务器运维工作区的入口列表：展开态按分组分段、折叠态摊平为图标。
 *
 * 【折叠态为什么另走一条分支】只剩 54px，装不下文字，原型
 * （`.sidebar.collapsed .section-nav`）就是这个形态：把该工作区的**全部**入口压成图标行。
 * 图标行自带 title，悬停即知去向；行数多时该段自行滚动（折叠态 `SideNavShortcuts`
 * 会撑满余高，正是图标段该占的位置）。
 *
 * 运营与平台按可折叠的任务分组展示，路由跳转会展开新目标所在组。
 */
function WorkspaceEntrySections({
  workspace,
  collapsed,
  renderLink,
  pathname,
}: {
  workspace: WorkspaceDef
  collapsed: boolean
  renderLink: (args: WorkspaceLinkArgs) => ReactNode
  pathname: string
}) {
  const { t } = useTranslation()
  const [closed, setClosed] = useState<Record<string, string>>({})
  const categorized = workspace.key === 'operation' || workspace.key === 'platform'
  const activeGroup = resolveWorkspacePath(pathname)?.groupKey
  if (collapsed) {
    const entries = workspace.groups.flatMap((group) => navigableEntries(group))
    if (entries.length === 0) return null
    return (
      <SideNavShortcuts className="overflow-y-auto scrollbar-none">
        {entries.map((entry) => (
          <WorkspaceNavRow key={entry.to} entry={entry} collapsed renderLink={renderLink} pathname={pathname} />
        ))}
      </SideNavShortcuts>
    )
  }

  return (
    <SideNavResource>
      {/* 资源区是侧栏唯一可滚动段：入口多的（平台 14 条）也不会把底栏顶出屏幕。 */}
      <div
        data-slot="console-sidebar-groups"
        className="min-h-0 flex-1 overflow-y-auto scrollbar-none px-[9px] pb-[14px] pt-[6px]"
      >
        {workspace.groups.map((group) => {
          const entries = navigableEntries(group)
          if (entries.length === 0) return null
          const Icon = group.icon
          const current = group.key === activeGroup
          const expanded = !closed[group.key] || current && closed[group.key] !== pathname
          const section = 'workspace-' + group.key
          return (
            <div key={group.key} data-slot="console-sidebar-group" className={cn('border-t first:mt-0 first:border-0 first:pt-1', categorized ? 'mt-2 pt-2' : 'mt-3 pt-3')}>
              {categorized ? <h2>
                <button type="button" className="mb-1 flex w-full items-center gap-2 rounded-md px-2.5 py-2 text-left text-xs font-semibold text-foreground/85 hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring"
                  aria-expanded={expanded} aria-controls={section}
                  onClick={()=>setClosed(old=>({...old,[group.key]:expanded?pathname:''}))}>
                  <Icon className={cn('size-4',current?'text-primary':'text-muted-foreground')}/>
                  <span className="truncate">{t(group.labelKey)}</span>
                  <span aria-hidden className="ml-auto text-[11px] font-normal tabular-nums text-muted-foreground">{entries.length}</span>
                  <ChevronDown className={cn('size-3.5 transition-transform',!expanded&&'-rotate-90')}/>
                </button>
              </h2> : <h2 className="mb-1 px-3 py-1 text-xs font-medium text-muted-foreground">{t(group.labelKey)}</h2>}
              <div id={section} hidden={categorized&&!expanded} className={cn(categorized&&'ml-4 space-y-0.5 border-l pl-1.5')}>
                {entries.map(entry=><WorkspaceNavRow key={entry.to} entry={entry} collapsed={false}
                  renderLink={renderLink} pathname={pathname}/>)}
              </div>
            </div>
          )
        })}
      </div>
    </SideNavResource>
  )
}

/** 底部偏好只占一行。折叠后保留展开按钮。 */
function SidebarPreferences({
  collapsed,
  themeSwitcher,
  language,
  moreMenu,
  onToggleSidebar,
}: {
  collapsed: boolean
  themeSwitcher: Pick<ThemeSwitcherProps, 'colorTheme' | 'theme' | 'onColorThemeChange' | 'onThemeChange'>
  language: { current: string; onChange: (lng: string) => void }
  /** 三个点「更多」入口：与主题/语言并排在同一行（用户指定）。 */
  moreMenu?: ReactNode
  onToggleSidebar: () => void
}) {
  const { t } = useTranslation()

  return (
    <div data-slot="console-sidebar-preferences" className="shrink-0">
      <SidebarFooter className={cn(collapsed && 'justify-center')}>
        {/*
          【折叠态整块不渲染】用户指定：缩放（折叠）后底部只保留折叠按钮——主题色/明暗/语言
          全部撤走，否则 54px 宽里塞一个配色按钮既挤又容易误触。折叠后这些入口并非消失：
          展开一次即可，且明暗/语言在 `/settings` 的「外观」也有等价入口。
          用条件渲染而非 `hidden`：折叠态不需要它们的 DOM（也不该被 Tab 走到）。
        */}
        {!collapsed && <ThemeSwitcher compact={collapsed} {...themeSwitcher} />}
        {!collapsed && <LanguageButton language={language} />}
        {/* 「更多」与折叠开关靠右；折叠态只剩折叠开关（唯一出口，必须常驻）。 */}
        <div className={cn('ms-auto flex items-center gap-1', collapsed && 'ms-0')}>
          {!collapsed && moreMenu}
          <Button
            type="button"
            variant="invisible"
            size="auto"
            onClick={onToggleSidebar}
            /* 标签描述「将发生的动作」而非当前态：展开时=收起、折叠时=展开。
               复用 `logoToggleLabelKey` 而不是在这里写三元——那条规则原先服务顶栏 logo，
               现在顶栏按钮已删、只剩这一处开关，但「按折叠态取标签」的规则是同一份。 */
            aria-label={t(logoToggleLabelKey(collapsed))}
            title={t(logoToggleLabelKey(collapsed))}
            data-testid="sidebar-collapse-toggle"
            className="flex size-[22px] shrink-0 items-center justify-center rounded-md text-muted-foreground/70 transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/40"
          >
            {collapsed ? <PanelLeftOpen className="size-[15px]" /> : <PanelLeftClose className="size-[15px]" />}
          </Button>
        </div>
      </SidebarFooter>
    </div>
  )
}

/** 
 * 语言切换（中/英两档，与 `/settings` 的「外观」同源）。
 *
 * 为什么用下拉而不是一个「切换」按钮：当前语言要能一眼看出来；两档下拉的点击成本
 * 与切换按钮相同，但不会在误触后需要再点一次才能回去。
 */
function LanguageButton({ language }: { language: { current: string; onChange: (lng: string) => void } }) {
  const { t } = useTranslation()
  const current = language.current.startsWith('en') ? 'en' : 'zh'
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          type="button"
          variant="invisible"
          size="auto"
          aria-label={t('settings.language')}
          title={t('settings.language')}
          data-testid="sidebar-language"
          className="flex size-7 shrink-0 items-center justify-center gap-0.5 rounded-md text-foreground/70 transition-colors hover:bg-accent/60 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/40"
        >
          <Languages className="size-4" />
          <span className="text-[9px] font-medium uppercase leading-none">{current}</span>
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" side="top" className="w-28">
        {(['zh', 'en'] as const).map((lng) => (
          <DropdownMenuItem key={lng} className="text-xs" onSelect={() => language.onChange(lng)}>
            {lng === 'zh' ? '简体中文' : 'English'}
            {current === lng && <Check className="ml-auto size-3.5" />}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

/** 
 * 一行工作区导航（阶段 6）：统一 `SideNavRow` 的调用口径。
 * 行样式只有 ui 包一处真源，这里只负责「激活判定 / 折叠态可访问名 / 链接语义」三件事。
 *
 * 语义是**链接**，所以外层包 `<Link>` 拿真 `<a href>`：可聚焦、支持中键与 Ctrl+点击、
 * 能复制链接地址、读屏念作链接。`aria-current` / `aria-label` / `title` 都落在 `<a>` 上
 * （这些语义要有可聚焦元素承载才生效），`SideNavRow` 只负责行的外观与激活态样式。
 */
function WorkspaceNavRow({
  entry,
  collapsed,
  count,
  renderLink,
  pathname,
}: {
  entry: NavEntry
  collapsed: boolean
  count?: number
  renderLink: (args: WorkspaceLinkArgs) => ReactNode
  pathname: string
}) {
  const { t } = useTranslation()
  const label = t(entry.labelKey)
  const Icon = entry.icon
  const active = currentPatternOf(pathname) === entry.to

  return renderLink({
    to: entry.to,
    ariaCurrent: active ? 'page' : undefined,
    // 折叠态只剩图标：文字节点宽度收到 0，无障碍名必须由 aria-label 兜住。
    ariaLabel: collapsed ? label : undefined,
    title: label,
    className: 'block',
    children: (
      <SideNavRow icon={Icon ? <Icon /> : undefined} count={count} active={active}>
        {label}
      </SideNavRow>
    ),
  })
}
