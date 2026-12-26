import { useTranslation } from 'react-i18next'
import { Activity, Cpu, Database, HardDrive } from 'lucide-react'
import type { LucideIcon } from 'lucide-react'

import { Button } from '@jianmanager/ui/components/button'
import { cn } from '@jianmanager/ui'
import type { InstanceQuotaStatus } from '@/lib/instances/quota-status'

export interface QuotaPanelProps {
  /** 配额快照（应用侧取数；未加载/失败时为 undefined）。 */
  quota?: InstanceQuotaStatus
  isLoading?: boolean
  isError?: boolean
  /** 失败重试（应用侧 refetch）。 */
  onRetry?: () => void
}

/** 
 * 实例「配额」区：限额（含来源）+ 实时用量 + 强制状态。
 *
 * 为什么需要这一区：限额此前只在「创建时/启动时」生效，运行期完全不强制——
 * 运维看不到「这个实例的 CPU/内存上限是多少、现在用了多少、有没有被强制」。
 * 此处三件事一次讲清，并把**来源**标出来（实例级 / 组派生 / 不限），
 * 否则运维改实例级限额却发现没生效（被组值覆盖或相反）会无从解释。
 *
 * 还展示**待收紧限额**与 `enforceStateScope`：`enforced*` 是**本进程内**的观察结果
 * （进程重启后重新累积），不写明会被误读为「从未超限」；throttle 档登记的收紧限额
 * 只在下次启动生效，不展示则运维无法判断「到底有没有待生效的改动」。
 *
 * 诚实边界（与后端一致）：非 docker 模式不支持内核级限流，CPU 超限只能告警；
 * 面板如实标注，不假装有限流能力。
 *
 * 取数由 props 注入：本视图不触达 api。
 */
export function QuotaPanel({ quota, isLoading, isError, onRetry }: QuotaPanelProps) {
  const { t } = useTranslation()
  // 四态齐全：loading / error / 有数据 /（本面板无空态语义，字段恒有值）。
  // 原来只取 isLoading 且用 `isLoading || !quota` 兜底：请求失败后 isLoading 转 false
  // 但 data 恒为 undefined → 面板**永久停在「加载中…」**，运维永远等不到结果也看不到失败原因。
  const pendingThrottle = !!quota && (quota.throttleCpuLimit > 0 || quota.throttleMemLimitMb > 0)
  const unknownUsage = t('serverConsole.quotaUnknown', { defaultValue: '未知' })
  // CPU/RSS 的 0 只有在采集成功时才是真实占用；缺测必须显示未知，不能把读取失败伪装成空闲。
  const cpuUsage = quota ? (quota.cpuAvailable ? `${quota.cpuPercent.toFixed(1)}%` : unknownUsage) : ''
  const rssUsage = quota ? (quota.rssAvailable ? formatMiB(quota.rssBytes) : unknownUsage) : ''
  const modeLabel = quota
    ? t(`serverConsole.quotaMode.${quota.enforceMode}`, { defaultValue: quota.enforceMode })
    : ''

  return (
    <div data-testid="quota-panel" className="min-w-0 space-y-3">
      {isLoading ? (
        <div className="rounded-xl border border-border/70 bg-card px-3 py-3 text-xs text-muted-foreground">
          {t('common.loading')}
        </div>
      ) : isError ? (
        /* 读失败必须显式说出，绝不回落到「加载中」或「不限」——后者会让运维以为配额没生效。 */
        <div
          data-testid="quota-error"
          className="flex flex-wrap items-center gap-2 rounded-xl border border-status-danger/30 bg-status-danger/[0.06] px-3 py-2.5 text-xs"
        >
          <p className="text-status-danger">{t('serverConsole.quotaLoadFailed')}</p>
          <Button type="button" variant="outline" size="sm" onClick={() => onRetry?.()}>
            {t('common.refresh')}
          </Button>
        </div>
      ) : !quota ? (
        <div className="rounded-xl border border-border/70 bg-card px-3 py-3 text-xs text-muted-foreground">
          {t('common.noData')}
        </div>
      ) : (
        <>
          <div
            data-testid="quota-summary"
            className="flex flex-wrap items-center gap-2 rounded-xl border border-border/70 bg-muted/20 px-3 py-2 text-xs"
          >
            <span data-testid="quota-summary-usage" className="font-mono text-[11px] text-muted-foreground">
              CPU {cpuUsage} / {quota.cpuCores > 0 ? `${quota.cpuCores} ${t('serverConsole.quotaCores')}` : t('serverConsole.quotaUnlimited')}
              {' · '}
              {t('serverConsole.quotaMemory')} {rssUsage} / {quota.memLimitMb > 0 ? `${quota.memLimitMb} MiB` : t('serverConsole.quotaUnlimited')}
              {' · '}
              {t('serverConsole.quotaDisk')} {formatMiB(quota.diskBytes)} / {quota.diskLimitMb > 0 ? `${quota.diskLimitMb} MiB` : t('serverConsole.quotaUnlimited')}
            </span>
            <span
              data-testid="quota-mode"
              className="rounded-full border border-border/70 bg-background px-2 py-0.5 text-[10px] font-medium text-muted-foreground"
            >
              {modeLabel}
            </span>
            {quota.enforcedCpu || quota.enforcedMem || quota.enforcedDisk ? (
              <span className="rounded-full bg-status-warning/10 px-2 py-0.5 text-[10px] font-medium text-status-warning">
                {t('serverConsole.quotaEnforced')}
              </span>
            ) : null}
            {pendingThrottle ? (
              <span className="rounded-full bg-status-warning/10 px-2 py-0.5 text-[10px] font-medium text-status-warning">
                {t('serverConsole.quotaPendingSummary', { defaultValue: '待收紧 · 下次启动生效' })}
              </span>
            ) : null}
            <span className="ml-auto inline-flex items-center gap-1 text-[10px] text-muted-foreground">
              <Activity className="size-3" aria-hidden="true" />
              {t('serverConsole.quotaStatusRuntime', { defaultValue: '运行期状态' })}
            </span>
          </div>

          <QuotaDetails quota={quota} cpuUsage={cpuUsage} rssUsage={rssUsage} pendingThrottle={pendingThrottle} />
        </>
      )}
    </div>
  )
}

