import { Activity, ArrowUpWideNarrow, CircleCheck, Cpu, HardDrive, MemoryStick, Plus, RefreshCw, Search, Server, WifiOff, Wrench, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import { PageHeader, Segment, Segments } from '@jianmanager/ui/components/layout'
import { Popover, PopoverContent, PopoverTrigger } from '@jianmanager/ui/components/popover'
import type { NodeStatusFilter } from '@/lib/nodes/node-list'
import type { NodeClusterSummary } from '@/lib/nodes/node-summary'
import type { NodeInfo } from '@/lib/nodes/node-types'
import { NodeRuntimeOverview } from './NodeRuntimeOverview'
import { NodeUsageKpiCard } from './NodeUsageKpiCard'

interface Props {
  nodes: NodeInfo[]
  summary: NodeClusterSummary
  archive: boolean
  layout: 'card' | 'list'
  status: NodeStatusFilter
  query: string
  attention: boolean
  fetching: boolean
  unavailable: boolean
  onRefresh: () => void
  onAdd?: () => void
  onStatus: (status: NodeStatusFilter) => void
  onView: (view: 'active' | 'archive') => void
  onLayout: (layout: 'card' | 'list') => void
  onQuery: (query: string) => void
  onAttention: () => void
}

/** 列表只保留一套可筛选的状态计数。历史趋势按需打开，不挤占节点工作区。 */
export default function NodeListToolbar({
  nodes, summary, archive, layout, status, query, attention, fetching, unavailable,
  onRefresh, onAdd, onStatus, onView, onLayout, onQuery, onAttention,
}: Props) {
  const { t } = useTranslation()
  const counters = [
    { key: 'total', filter: 'all', count: summary.total, icon: Server, tone: 'text-foreground' },
    { key: 'online', filter: 'online', count: summary.online, icon: CircleCheck, tone: 'text-status-success' },
    { key: 'offline', filter: 'offline', count: summary.offline, icon: WifiOff, tone: 'text-status-danger' },
    { key: 'maintenance', filter: 'maintenance', count: summary.maintenance, icon: Wrench, tone: 'text-status-warning' },
  ] as const
  const gauges = [
    { key: 'cpu', value: summary.cpuPct, icon: Cpu, label: t('nodes.avgCpu'), hint: t('nodes.avgCpuHint') },
    { key: 'mem', value: summary.memPct, icon: MemoryStick, label: t('nodes.avgMem'), hint: t('nodes.avgMemHint') },
    { key: 'disk', value: summary.diskPct, icon: HardDrive, label: t('nodes.avgDisk'), hint: t('nodes.avgDiskHint') },
  ]
  return (
    <>
      <PageHeader
        title={t('nodes.title')} description={t('nodes.subtitle')}
        className="jm-list-header max-[380px]:[&>div]:gap-1 max-[380px]:[&_h1]:text-lg"
        actions={(
          <>
            {!archive && (
              <Popover>
                <PopoverTrigger asChild>
                  <Button variant="outline" title={t('nodes.runtimeOverview')} aria-label={t('nodes.runtimeOverview')} className="h-9 gap-1.5 px-2.5">
                    <Activity className="size-4" />
                    <span className="jm-extra-label hidden lg:inline">{t('nodes.runtimeOverview')}</span>
                  </Button>
                </PopoverTrigger>
                <PopoverContent align="end" collisionPadding={10} className="max-h-[var(--radix-popover-content-available-height)] w-[min(56rem,calc(100vw-1.5rem))] overflow-auto p-0">
                  <NodeRuntimeOverview nodes={nodes} summary={summary} />
                </PopoverContent>
              </Popover>
            )}
            <Button variant="outline" title={t('nodes.refreshList')} aria-label={t('nodes.refreshList')} disabled={fetching} onClick={onRefresh} className="size-9 p-0">
              <RefreshCw className={cn('size-4', fetching && 'animate-spin motion-reduce:animate-none')} />
            </Button>
            {onAdd && (
              <Button onClick={onAdd} aria-label={t('nodes.enroll.addNode')} title={t('nodes.enroll.addNode')} className="h-9 gap-1.5 px-2.5">
                <Plus className="size-4" /><span className="jm-create-label max-[363px]:hidden">{t('nodes.enroll.addNode')}</span>
              </Button>
            )}
          </>
        )}
      />
      {!archive && (
        <div role="group" aria-label={t('nodes.summaryLabel')} className="jm-status-strip grid grid-cols-4 gap-2 xl:grid-cols-[repeat(4,minmax(0,1fr))_repeat(3,minmax(0,0.72fr))]">
          {counters.map(({ key, count, filter, icon: Icon, tone }) => {
            const current = filter === status
            const label = t('nodes.' + key)
            const value = unavailable ? '—' : count.toLocaleString()
            return (
              <div key={key} data-testid={'nodes-kpi-' + key} className="min-w-0">
                <button
                  type="button" data-slot="stat-card" aria-pressed={current}
                  aria-label={label + ' ' + value} title={label}
                  onClick={() => onStatus(current ? 'all' : filter)}
                  className={cn(
                    'flex size-full min-w-0 flex-col items-center justify-center gap-0.5 rounded-lg border px-1 py-1.5 text-xs transition-colors md:flex-row md:gap-2 md:px-3 md:py-2.5',
                    current ? 'border-primary/60 bg-primary/5 text-primary' : 'bg-card hover:bg-accent/50',
                  )}
                >
                  <Icon className={cn('hidden size-4 shrink-0 md:block', current ? 'text-primary' : tone)} aria-hidden />
                  <span className="max-w-full truncate font-medium md:text-[13px]">{label}</span>
                  <span className="truncate text-base font-semibold leading-5 tabular-nums md:ml-auto md:text-lg">{value}</span>
                </button>
              </div>
            )
          })}
          {gauges.map(({ key, ...gauge }) => (
            <div key={key} data-testid={'nodes-kpi-' + key} className="hidden min-w-0 xl:block">
              <NodeUsageKpiCard {...gauge} />
            </div>
          ))}
        </div>
      )}
      <div className="jm-filter-panel jm-filter-row flex flex-wrap items-center gap-2">
        <div className="relative min-w-0 basis-full lg:max-w-sm lg:flex-1">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input type="search" value={query} onChange={e => onQuery(e.target.value)} className="h-9 pl-8 pr-9 [&::-webkit-search-cancel-button]:hidden"
            placeholder={t('nodes.searchPlaceholder')} aria-label={t('nodes.searchPlaceholder')} />
          {query && (
            <Button type="button" size="icon" variant="ghost" className="absolute right-0 top-0 size-9" aria-label={t('nodes.resetSearch')} onClick={() => onQuery('')}>
              <X className="size-4" />
            </Button>
          )}
        </div>
        <Segments role="tablist" aria-label={t('nodes.viewSwitch')} className="lg:ml-auto [&_button]:min-h-8">
          <Segment active={!archive} onClick={() => onView('active')} role="tab" aria-selected={!archive}>{t('nodes.viewActive')}</Segment>
          <Segment active={archive} onClick={() => onView('archive')} role="tab" aria-selected={archive}>{t('nodes.viewArchive')}</Segment>
        </Segments>
        {!archive && (
          <>
            <Button
              variant={attention ? 'default' : 'outline'} size="sm" aria-pressed={attention}
              className="h-9 gap-1 px-2" aria-label={t('nodes.attentionSort')} onClick={onAttention} title={t('nodes.attentionSortHint')}
            >
              <ArrowUpWideNarrow className="size-4" /><span className="jm-attention-sort max-[375px]:hidden">{t('nodes.attentionSort')}</span>
            </Button>
            <Segments role="tablist" aria-label={t('nodes.layoutSwitch')} className="max-lg:ml-auto [&_button]:min-h-8">
              <Segment active={layout === 'list'} onClick={() => onLayout('list')} role="tab" aria-selected={layout === 'list'}>{t('nodes.layoutList')}</Segment>
              <Segment active={layout === 'card'} onClick={() => onLayout('card')} role="tab" aria-selected={layout === 'card'}>{t('nodes.layoutCard')}</Segment>
            </Segments>
          </>
        )}
      </div>
    </>
  )
}
