import { Fragment, useEffect, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { ChevronDown } from 'lucide-react'

import { cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'
import { Card } from '@jianmanager/ui/components/card'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@jianmanager/ui/components/tabs'
import type { SidebarLinkArgs } from '@/components/views/console/sidebar-link'
import { workspaceOfPath, type NavGroup, type NavSection, type WorkspaceDef } from '@/lib/console/workspace-navigation'
import { isDeepLink } from '@/lib/hooks/use-workspace-navigation'

/** 收集一个分组下所有可导航路由，用于移动端主域高亮。 */
function groupRoutes(group: NavGroup): string[] {
  if (group.to) return [group.to]
  const fromChildren = group.children?.map((c) => c.to) ?? []
  const fromSections = group.sections?.flatMap((s) => s.children.map((c) => c.to)) ?? []
  return [...fromChildren, ...fromSections]
}

/** 一个工作区下所有可导航路由（含其全部分组），用于底部格子高亮。 */
function workspaceRoutes(workspace: WorkspaceDef): string[] {
  return workspace.groups.flatMap(groupRoutes)
}

/** 面板内链接的统一样式（组链接与子项共用一份，避免两处漂移）。 */
function panelLinkClass(isActive: boolean): string {
  return cn(
    'flex items-center gap-2 rounded-md px-3 py-2 text-sm transition-[background-color,color,transform] duration-150 ease-ios active:scale-[0.98]',
    isActive
      ? 'bg-accent font-semibold text-primary shadow-[inset_3px_0_0_var(--primary)]'
      : 'text-foreground/85 hover:bg-accent/60 hover:text-foreground',
  )
}

function isRouteActive(pathname: string, to: string): boolean {
  if (to === '/') return pathname === '/'
  if (to === '/networks' || to === '/runtime-assets') return pathname === to
  return pathname === to || pathname.startsWith(`${to}/`)
}

export interface MobileConsoleNavProps {
  /** 权限裁剪后的工作区列表（应用侧计算）。底部格子一格一个工作区。 */
  workspaces: WorkspaceDef[]
  /** 当前路径（主域高亮判定）。 */
  pathname: string
  /** 链接渲染（应用侧接路由；`className` 支持激活态回调）。 */
  renderLink: (args: SidebarLinkArgs) => ReactNode
  /** 仅在服务器运维工作区提供，打开实例后收起抽屉。 */
  renderResourcePanel?: (close: () => void) => ReactNode
  /** 工作区按钮的落地页切换。底部栏只负责切换工作区，不展开二级菜单。 */
  onWorkspaceChange?: (key: string) => void
  /** 顶栏菜单按钮的展开请求序号。 */
  openRequest?: number
}

/** 
 * 手机端底部导航：侧栏在小屏隐藏时的工作区入口。数据与路由由 props 注入。
 *
 * 【为何以「工作区」为底部格子（阶段 6）】
 * 旧实现把六域顶层分组直接铺成 5 格，于是只有前 5 个域可见——观测、客户端分发、
 * 平台设置在手机上**永远点不到**，是个静默的功能缺失。四工作区结构下如果照搮平铺，
 * 会变成 13 个分组只显示 5 个，缺失更严重。
 * 以工作区为格子后：格子最多为 5（≤5，不会截断），点击格子回到该工作区落地页。
 * 二级分组仍由顶栏左侧的菜单入口打开，避免底部页眉按钮和桌面页眉语义重复。
 */
export function MobileConsoleNav({
  workspaces, pathname, renderLink, renderResourcePanel, onWorkspaceChange, openRequest = 0,
}: MobileConsoleNavProps) {
  const { t } = useTranslation()
  // 路由提交可能晚于顶栏点击。只保留面板的开合状态，分组始终由当前路径和可见工作区决定。
  const [panelState, setPanelState] = useState<'open' | 'closed' | null>(null)
  // 许可清单等详情页不单列导航项，仍需保留原工作区的高亮和抽屉。
  const owner = workspaceOfPath(pathname)
  const current = workspaces.find(workspace => workspace.key === owner)
    ?? workspaces.find(workspace => workspaceRoutes(workspace).some(to => isRouteActive(pathname, to)))
  const panelWorkspace = panelState && (current ?? workspaces[0])
  const closePanel = () => setPanelState('closed')
  const resourcePanel = panelWorkspace?.key === 'ops' ? renderResourcePanel : undefined
  const links = panelWorkspace && (
    <div className="grid gap-1">
      {panelWorkspace.groups.map((group) => (
        <MobileGroup key={group.key} group={group} onNavigate={closePanel} renderLink={renderLink} />
      ))}
    </div>
  )

  useEffect(() => {
    if (openRequest <= 0) return
    const timer = window.setTimeout(() => setPanelState((state) => state === 'open' ? 'closed' : 'open'), 0)
    return () => window.clearTimeout(timer)
  }, [openRequest])

  useEffect(() => {
    if (panelState !== 'closed') return
    // 留出退场动画；重新打开时清除本轮计时器。
    const timer = window.setTimeout(() => setPanelState(null), 180)
    return () => window.clearTimeout(timer)
  }, [panelState])

  return (
    <nav
      data-slot="mobile-console-nav"
      aria-label="移动导航"
      /*
       * 手机端导航占据整个视口的交互层。
       *
       * 旧布局把面板作为底部栏的绝对子项，面板高度受 `60vh` 限制，长侧栏会被内容区
       * 截断，而且顶栏菜单与底部格子的入口看起来像两套导航。把外壳铺满视口后，
       * 面板可以稳定地落在顶栏下方，底部工作区格子始终保持可见，遮罩也能阻止用户
       * 在面板打开时误点后面的页面。
       */
      className="pointer-events-none fixed inset-0 z-40 sm:hidden"
    >
      {panelWorkspace && (
        <>
          <button
            type="button"
            data-slot="mobile-nav-backdrop"
            aria-label="关闭移动导航"
            onClick={closePanel}
            className="pointer-events-auto absolute inset-0 top-[44px] bg-black/20 backdrop-blur-[1px] transition-opacity duration-[var(--motion-duration-normal)]"
          />
          {/* 卡片视觉交给 Card；data-slot / data-state 是测试与 CSS 动画契约，必须透传。 */}
          <Card
            data-slot="mobile-nav-panel"
            data-state={panelState}
            role="dialog"
            aria-modal="true"
            aria-label={t(panelWorkspace.labelKey)}
            className={cn(
              'jm-mobile-nav-panel pointer-events-auto absolute inset-x-2 top-[52px] p-2 shadow-lift',
              resourcePanel ? 'overflow-hidden' : 'overflow-y-auto',
            )}
            style={{ bottom: 'calc(4.75rem + max(env(safe-area-inset-bottom), 0.5rem))' }}
          >
            <div className="mb-1 flex shrink-0 items-center justify-between pl-2 text-xs font-medium text-muted-foreground">
              <span>{t(panelWorkspace.labelKey)}</span>
              <Button
                type="button"
                variant="invisible"
                size="auto"
                onClick={closePanel}
                className="size-10 rounded-md text-muted-foreground transition-colors hover:bg-accent/60 hover:text-foreground"
                aria-label="收起移动导航"
              >
                <ChevronDown className="size-4" />
              </Button>
            </div>
            {resourcePanel ? (
              <Tabs key={openRequest} defaultValue="navigation" className="min-h-0 flex-1 gap-1">
                <TabsList aria-label={t(panelWorkspace.labelKey)} className="w-full shrink-0 group-data-[orientation=horizontal]/tabs:h-11">
                  <TabsTrigger value="navigation">{t('header.mobileNavigation')}</TabsTrigger>
                  <TabsTrigger value="servers">{t('nav.servers')}</TabsTrigger>
                </TabsList>
                <TabsContent value="navigation" className="min-h-0 overflow-y-auto overscroll-contain">
                  {links}
                </TabsContent>
                <TabsContent value="servers" className="min-h-0 data-[state=active]:flex data-[state=active]:flex-col">
                  {resourcePanel(closePanel)}
                </TabsContent>
              </Tabs>
            ) : links}
          </Card>
        </>
      )}

      <div
        data-slot="mobile-console-nav-bar"
        className="pointer-events-auto absolute inset-x-0 bottom-0 grid gap-1 border-t bg-card/96 px-2 pb-[max(env(safe-area-inset-bottom),0.5rem)] pt-2 shadow-[0_-16px_32px_-28px_rgb(var(--shadow-color)/0.45)] backdrop-blur-xl"
        style={{ gridTemplateColumns: `repeat(${Math.min(workspaces.length, 5)}, minmax(0, 1fr))` }}
      >
        {workspaces.slice(0, 5).map((workspace) => {
          const Icon = workspace.icon
          const active = workspace === current

          return (
            /* 底部格子是「图标 + 文字」的整格可点块，撑满网格列，故保原布局不套按钮盒 */
            <Button
              key={workspace.key}
              type="button"
              variant="invisible"
              size="auto"
              aria-current={active ? 'page' : undefined}
              onClick={() => onWorkspaceChange?.(workspace.key)}
              className={cn(
                'relative flex min-w-0 flex-col items-center gap-1 rounded-md px-1 py-1.5 text-[11px] font-normal transition-[background-color,color,transform] duration-150 ease-ios active:scale-[0.97] sm:px-1.5',
                active || (panelState === 'open' && panelWorkspace?.key === workspace.key)
                  ? 'bg-accent text-primary'
                  : 'text-muted-foreground hover:bg-accent/50 hover:text-foreground',
              )}
            >
              <Icon className="size-4" />
              <span className="w-full truncate text-center">{t(workspace.labelKey)}</span>
            </Button>
          )
        })}
      </div>
    </nav>
  )
}

/** 
 * 面板里的一个分组：组标题 + 其下条目。
 *
 * 处理三种形态（与侧栏同构，数据同源）：
 * - `to`：分组自身就是一个链接（如「资源」下的首页）；
 * - `children`：普通子项；
 * - `sections`：带二级小标题（如「身份与访问」）。
 */
function MobileGroup({
  group,
  onNavigate,
  renderLink,
}: {
  group: NavGroup
  onNavigate: () => void
  renderLink: (args: SidebarLinkArgs) => ReactNode
}) {
  const { t } = useTranslation()
  // 单子项的分组不渲染组标题：等于重复一遍链接文字，纯噪声。
  const childCount = (group.children?.length ?? 0) + (group.sections?.length ?? 0)
  const showHeading = group.to === undefined && childCount > 1
  return (
    <div className="space-y-1">
      {showHeading && (
        <div className="px-3 pt-2 text-[11px] font-medium text-muted-foreground/70">{t(group.labelKey)}</div>
      )}
      {group.to !== undefined &&
        renderLink({
          to: group.to,
          end: group.to === '/' || group.to === '/networks',
          onClick: onNavigate,
          className: panelLinkClass,
          children: (
            <>
              <group.icon className="size-4 shrink-0" />
              <span>{t(group.labelKey)}</span>
            </>
          ),
        })}
      {group.children?.filter((item) => !isDeepLink(item.to)).map((item) => (
        <Fragment key={item.to}>
          {renderLink({
            to: item.to,
            end: item.to === '/' || item.to === '/networks',
            onClick: onNavigate,
            className: panelLinkClass,
            children: (
              <>
                {item.icon && <item.icon className="size-4 shrink-0" />}
                <span>{t(item.labelKey)}</span>
              </>
            ),
          })}
        </Fragment>
      ))}
      {group.sections?.map((section) => (
        <MobileSection key={section.labelKey} section={section} onNavigate={onNavigate} renderLink={renderLink} />
      ))}
    </div>
  )
}

function MobileSection({
  section,
  onNavigate,
  renderLink,
}: {
  section: NavSection
  onNavigate: () => void
  renderLink: (args: SidebarLinkArgs) => ReactNode
}) {
  const { t } = useTranslation()
  return (
    <div className="space-y-1">
      <div className="px-3 pt-2 text-[11px] font-medium text-muted-foreground/70">{t(section.labelKey)}</div>
      {section.children.filter((item) => !isDeepLink(item.to)).map((item) => (
        <Fragment key={item.to}>
          {renderLink({
            to: item.to,
            end: item.to === '/' || item.to === '/networks',
            onClick: onNavigate,
            className: panelLinkClass,
            children: (
              <>
                {item.icon && <item.icon className="size-4 shrink-0" />}
                <span>{t(item.labelKey)}</span>
              </>
            ),
          })}
        </Fragment>
      ))}
    </div>
  )
}