/** 三资源指标卡 + 详细配额语义（可展开，默认只展示摘要）。 */
function QuotaDetails({
  quota,
  cpuUsage,
  rssUsage,
  pendingThrottle,
}: {
  quota: InstanceQuotaStatus
  cpuUsage: string
  rssUsage: string
  pendingThrottle: boolean
}) {
  const { t } = useTranslation()
  const cards: QuotaCardData[] = [
    {
      key: 'cpu',
      label: t('serverConsole.quotaCpu'),
      usage: cpuUsage,
      limit: quota.cpuCores > 0 ? `${quota.cpuCores} ${t('serverConsole.quotaCores')}` : t('serverConsole.quotaUnlimited'),
      source: quota.cpuSource,
      enforced: quota.enforcedCpu,
      icon: Cpu,
      percent: quota.cpuAvailable && quota.cpuCores > 0 ? quota.cpuPercent : null,
    },
    {
      key: 'mem',
      label: t('serverConsole.quotaMemory'),
      usage: rssUsage,
      limit: quota.memLimitMb > 0 ? `${quota.memLimitMb} MiB` : t('serverConsole.quotaUnlimited'),
      source: quota.memSource,
      enforced: quota.enforcedMem,
      icon: HardDrive,
      percent: quota.rssAvailable && quota.memLimitMb > 0 ? (quota.rssBytes / (quota.memLimitMb * 1024 * 1024)) * 100 : null,
    },
    {
      key: 'disk',
      label: t('serverConsole.quotaDisk'),
      usage: formatMiB(quota.diskBytes),
      limit: quota.diskLimitMb > 0 ? `${quota.diskLimitMb} MiB` : t('serverConsole.quotaUnlimited'),
      source: quota.diskSource,
      enforced: quota.enforcedDisk,
      icon: Database,
      percent: quota.diskLimitMb > 0 ? (quota.diskBytes / (quota.diskLimitMb * 1024 * 1024)) * 100 : null,
    },
  ]

  return (
    <div className="min-w-0 space-y-3">
      <ul className="grid min-w-0 grid-cols-1 gap-2.5 sm:grid-cols-3">
        {cards.map((card) => (
          <QuotaCard
            key={card.key}
            label={card.label}
            usage={card.usage}
            limit={card.limit}
            source={card.source}
            enforced={card.enforced}
            icon={card.icon}
            percent={card.percent}
          />
        ))}
      </ul>

      <details data-testid="quota-details" className="group rounded-xl border border-border/70 bg-card text-[11px]">
        <summary
          role="button"
          className="flex cursor-pointer items-center justify-between gap-2 px-3 py-2 text-muted-foreground transition-colors hover:text-foreground"
        >
          <span>{t('serverConsole.quotaDetails', { defaultValue: '查看配额详情' })}</span>
        </summary>
        <div className="space-y-2 border-t border-border/60 px-3 py-2.5">
          <p data-testid="quota-limit-summary" className="font-mono text-[10px] text-muted-foreground">
            CPU {cpuUsage} / {quota.cpuCores > 0 ? `${quota.cpuCores} ${t('serverConsole.quotaCores')}` : t('serverConsole.quotaUnlimited')}
            {' · '}
            {t('serverConsole.quotaMemory')} {rssUsage} / {quota.memLimitMb > 0 ? `${quota.memLimitMb} MiB` : t('serverConsole.quotaUnlimited')}
            {' · '}
            {t('serverConsole.quotaDisk')} {formatMiB(quota.diskBytes)} / {quota.diskLimitMb > 0 ? `${quota.diskLimitMb} MiB` : t('serverConsole.quotaUnlimited')}
          </p>
          <p className="text-muted-foreground">{t('serverConsole.quotaHint')}</p>
          {!quota.supportedThrottle && (
            <p data-testid="quota-throttle-unsupported" className="text-status-warning">
              {t('serverConsole.quotaThrottleUnsupported')}
            </p>
          )}
          {quota.sampleNote && <p className="text-muted-foreground">{quota.sampleNote}</p>}
          {pendingThrottle && (
            <p data-testid="quota-throttle-pending" className="text-status-warning">
              {t('serverConsole.quotaThrottlePending', {
                cpu: quota.throttleCpuLimit > 0 ? `${quota.throttleCpuLimit} ${t('serverConsole.quotaCores')}` : t('serverConsole.quotaNone'),
                mem: quota.throttleMemLimitMb > 0 ? `${quota.throttleMemLimitMb} MiB` : t('serverConsole.quotaNone'),
              })}
            </p>
          )}
          {quota.enforceStateScope && (
            <p data-testid="quota-enforce-scope" className="text-muted-foreground">
              {t('serverConsole.quotaEnforceStateScope', { scope: quota.enforceStateScope })}
            </p>
          )}
          <p className="text-muted-foreground">{t('serverConsole.quotaWriteHint')}</p>
        </div>
      </details>
    </div>
  )
}

