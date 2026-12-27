import { Activity, useMemo, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Check, ChevronDown } from 'lucide-react'
import { cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'
import { LaunchWriteContext } from '@/components/views/instances/launch-write-context'
import type { InstanceInfo } from '@/lib/instances/instance-types'
import {
  NAV_GROUPS,
  readInstanceSettingsSection,
  settingsSectionVisible,
  SECTION_HINT_KEY,
  SECTION_ICON,
  SECTION_LABEL_KEY,
  type InstanceSettingsSectionKey,
} from '@/lib/instances/instance-settings-sections'

export interface InstanceSettingsWorkspaceProps {
  instance: InstanceInfo
  nodeName?: string
  canWrite: boolean
  activeSection: InstanceSettingsSectionKey
  onSectionChange: (section: InstanceSettingsSectionKey) => void
  /** 各分区按需挂载，启动参数、环境变量和关键配置首次访问后保留草稿。 */
  overview: ReactNode
  launch: ReactNode
  env: ReactNode
  config: ReactNode
  quota: ReactNode
  version: ReactNode
  probe: ReactNode
  /** 导航项右侧简短状态徽标（来源与分区自身数据一致）。 */
  navBadges?: Partial<Record<InstanceSettingsSectionKey, { text: string; tone?: 'green' | 'amber' | 'neutral' }>>
}

/** 设置区小节标题：eyebrow 用于主动说明当前所在分组，避免重复主标题。 */
export function InstanceSettingsHeading({
  eyebrow,
  title,
  description,
  actions,
  compact = false,
}: {
  eyebrow?: string
  title: string
  description?: string
  actions?: ReactNode
  compact?: boolean
}) {
  return (
    <div className={cn('flex flex-wrap items-center justify-between gap-2', compact && 'min-h-8')}>
      <div className="min-w-0">
        {!compact && eyebrow && (
          <p className="text-[10px] font-bold uppercase tracking-[.09em] text-primary/80">{eyebrow}</p>
        )}
        <h2 className={cn(
          'font-semibold tracking-[-.02em] text-foreground',
          compact ? 'text-base' : 'mt-1 text-lg',
        )}>{title}</h2>
        {!compact && description && (
          <p className="mt-1 max-w-2xl text-xs text-muted-foreground">{description}</p>
        )}
      </div>
      {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
    </div>
  )
}

/** 信息提示条：统一替代各分区里零散重复的说明段落。 */
export function InstanceSettingsNotice({
  tone = 'neutral',
  icon,
  children,
  right,
  testId,
}: {
  tone?: 'green' | 'amber' | 'neutral'
  icon?: ReactNode
  children: ReactNode
  right?: ReactNode
  testId?: string
}) {
  return (
    <div
      data-testid={testId}
      className={cn(
        'flex items-center gap-2 rounded-xl border px-3 py-2 text-xs',
        tone === 'green' && 'border-status-success/25 bg-status-success/[0.06] text-foreground/80',
        tone === 'amber' && 'border-status-warning/35 bg-status-warning/[0.08] text-foreground/80',
        tone === 'neutral' && 'border-border/70 bg-muted/20 text-muted-foreground',
      )}
    >
      {icon && <span className="flex shrink-0 text-current/70">{icon}</span>}
      <span className="min-w-0 flex-1">{children}</span>
      {right && <span className="shrink-0">{right}</span>}
    </div>
  )
}

/** 状态小徽标。 */
export function SettingsStatusChip({
  children,
  tone = 'neutral',
}: {
  children: ReactNode
  tone?: 'green' | 'amber' | 'neutral'
}) {
  return (
    <span
      className={cn(
        'inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[10px] font-medium leading-4 whitespace-nowrap',
        tone === 'green' && 'border-status-success/25 bg-status-success/10 text-status-success',
        tone === 'amber' && 'border-status-warning/30 bg-status-warning/10 text-status-warning',
        tone === 'neutral' && 'border-border/70 bg-muted/35 text-muted-foreground',
      )}
    >
      {children}
    </span>
  )
}

/** 首次访问时挂载编辑器，切换分区只隐藏，切换实例由外层的 key 重置。 */
function DraftSection({ active, children }: { active: boolean; children: ReactNode }) {
  const [visited, setVisited] = useState(active)
  if (active && !visited) setVisited(true)
  if (!visited) return null
  return <Activity mode={active ? 'visible' : 'hidden'}>{children}</Activity>
}

/**
 * 实例设置工作台外壳：左侧分区导航 + 右侧单一分区。
 *
 * 原先设置页把 7 个 Panel 纵向堆叠，每个 Panel 再带一层同名标题与重复说明，滚动很长且
 * 同一屏内出现「启动参数 / 启动命令」等多次重复文字。现在改为一次只显示一个分区：导航承担
 * 分区定位与状态摘要，右侧只保留本分区标题一次，其余空间全部用于内容与保存操作。
 */
export function InstanceSettingsWorkspace({
  instance,
  nodeName,
  canWrite,
  activeSection: requestedSection,
  onSectionChange,
  overview,
  launch,
  env,
  config,
  quota,
  version,
  probe,
  navBadges,
}: InstanceSettingsWorkspaceProps) {
  const { t } = useTranslation()
  const activeSection = readInstanceSettingsSection(requestedSection, instance.type)
  const statusKey = instance.status.toLowerCase()
  const statusLabel = t(`instances.${statusKey}`, { defaultValue: instance.status })
  const navItems = useMemo(
    () =>
      NAV_GROUPS.map((group) => ({
        label: t(group.labelKey),
        sections: group.sections.filter((key) => settingsSectionVisible(key, instance.type)),
      })).filter((group) => group.sections.length > 0),
    [instance.type, t],
  )

  const panes: Record<Exclude<InstanceSettingsSectionKey, 'launch' | 'env' | 'config'>, ReactNode> = {
    overview,
    quota,
    version,
    probe,
  }

  const selectSection = (section: InstanceSettingsSectionKey) => {
    if (section === activeSection) return
    onSectionChange(section)
  }

  return (
    <div
      data-testid="instance-settings-workspace"
      className="grid min-w-0 grid-cols-1 items-start gap-4 lg:grid-cols-[220px_minmax(0,1fr)]"
    >
      <aside className="min-w-0 lg:sticky lg:top-3">
        <nav
          aria-label={t('serverConsole.settingsNav.ariaLabel')}
          data-testid="instance-settings-nav"
          className="flex min-w-0 gap-1 overflow-x-auto rounded-2xl border border-border/70 bg-card/80 p-2 shadow-xs lg:flex-col lg:overflow-visible"
        >
          {navItems.map((group, index) => (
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
              {group.sections.map((section) => {
                const Icon = SECTION_ICON[section]
                const active = section === activeSection
                const badge = navBadges?.[section]
                return (
                  <button
                    key={section}
                    type="button"
                    data-testid={`instance-settings-nav-${section}`}
                    aria-current={active ? 'page' : undefined}
                    title={t(SECTION_HINT_KEY[section])}
                    onClick={() => selectSection(section)}
                    className={cn(
                      'relative flex h-8 shrink-0 items-center gap-2 whitespace-nowrap rounded-lg px-2.5 text-left text-xs font-medium transition-colors lg:w-full',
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
                    <Icon className="size-3.5 shrink-0" aria-hidden="true" />
                    <span className="min-w-0 flex-1 truncate">{t(SECTION_LABEL_KEY[section])}</span>
                    {badge && (
                      <span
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

        <div className="mt-3 hidden rounded-2xl border border-border/70 bg-muted/20 p-3 text-[10px] text-muted-foreground lg:block">
          <div className="mb-2 flex items-center justify-between gap-2 text-[10px] font-semibold text-foreground/75">
            <span>{t('serverConsole.settingsContextTitle')}</span>
            <span className="font-mono font-normal text-muted-foreground">#{instance.id}</span>
          </div>
          <dl className="grid grid-cols-[auto_minmax(0,1fr)] items-baseline gap-x-2 gap-y-1.5">
            <dt className="text-muted-foreground/70">{t('serverConsole.settingsContextWorkDir')}</dt>
            <dd className="truncate text-right font-mono" title={instance.workDir}>{instance.workDir || '—'}</dd>
            <dt className="text-muted-foreground/70">{t('serverConsole.settingsContextStatus')}</dt>
            <dd className="truncate text-right" title={instance.statusReason}>{statusLabel}{instance.statusReason ? ` · ${instance.statusReason}` : ''}</dd>
            {nodeName && (
              <>
                <dt className="text-muted-foreground/70">{t('serverConsole.settingsContextNode', { defaultValue: '节点' })}</dt>
                <dd className="truncate text-right">{nodeName}</dd>
              </>
            )}
            {instance.pid && instance.pid > 0 && (
              <>
                <dt className="text-muted-foreground/70">PID</dt>
                <dd className="truncate text-right font-mono">{instance.pid}</dd>
              </>
            )}
            <dt className="text-muted-foreground/70">{t('serverConsole.settingsContextWrite')}</dt>
            <dd className={cn('truncate text-right', !canWrite && 'text-status-warning')}>
              {canWrite ? t('serverConsole.settingsWritable') : t('serverConsole.settingsReadOnly')}
            </dd>
            <dt className="text-muted-foreground/70">{t('serverConsole.settingsContextPort')}</dt>
            <dd className="truncate text-right font-mono">{instance.serverPort || '—'}</dd>
          </dl>
        </div>
      </aside>

      <section
        data-testid={`instance-settings-${activeSection}`}
        className="min-w-0 space-y-3"
        aria-label={t(SECTION_LABEL_KEY[activeSection])}
      >
        <DraftSection key={`launch:${instance.id}`} active={activeSection === 'launch'}>
          <LaunchWriteContext value={canWrite}>{launch}</LaunchWriteContext>
        </DraftSection>
        <DraftSection key={`env:${instance.id}`} active={activeSection === 'env'}>
          {env}
        </DraftSection>
        <DraftSection key={`config:${instance.id}`} active={activeSection === 'config'}>
          {config}
        </DraftSection>
        {activeSection !== 'launch' && activeSection !== 'env' && activeSection !== 'config' && panes[activeSection]}
      </section>
    </div>
  )
}

/** 设置页顶部摘要项（概览分区使用）。 */
export function SettingsMetricCard({
  label,
  value,
  note,
  tone = 'neutral',
  testId,
}: {
  label: string
  value: string
  note?: string
  tone?: 'green' | 'amber' | 'danger' | 'neutral'
  testId?: string
}) {
  return (
    <div
      data-testid={testId}
      className="min-w-0 rounded-xl border border-border/70 bg-card px-3 py-2.5 shadow-xs"
    >
      <p className="text-[10px] text-muted-foreground">{label}</p>
      <p
        className={cn(
          'mt-1 truncate text-base font-semibold tracking-[-.02em]',
          tone === 'green' && 'text-status-success',
          tone === 'amber' && 'text-status-warning',
          tone === 'danger' && 'text-status-danger',
          tone === 'neutral' && 'text-foreground',
        )}
        title={value}
      >
        {value}
      </p>
      {note && (
        <p className="mt-1 truncate text-[10px] text-muted-foreground" title={note}>
          {note}
        </p>
      )}
    </div>
  )
}

/** 概览健康检查行：可跳到对应分区，保持原有 testId 方便回归。 */
export function SettingsCheckRow({
  label,
  note,
  value,
  tone,
  onClick,
  testId,
}: {
  label: string
  note: string
  value: string
  tone?: 'good' | 'warn'
  onClick?: () => void
  testId?: string
}) {
  return (
    <button
      type="button"
      data-testid={testId}
      onClick={onClick}
      className="flex w-full items-center gap-2.5 rounded-lg px-1.5 py-2 text-left transition-colors hover:bg-muted/45"
    >
      <span
        className={cn(
          'flex size-6 shrink-0 items-center justify-center rounded-lg',
          tone === 'warn' ? 'bg-status-warning/12 text-status-warning' : 'bg-status-success/12 text-status-success',
        )}
      >
        <Check className="size-3.5" aria-hidden="true" />
      </span>
      <span className="flex min-w-0 flex-1 flex-col">
        <span className="truncate text-xs font-medium text-foreground">{label}</span>
        <span className="truncate text-[10px] text-muted-foreground">{note}</span>
      </span>
      <span className="hidden min-w-0 shrink-0 truncate text-right text-[11px] text-muted-foreground sm:block sm:max-w-[45%]">
        {value}
      </span>
      <ChevronDown className="size-3.5 shrink-0 -rotate-90 text-muted-foreground/60" aria-hidden="true" />
    </button>
  )
}

/** 概览页步骤行。 */
export function SettingsStepRow({ index, title, description }: { index: string; title: string; description: string }) {
  return (
    <div className="flex gap-2.5 py-2">
      <span className="mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full bg-primary/10 text-[10px] font-semibold text-primary">
        {index}
      </span>
      <div className="min-w-0">
        <div className="text-xs font-medium text-foreground">{title}</div>
        <div className="mt-0.5 text-[10px] leading-4 text-muted-foreground">{description}</div>
      </div>
    </div>
  )
}

/** 区块小标题（不是一级标题，避免设置页出现重复大标题）。 */
export function SettingsBlockTitle({
  title,
  subtitle,
  actions,
}: {
  title: string
  subtitle?: string
  actions?: ReactNode
}) {
  return (
    <div className="flex flex-wrap items-start justify-between gap-2">
      <div className="min-w-0">
        <h3 className="text-xs font-semibold text-foreground">{title}</h3>
        {subtitle && <p className="mt-0.5 text-[10px] text-muted-foreground">{subtitle}</p>}
      </div>
      {actions && <div className="flex shrink-0 items-center gap-2">{actions}</div>}
    </div>
  )
}

/** 通用主按钮封装：给各分区统一按钮密度。 */
export function SettingsButton({
  children,
  variant = 'outline',
  onClick,
  disabled,
  testId,
  title,
  type = 'button',
}: {
  children: ReactNode
  variant?: 'primary' | 'outline' | 'ghost'
  onClick?: () => void
  disabled?: boolean
  testId?: string
  title?: string
  type?: 'button' | 'submit'
}) {
  return (
    <Button
      type={type}
      size="sm"
      variant={variant === 'primary' ? 'default' : variant === 'ghost' ? 'ghost' : 'outline'}
      onClick={onClick}
      disabled={disabled}
      title={title}
      data-testid={testId}
    >
      {children}
    </Button>
  )
}
