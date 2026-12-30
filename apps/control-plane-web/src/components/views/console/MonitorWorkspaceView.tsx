import { useLayoutEffect, useMemo, useRef, type KeyboardEvent, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { cn } from '@jianmanager/ui'
import {
  MONITOR_SECTIONS,
  MONITOR_SECTION_HINT_KEY,
  MONITOR_SECTION_ICON,
  MONITOR_SECTION_LABEL_KEY,
  type MonitorSectionKey,
} from '@/lib/instances/instance-monitor-sections'

/**
 * 监控工作区受控视图：左侧分组导航 + 右侧单一分区（与实例设置页同构）。
 *
 * 不取数、不触达路由；可见分区由 `sections` 注入，当前激活分区与切换意图经 props 受控。
 * 导航按「观测 / 诊断」两组呈现，带选中态竖条与提示文案；仅渲染当前 `activeSection`
 * 的 `renderSection` 内容（其余分区卸载）。移动端导航降为顶部横向可滚动条。
 * 左右方向键可在可见分区之间切换；`context` 插槽用于左下角「采集与刷新」上下文卡。
 */
export interface MonitorWorkspaceViewProps {
  /** 需要呈现的分区（按 MONITOR_SECTIONS 固定顺序过滤）。 */
  sections: MonitorSectionKey[]
  /** 当前选中的分区（受控）。 */
  activeSection: MonitorSectionKey
  /** 分区切换回调。 */
  onSectionChange: (section: MonitorSectionKey) => void
  /** 当前激活分区内容渲染器。 */
  renderSection: (section: MonitorSectionKey) => ReactNode
  /** 导航下方常驻上下文信息（「采集与刷新」卡）。 */
  context?: ReactNode
  /** 各导航项的右侧徽标。 */
  badges?: Partial<Record<MonitorSectionKey, { text: string; tone?: 'green' | 'amber' | 'neutral' }>>
}

/** 导航分组：与设置页 NAV_GROUPS 同构，分组顺序固定。 */
const NAV_GROUPS: { labelKey: string; sections: MonitorSectionKey[] }[] = [
  { labelKey: 'serverConsole.monitorGroupObserve', sections: ['metrics', 'server', 'process', 'health'] },
  { labelKey: 'serverConsole.monitorGroupDiagnostics', sections: ['diagnostics'] },
]

export default function MonitorWorkspaceView({
  sections,
  activeSection,
  onSectionChange,
  renderSection,
  context,
  badges,
}: MonitorWorkspaceViewProps) {
  const { t } = useTranslation()
  const workspaceRef = useRef<HTMLDivElement>(null)
  const navRef = useRef<HTMLElement>(null)
  // 只在导航已吸顶时回到工作区开头。切换分区不能沿用上一张长图的滚动位置，
  // 也不要在用户仍能看见 KPI 时把摘要推出视口。
  useLayoutEffect(() => {
    const workspace = workspaceRef.current
    const nav = navRef.current
    if (workspace && nav && workspace.getBoundingClientRect().top < nav.getBoundingClientRect().top) {
      workspace.scrollIntoView({ block: 'start' })
    }
  }, [activeSection])

  // 按固定分区顺序过滤并按 key 去重，保持导航顺序稳定。
  const visibleSections = useMemo(
    () => MONITOR_SECTIONS.filter((key) => sections.includes(key)),
    [sections],
  )
  const navGroups = useMemo(
    () =>
      NAV_GROUPS.map((group) => ({
        label: t(group.labelKey),
        sections: group.sections.filter((key) => visibleSections.includes(key)),
      })).filter((group) => group.sections.length > 0),
    [visibleSections, t],
  )

  // 无可见分区时仍保留根节点，便于外层定位工作区；不渲染空导航与面板。
  if (visibleSections.length === 0) {
    return <div data-testid="monitor-workspace" className="min-w-0" />
  }

  const activeVisible = visibleSections.includes(activeSection)

  const handleKeyDown = (event: KeyboardEvent<HTMLButtonElement>, current: MonitorSectionKey) => {
    if (event.key !== 'ArrowRight' && event.key !== 'ArrowLeft' && event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return
    if (visibleSections.length < 2) return
    event.preventDefault()
    const currentIndex = visibleSections.indexOf(current)
    const delta = event.key === 'ArrowRight' || event.key === 'ArrowDown' ? 1 : -1
    const next = visibleSections[(currentIndex + delta + visibleSections.length) % visibleSections.length]
    if (!next || next === current) return
    onSectionChange(next)
    // 移动焦点到目标导航项；受控父级更新 activeSection 后选中态随之切换。
    event.currentTarget
      .closest('[role="tablist"]')
      ?.querySelector<HTMLButtonElement>(`[data-testid="monitor-subtab-${next}"]`)
      ?.focus()
  }

  return (
    <div
      ref={workspaceRef}
      data-testid="monitor-workspace"
      className="grid min-w-0 grid-cols-1 items-start gap-2 lg:grid-cols-[170px_minmax(0,1fr)] lg:gap-3"
    >
      <aside className="min-w-0 max-lg:sticky max-lg:top-0 max-lg:z-10 lg:self-stretch">
        <nav
          ref={navRef}
          role="tablist"
          aria-label={t('serverConsole.monitorNavLabel')}
          aria-orientation="vertical"
          className="sticky top-0 z-10 flex min-w-0 gap-1 overflow-x-auto overscroll-x-contain rounded-lg border bg-card p-1 shadow-xs lg:top-3 lg:flex-col lg:overflow-visible"
        >
          {navGroups.map((group, index) => (
            <div
              key={group.label}
              className={cn(
                'flex shrink-0 items-center gap-1 lg:block',
                index > 0 && 'border-l border-border/60 pl-1.5 lg:mt-2 lg:border-l-0 lg:border-t lg:pl-0 lg:pt-2',
              )}
            >
              <div className="hidden px-2 pb-1 text-[10px] font-semibold uppercase tracking-[.08em] text-muted-foreground/70 lg:block">
                {group.label}
              </div>
              {group.sections.map((key) => {
                const active = activeSection === key
                const Icon = MONITOR_SECTION_ICON[key]
                const badge = badges?.[key]
                return (
                  <button
                    key={key}
                    type="button"
                    role="tab"
                    id={`monitor-tab-${key}`}
                    aria-selected={active}
                    aria-controls={`monitor-tabpanel-${key}`}
                    tabIndex={active ? 0 : -1}
                    data-testid={`monitor-subtab-${key}`}
                    data-active={active || undefined}
                    title={t(MONITOR_SECTION_HINT_KEY[key])}
                    onClick={() => onSectionChange(key)}
                    onKeyDown={(event) => handleKeyDown(event, key)}
                    className={cn(
                      'relative flex h-8 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg px-2 max-sm:h-10 max-[23rem]:px-1 text-left text-xs font-medium transition-colors duration-hover ease-ios focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring lg:w-full',
                      active
                        ? 'bg-primary/10 text-primary'
                        : 'text-muted-foreground hover:bg-muted/60 hover:text-foreground',
                    )}
                  >
                    {active && (
                      <span
                        aria-hidden="true"
                        className="absolute inset-y-2 left-0 hidden w-0.5 rounded-r bg-primary lg:block"
                      />
                    )}
                    <Icon className="size-3.5 shrink-0 max-[23rem]:hidden" aria-hidden="true" />
                    <span className="min-w-0 flex-1 truncate">{t(MONITOR_SECTION_LABEL_KEY[key])}</span>
                    {badge && (
                      <span
                        aria-hidden="true"
                        className={cn(
                          'hidden shrink-0 rounded-full px-1.5 text-[9px] leading-4 lg:inline-block',
                          badge.tone === 'green' && 'bg-status-success/10 text-status-success',
                          badge.tone === 'amber' && 'bg-status-warning/10 text-status-warning',
                          (!badge.tone || badge.tone === 'neutral') && 'bg-muted text-muted-foreground',
                        )}
                      >
                        {badge.text}
                      </span>
                    )}
                  </button>
                )
              })}
            </div>
          ))}
        </nav>

        {context && (
          <div className="mt-3 hidden rounded-2xl border border-border/70 bg-muted/20 p-3 text-[10px] text-muted-foreground lg:block">
            {context}
          </div>
        )}
      </aside>

      {activeVisible && (
        <div
          role="tabpanel"
          id={`monitor-tabpanel-${activeSection}`}
          aria-labelledby={`monitor-tab-${activeSection}`}
          data-testid={`monitor-section-${activeSection}`}
          tabIndex={0}
          className="min-w-0 space-y-3 focus-visible:outline-none"
        >
          {renderSection(activeSection)}
        </div>
      )}
    </div>
  )
}
