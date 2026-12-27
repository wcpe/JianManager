/**
 * 首页「需处理」点名清单卡。
 *
 * 这是「异常优先」重排的核心区块：进首页第一眼就看到「有没有事、什么事」——
 * 逐条列出哪台崩了 / 哪台在告警 / 哪个任务失败，每条带名称、原因、相对时间与跳转，点开去修。
 *
 * 与页眉铃铛的关系：两者共用同一份 `AttentionEntry` 数据与 `buildAttentionEntries` 组装逻辑、
 * 同一个 `AttentionPreviewRow` 行组件，差别只在呈现——页眉是「任意页面点开才见」的下拉，
 * 这里是「进首页不点开就见」的首屏清单；本卡额外补了相对时间列（页眉没有），让紧急度判断更准。
 *
 * 降级语义：
 * - 三路取数全败 → 整卡错误态（不影响其他卡）；
 * - 只有部分来源失败 → 保留已加载条目，并显示「部分来源未加载」提示；
 *   此时**不得**宣布「一切正常」——没取到不等于没异常；
 * - 三路都成功且为空 → 才显示「一切正常」的正向空态（是结论，不是空白）；
 * - 最多显示前 5 条，超出显示「还有 N 项未显示」，「查看全部」去对应页面处理。
 */
import { useTranslation } from 'react-i18next'
import type { TFunction } from 'i18next'
import { AlertTriangle, CheckCircle2 } from 'lucide-react'
import type { ReactNode } from 'react'

import { Panel } from '@jianmanager/ui/components/panel'
import type { AttentionEntry, AttentionSourceKind } from '@/lib/console/attention'
import { formatDurationMagnitude, formatRelativeTime } from '@/lib/console/attention'
import { AttentionPreviewRow } from '@/components/views/console/NotificationBell'
import { OverviewLink, type OverviewLinkArgs } from '@/components/views/overview/OverviewPageView'

/** 清单最多显示几条（其余走「查看全部」）。与页眉下拉预览窗口一致。 */
const ATTENTION_LIST_LIMIT = 5

/** 失败来源名称的兜底文案（i18n 缺键时用；键为 `dashboard.attentionSource.<kind>`）。 */
const SOURCE_FALLBACK: Record<AttentionSourceKind, string> = {
  instance: '崩溃实例',
  task: '失败任务',
  alert: '告警',
}

/**
 * 行内时间文案：进行中的异常讲「持续多久」，已终结的事件讲「多久前发生」。
 *
 * 【为什么分两种语义】清单里混着两类条目：
 * - 崩溃实例 / 未恢复告警是**仍在持续**的问题——「已持续 3 小时」比「3 小时前」更能
 *   传达紧迫度（持续越久越该先修）；
 * - 失败任务是**已终结**的事件——任务不会「持续失败」，它是在某个时刻失败的，
 *   此时「3 小时前」才是人话。
 * 文案量级部分走 `formatDurationMagnitude`（不带方向词），避免拼出「持续 3 分钟前」的病句。
 */
function attentionTimeText(entry: AttentionEntry, locale: string, t: TFunction): string {
  if (!entry.at) return ''
  if (entry.kind === 'task') {
    // 失败任务是点状事件：updatedAt 是它失败（终止）的时刻。
    return formatRelativeTime(entry.at, locale)
  }
  const magnitude = formatDurationMagnitude(entry.at, locale)
  if (!magnitude) return ''
  return t('dashboard.attentionOngoingFor', { duration: magnitude, defaultValue: '持续 {{duration}}' })
}

export interface OverviewAttentionCardProps {
  /** 已排序的「需要处理」条目（容器经 buildAttentionEntries 组装）。 */
  entries: AttentionEntry[]
  /** 未处理总数（三路服务端 total 之和，用于标题计数与「还有 N 项」；可能大于 entries.length）。 */
  total: number
  /** 取数中。 */
  isLoading: boolean
  /** 取数失败（本卡局部降级）。 */
  isError: boolean
  /**
   * 局部失败的来源（崩溃实例 / 失败任务 / 告警）。空或缺省表示三路都成功；
   * 三路全败时应由 `isError` 表达，本字段此时不再重复渲染提示。
   */
  failedSources?: AttentionSourceKind[]
  /** 打开单条（跳去修）。 */
  onOpen: (entry: AttentionEntry) => void
  /** 「查看全部」目标地址（默认 /alerts，三类里最全的聚合页）。 */
  viewAllHref?: string
  /** 链接渲染插槽（「查看全部」）。 */
  renderLink?: (args: OverviewLinkArgs) => ReactNode
}

