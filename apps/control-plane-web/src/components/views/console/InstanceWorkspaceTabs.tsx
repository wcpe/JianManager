import { Fragment, useRef } from 'react'
import { MoreHorizontal } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { cn } from '@jianmanager/ui'
import {
  TAB_GROUP,
  TAB_GROUP_LABEL_KEY,
  TAB_ICON,
  TAB_LABEL_KEY,
  type TabKey,
} from '@/lib/instances/instance-console-tabs'
import { useTranslation } from 'react-i18next'

interface InstanceWorkspaceTabsProps {
  visibleTabs: TabKey[]
  activeTab: TabKey
  onActiveTabChange: (tab: TabKey) => void
}

/** 可复用的紧凑页签栏；主控制台仍可保留更完整的键盘增强版本。 */
export function InstanceWorkspaceTabs({ visibleTabs, activeTab, onActiveTabChange }: InstanceWorkspaceTabsProps) {
  const { t } = useTranslation()
  const tabRefs = useRef(new Map<TabKey, HTMLButtonElement>())
  const activate = (delta: number) => {
    const index = visibleTabs.indexOf(activeTab)
    const next = visibleTabs[(index + delta + visibleTabs.length) % visibleTabs.length]
    if (next) {
      onActiveTabChange(next)
      tabRefs.current.get(next)?.focus()
    }
  }
  return (
    <div
      data-slot="instance-workspace-tabs"
      role="tablist"
      aria-label={t('serverConsole.instanceTabs', '实例页签')}
      className="flex min-w-0 items-center gap-0.5 overflow-x-auto rounded-md border bg-card px-1.5 py-1"
      onKeyDown={(event) => {
        if (event.key === 'ArrowRight') { event.preventDefault(); activate(1) }
        if (event.key === 'ArrowLeft') { event.preventDefault(); activate(-1) }
      }}
    >
      {visibleTabs.map((key, index) => {
        const group = TAB_GROUP[key]
        const groupStarts = index === 0 || TAB_GROUP[visibleTabs[index - 1] as TabKey] !== group
        const Icon = TAB_ICON[key]
        return (
          <Fragment key={key}>
            {groupStarts && (
              <span data-testid={`instance-tab-group-${group}`} className="shrink-0 px-1 text-[10px] font-medium uppercase tracking-wider text-muted-foreground/70">
                {t(TAB_GROUP_LABEL_KEY[group])}
              </span>
            )}
            <Button
              ref={(el) => { if (el) tabRefs.current.set(key, el); else tabRefs.current.delete(key) }}
              type="button"
              variant="invisible"
              size="auto"
              role="tab"
              aria-selected={activeTab === key}
              aria-controls={`instance-tabpanel-${key}`}
              tabIndex={activeTab === key ? 0 : -1}
              onClick={() => onActiveTabChange(key)}
              className={cn(
                'inline-flex shrink-0 items-center gap-1 rounded px-2 py-1 text-xs',
                activeTab === key ? 'bg-primary/10 text-primary' : 'text-muted-foreground hover:bg-muted hover:text-foreground',
              )}
            >
              <Icon className="size-3.5" />
              {t(TAB_LABEL_KEY[key])}
            </Button>
          </Fragment>
        )
      })}
      <MoreHorizontal className="ml-auto size-3.5 shrink-0 text-muted-foreground" aria-hidden />
    </div>
  )
}