interface QuotaCardData {
  key: string
  label: string
  usage: string
  limit: string
  source: string
  enforced: boolean
  icon: LucideIcon
  percent: number | null
}

function QuotaCard({ label, usage, limit, source, enforced, icon: Icon, percent }: QuotaCardData) {
  const { t } = useTranslation()
  const hasLimit = limit !== t('serverConsole.quotaUnlimited')
  const ratio = percent != null && Number.isFinite(percent) ? Math.max(0, Math.min(100, Math.round(percent))) : null
  const warn = ratio != null && ratio >= 80
  return (
    <li
      data-testid={`quota-card-${label}`}
      className="min-w-0 rounded-xl border border-border/70 bg-card px-3 py-2.5 shadow-xs"
    >
      <div className="flex items-center gap-2">
        <span className="flex size-6 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
          <Icon className="size-3.5" aria-hidden="true" />
        </span>
        <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground">{label}</span>
        {enforced && (
          <span data-testid="quota-enforced" className="rounded-full bg-status-warning/10 px-1.5 py-0.5 text-[9px] font-medium text-status-warning">
            {t('serverConsole.quotaEnforced')}
          </span>
        )}
      </div>
      <div className="mt-2 flex min-w-0 items-baseline gap-1">
        <span className={cn('truncate text-lg font-semibold tracking-[-.03em]', warn ? 'text-status-warning' : 'text-foreground')}>
          {usage}
        </span>
        <span className="min-w-0 truncate text-[10px] text-muted-foreground">/ {limit}</span>
      </div>
      <div className="mt-1.5 flex items-center gap-1.5">
        <span className="rounded-full bg-muted px-1.5 py-0.5 text-[9px] text-muted-foreground">
          {t(`serverConsole.quotaSource.${source}`, { defaultValue: source })}
        </span>
        {hasLimit && ratio != null && (
          <span className="truncate text-[9px] text-muted-foreground">{ratio}%</span>
        )}
      </div>
      {hasLimit && (
        <div className="mt-2 h-1.5 overflow-hidden rounded-full bg-muted/70">
          <span
            className={cn('block h-full rounded-full bg-primary', warn && 'bg-status-warning')}
            style={{ width: `${ratio ?? 0}%` }}
          />
        </div>
      )}
    </li>
  )
}

/** 字节 → MiB/GiB 文本（用量列）。 */
function formatMiB(bytes: number): string {
  if (bytes <= 0) return '—'
  const mib = bytes / (1024 * 1024)
  if (mib < 1024) return `${mib.toFixed(1)} MiB`
  return `${(mib / 1024).toFixed(2)} GiB`
}