export function OverviewAttentionCard({
  entries,
  total,
  isLoading,
  isError,
  failedSources = [],
  onOpen,
  viewAllHref = '/alerts',
  renderLink,
}: OverviewAttentionCardProps) {
  const { t, i18n } = useTranslation()
  const visible = entries.slice(0, ATTENTION_LIST_LIMIT)
  // 「还有 N 项」以总数为准而不是已加载条数：加载窗口是 5，但真实未处理可能更多。
  const rest = Math.max(0, total - visible.length)

  /** 局部失败：三路全败走整卡错误态，故这里排除 `isError`。 */
  const partialFailure = !isError && failedSources.length > 0
  /** 失败来源的本地化名称（用于提示里点名哪些来源没取到）。 */
  const failedSourceText = failedSources
    .map((kind) => t(`dashboard.attentionSource.${kind}`, SOURCE_FALLBACK[kind]))
    .join(' / ')

  // 标题计数：有数据时用总数；加载/失败时不报数（不报「0 项」这种与事实相反的结论）。
  const titleCount = !isLoading && !isError && total > 0 ? ` (${total})` : ''

  /*
    图标/计数的红色是**条件化**的：只有清单里真的含崩溃实例（kind='instance'，rank 0
    恒排在最前、不会被窗口截掉）才染红；只是告警/失败任务时用警告橙——
    红色留给「有东西崩了」这个最严重的信号，否则普通告警也把图标染红，
    红色在页面上失去信号价值（用户反馈：没有崩溃就不要红色）。
    局部失败也要用警告橙：它不是「一切正常」，但也不能抢崩溃的红色。
  */
  const hasCrash = entries.some((e) => e.kind === 'instance')
  const hasEntries = entries.length > 0
  const headerTone = hasCrash ? 'danger' : hasEntries || partialFailure ? 'warning' : 'neutral'
  const countColor = hasCrash ? 'text-status-danger' : 'text-status-warning'

  return (
    <Panel
      data-testid="overview-attention"
      tone={headerTone}
      icon={<AlertTriangle className="size-3.5" />}
      title={
        <>
          {t('dashboard.attention', '需处理')}
          {titleCount && <span className={`tabular-nums ${countColor}`}>{titleCount}</span>}
        </>
      }
      actions={
        <OverviewLink href={viewAllHref} className="text-xs text-muted-foreground hover:text-foreground" renderLink={renderLink}>
          {t('header.viewAll', '查看全部')}
        </OverviewLink>
      }
      bodyClassName="p-0"
      className="min-w-0 overflow-hidden"
    >
      {isError ? (
        <p className="py-6 text-center text-sm text-destructive">{t('dashboard.attentionUnavailable', '异常信息加载失败')}</p>
      ) : isLoading ? (
        <p className="py-6 text-center text-sm text-muted-foreground">{t('common.loading')}</p>
      ) : (
        <>
          {/*
            局部失败的提示：只报「哪些来源没取到」，不把成功部分的空当成「一切正常」。
            空列表时文案说明「无法确认是否一切正常」；有已加载条目时说明「展示可能不完整」。
            放在清单最上方：先交代数据完整性，再让用户看条目。
          */}
          {partialFailure && (
            <p
              data-testid="attention-partial-error"
              role="status"
              className="flex items-center gap-1.5 border-b border-status-warning/30 bg-status-warning/10 px-3 py-2 text-xs text-status-warning"
            >
              <AlertTriangle className="size-3.5 shrink-0" aria-hidden />
              <span>
                {entries.length === 0
                  ? t('dashboard.attentionPartialUnknown', {
                      sources: failedSourceText,
                      defaultValue: '部分来源加载失败（{{sources}}），无法确认是否一切正常',
                    })
                  : t('dashboard.attentionPartialFailed', {
                      sources: failedSourceText,
                      defaultValue: '部分来源加载失败（{{sources}}），展示内容可能不完整',
                    })}
              </span>
            </p>
          )}
          {entries.length === 0 ? (
            // 只有**三路都成功且确实为空**才宣布「一切正常」；局部失败已在上方给出提示。
            partialFailure ? null : (
              // 无异常是「结论」不是「空白」：明确告诉用户「此刻没有要动手的事」，
              // 否则一张空卡会被读成「这块是不是坏了」。
              <p className="flex items-center justify-center gap-1.5 py-6 text-sm text-status-success">
                <CheckCircle2 className="size-4" aria-hidden />
                {t('dashboard.allNormal', '一切正常，没有需要处理的事')}
              </p>
            )
          ) : (
            <>
              {/*
                清单不设高度上限、不做卡内滚动：条数本身已被 ATTENTION_LIST_LIMIT 收到 5 条
                （其余走「查看全部」），整页也已是滚动态——再加 max-h 等于把设计上限 5 条
                又压成可视 3 条，用户实测「被压缩」。曾经的上限是 fixed 视口时代的妥协。
              */}
              <div>
                {visible.map((entry) => (
                  <AttentionPreviewRow
                    key={entry.key}
                    entry={entry}
                    timeText={attentionTimeText(entry, i18n.language, t) || undefined}
                    onOpen={() => onOpen(entry)}
                  />
                ))}
              </div>
              {rest > 0 && (
                <div className="border-t px-3 py-1.5 text-[11px] text-muted-foreground">
                  {t('header.attentionMore', { count: rest, defaultValue: '还有 {{count}} 项未显示' })}
                </div>
              )}
            </>
          )}
        </>
      )}
    </Panel>
  )
}
