import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import type { Bounded, ProbeServerState, ServerSection, ServerStateResponse, JvmSection, ClassloaderSection, SchedulerSection, ListenersSection, WorldEntry } from '@/lib/console/server-state'
import { Panel } from '@jianmanager/ui/components/panel'
import { Button } from '@jianmanager/ui/components/button'
import { Segment, Segments } from '@jianmanager/ui/components/layout'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@jianmanager/ui/components/table'
import { cn } from '@jianmanager/ui'
import { formatFileSize } from '@/lib/shared/format-file-size'

/** 默认折叠阈值：有界列表超过此数量时默认仅展示前 N 行，余下点「展开全部」纯前端切片（不二次请求）。 */
const COLLAPSE_THRESHOLD = 20

/** JVM 内存字段的占位：沿用本卡片原有口径，0/缺失显 `0`（而非 `0 B`）。 */
const JVM_BYTES_FALLBACK = { fallback: '0' } as const

/** 部分自编译服务端没有构建号，但仍会在版本串中提供 Minecraft 版本。 */
function serverVersion(value?: string) {
  const version = value?.trim()
  if (!version || version === 'null') return '—'
  return version.replace(/^null\s+\(MC:\s*([^)]+)\)$/, 'Minecraft $1')
}

/** 紧凑键值行（风格）：标签 + 值，缺省值降级为破折号。 */
function KV({ label, value }: { label: string; value: ReactNode }) {
  return (
    <div className="flex items-baseline justify-between gap-3 border-b border-border/40 py-1 last:border-0">
      <span className="shrink-0 text-muted-foreground">{label}</span>
      <span className="text-right font-medium tabular-nums break-all">{value ?? '—'}</span>
    </div>
  )
}

/** 布尔值徽标：true 绿 / false 灰。 */
function Bool({ v }: { v: boolean | undefined }) {
  const { t } = useTranslation()
  if (v == null) return <span className="text-muted-foreground">—</span>
  return (
    <span className={cn(v ? 'text-green-600 dark:text-green-400' : 'text-muted-foreground')}>
      {v ? t('serverState.server.enabled') : t('serverState.server.disabled')}
    </span>
  )
}

/** 分区采集失败时的占位（探针侧某子项 runCatching 降级为 `{ error }`）。 */
function SectionError({ msg }: { msg?: string }) {
  const { t } = useTranslation()
  return <div className="p-2 text-xs text-amber-600 dark:text-amber-400">{msg || t('serverState.sectionError')}</div>
}

/** 
 * 有界列表的密集表（风格大数据折叠不卡）。
 *
 * 探针侧 bounded() 已把超大集合裁剪为 items + total + truncated；前端再对 items 做 UI 折叠：
 * 超 [COLLAPSE_THRESHOLD] 行默认仅渲染前 N 行，点「展开全部」纯前端切片展开（不发二次请求）。
 * truncated 时额外提示「已截断，共 total 项」（真实规模超探针上限，前端无法补全）。
 */
function BoundedTable<T>({
  data,
  columns,
  rowKey,
}: {
  data: Bounded<T> | undefined
  columns: { header: string; cell: (row: T) => ReactNode; className?: string }[]
  rowKey: (row: T, i: number) => string
}) {
  const { t } = useTranslation()
  const [expanded, setExpanded] = useState(false)
  const items = data?.items ?? []
  if (items.length === 0) return <div className="p-2 text-xs text-muted-foreground">—</div>

  const collapsible = items.length > COLLAPSE_THRESHOLD
  const shown = collapsible && !expanded ? items.slice(0, COLLAPSE_THRESHOLD) : items

  return (
    <div>
      {/* Table 自带横向滚动容器，原先手写的 overflow-x-auto 外壳不再需要 */}
      <Table className="text-xs">
        <TableHeader className="bg-muted/40">
          <TableRow>
            {columns.map((c) => (
              <TableHead key={c.header} className={c.className}>
                {c.header}
              </TableHead>
            ))}
          </TableRow>
        </TableHeader>
        <TableBody>
          {shown.map((row, i) => (
            <TableRow key={rowKey(row, i)}>
              {columns.map((c) => (
                <TableCell key={c.header} className={cn('tabular-nums', c.className)}>
                  {c.cell(row)}
                </TableCell>
              ))}
            </TableRow>
          ))}
        </TableBody>
      </Table>
      <div className="flex items-center justify-between gap-2 px-2 py-1 text-meta text-muted-foreground">
        {data?.truncated && <span>{t('serverState.truncatedNote', { total: data.total })}</span>}
        {collapsible && (
          // 表格页脚右侧的「展开全部/收起」：外观是同排纯文字链接，故 invisible + auto。
          // 显式写 text-[11px]（= 原父级 text-meta）：Button 基础类带 text-sm，
          // 且 text-meta 会与 text-primary 一起被 tailwind-merge 判为冲突而丢失，必须落到实值。
          <Button
            type="button"
            variant="invisible"
            size="auto"
            className="ml-auto text-[11px] text-primary hover:underline"
            onClick={() => setExpanded((e) => !e)}
          >
            {expanded ? t('serverState.collapse') : t('serverState.showAll', { total: items.length })}
          </Button>
        )}
      </div>
    </div>
  )
}

/** server 分区：标量键值 + 插件清单密集表。 */
function ServerPanel({ data }: { data: ServerSection | undefined }) {
  const { t } = useTranslation()
  if (!data) return null
  if (data.error) {
    return (
      <Panel title={t('serverState.server.title')}>
        <SectionError msg={data.error} />
      </Panel>
    )
  }
  return (
    <Panel title={t('serverState.server.title')}>
      <div className="grid grid-cols-[repeat(auto-fit,minmax(min(100%,15rem),1fr))] gap-x-6 text-xs">
        <KV label={t('serverState.server.version')} value={serverVersion(data.version)} />
        <KV label={t('serverState.server.bukkitVersion')} value={data.bukkitVersion} />
        <KV label={t('serverState.server.viewDistance')} value={data.viewDistance} />
        <KV label={t('serverState.server.onlineMode')} value={<Bool v={data.onlineMode} />} />
        <KV label={t('serverState.server.whitelist')} value={<Bool v={data.whitelistEnabled} />} />
        <KV label={t('serverState.server.allowNether')} value={<Bool v={data.allowNether} />} />
        <KV label={t('serverState.server.allowEnd')} value={<Bool v={data.allowEnd} />} />
        <KV label={t('serverState.server.motd')} value={data.motd} />
      </div>
      <div className="mt-2">
        <div className="mb-1 text-xs font-medium text-muted-foreground">{t('serverState.server.plugins')}</div>
        <BoundedTable
          data={data.plugins}
          rowKey={(p) => p.name}
          columns={[
            { header: t('serverState.server.pluginName'), cell: (p) => p.name, className: 'whitespace-normal [overflow-wrap:anywhere]' },
            { header: t('serverState.server.pluginVersion'), cell: (p) => p.version, className: 'whitespace-normal [overflow-wrap:anywhere]' },
            {
              header: t('serverState.server.pluginEnabled'),
              cell: (p) => (
                <span className={p.enabled ? 'text-green-600 dark:text-green-400' : 'text-muted-foreground'}>
                  {p.enabled ? t('serverState.server.enabled') : t('serverState.server.disabled')}
                </span>
              ),
            },
          ]}
        />
      </div>
    </Panel>
  )
}

const worldCounters = ['loadedChunks', 'entities', 'tileEntities', 'players'] as const

function hasCount(n: number | null) {
  return n != null && n >= 0
}

/** 无区域样本时仅列出元数据。保留真实的零计数，兼容旧探针的 -1。 */
function WorldsPanel({ data }: { data: Bounded<WorldEntry> | undefined }) {
  const { t } = useTranslation()
  if (!data) return null
  if (!Array.isArray(data.items)) return <Panel title={t('serverState.worlds.title')}><SectionError /></Panel>
  const hasStats = data.items.some((w) => worldCounters.some((key) => hasCount(w[key])))
  const missing = data.items.some((w) => worldCounters.some((key) => !hasCount(w[key])))
  return (
    <Panel title={t('serverState.worlds.title')} bodyClassName="@container">
      <BoundedTable
        data={data}
        rowKey={(w) => w.name}
        columns={[
          {
            header: t('serverState.worlds.name'),
            className: 'whitespace-normal [overflow-wrap:anywhere]',
            cell: (w) => (
              <>
                {w.name}{' '}
                {hasStats && (
                  <span className="block text-[10px] text-muted-foreground @lg:hidden">
                    {w.environment} · {w.difficulty}
                  </span>
                )}
              </>
            ),
          },
          { header: t('serverState.worlds.environment'), cell: (w) => w.environment, className: hasStats ? 'hidden @lg:table-cell' : undefined },
          { header: t('serverState.worlds.difficulty'), cell: (w) => w.difficulty, className: hasStats ? 'hidden @lg:table-cell' : undefined },
          ...(hasStats ? worldCounters.map((key) => ({
            header: t(`serverState.worlds.${key}`),
            cell: (w: WorldEntry) => hasCount(w[key]) ? w[key] : '—',
            className: 'px-1 text-right whitespace-normal @lg:px-2',
          })) : []),
        ]}
      />
      {missing && (
        <p className="px-2 pb-1 text-[11px] text-muted-foreground">
          {hasStats ? t('serverState.worlds.missingCounts') : t('serverState.worlds.noCounts')}
        </p>
      )}
    </Panel>
  )
}

/** jvm 分区：仅保留不与顶部 KPI 重复的 JVM 细节。 */
function JvmPanel({ data }: { data: JvmSection | undefined }) {
  const { t } = useTranslation()
  if (!data) return null
  if (data.error) {
    return <Panel title={t('serverState.jvm.title')}><SectionError msg={data.error} /></Panel>
  }
  return (
    <Panel title={t('serverState.jvm.title')}>
      <div className="grid grid-cols-[repeat(auto-fit,minmax(min(100%,15rem),1fr))] gap-x-6 text-xs">
        <KV label={t('serverState.jvm.name')} value={data.jvmName} />
        <KV label={t('serverState.jvm.vendor')} value={data.jvmVendor} />
        <KV label={t('serverState.jvm.version')} value={data.jvmVersion} />
        <KV label={t('serverState.jvm.processors')} value={data.availableProcessors} />
        <KV label={t('serverState.jvm.heapCommitted')} value={formatFileSize(data.heapCommittedBytes, JVM_BYTES_FALLBACK)} />
        <KV label={t('serverState.jvm.nonHeapUsed')} value={formatFileSize(data.nonHeapUsedBytes, JVM_BYTES_FALLBACK)} />
        <KV label={t('serverState.jvm.daemonThreads')} value={data.daemonThreadCount} />
        <KV label={t('serverState.jvm.peakThreads')} value={data.peakThreadCount} />
      </div>
    </Panel>
  )
}

/** 
 * classloader 专区（重点）：类加载计数 + 各插件类加载器层级链。
 *
 * 计数来自 ClassLoadingMXBean；每插件展示其加载器类名 + parent 链（自顶向下到 bootstrap）。
 */
function ClassloaderPanel({ data }: { data: ClassloaderSection | undefined }) {
  const { t } = useTranslation()
  if (!data) return null
  if (data.error) {
    return <Panel title={t('serverState.classloader.title')}><SectionError msg={data.error} /></Panel>
  }
  return (
    <Panel title={t('serverState.classloader.title')}>
      <div className="grid grid-cols-1 gap-x-6 text-xs sm:grid-cols-3">
        <KV label={t('serverState.classloader.loadedClassCount')} value={data.counts?.loadedClassCount} />
        <KV label={t('serverState.classloader.totalLoadedClassCount')} value={data.counts?.totalLoadedClassCount} />
        <KV label={t('serverState.classloader.unloadedClassCount')} value={data.counts?.unloadedClassCount} />
      </div>
      <div className="mt-2">
        <div className="mb-1 text-xs font-medium text-muted-foreground">{t('serverState.classloader.pluginLoaders')}</div>
        <BoundedTable
          data={data.pluginLoaders}
          rowKey={(p) => p.plugin}
          columns={[
            { header: t('serverState.classloader.plugin'), cell: (p) => p.plugin, className: 'w-2/5 whitespace-normal [overflow-wrap:anywhere]' },
            {
              header: t('serverState.classloader.loaderClass'),
              className: 'whitespace-normal [overflow-wrap:anywhere]',
              cell: (p) => (
                <details>
                  <summary className="cursor-pointer py-1 font-mono text-[11px] text-primary" title={p.loaderClass}>
                    {p.loaderClass?.split('.').at(-1) || '—'}
                  </summary>
                  <div className="pb-1 font-mono text-[11px]">{p.loaderClass}</div>
                  {!!p.chain?.length && (
                    <ol className="space-y-1 border-l pl-2 text-[11px] text-muted-foreground" aria-label={t('serverState.classloader.chain')}>
                      {p.chain.map((c, i) => <li key={i}>{c}</li>)}
                    </ol>
                  )}
                </details>
              ),
            },
          ]}
        />
      </div>
    </Panel>
  )
}

/** scheduler 分区：待执行任务 / 活跃 worker。 */
function SchedulerPanel({ data }: { data: SchedulerSection | undefined }) {
  const { t } = useTranslation()
  if (!data) return null
  if (data.error) {
    return <Panel title={t('serverState.scheduler.title')}><SectionError msg={data.error} /></Panel>
  }
  return (
    <Panel title={t('serverState.scheduler.title')}>
      <div className="grid grid-cols-1 gap-x-6 text-xs sm:grid-cols-2">
        <KV label={t('serverState.scheduler.pendingTasks')} value={data.pendingTasks} />
        <KV label={t('serverState.scheduler.activeWorkers')} value={data.activeWorkers} />
      </div>
    </Panel>
  )
}

/** listeners 分区：总注册条目 + 按插件分组密集表。 */
function ListenersPanel({ data }: { data: ListenersSection | undefined }) {
  const { t } = useTranslation()
  if (!data) return null
  if (data.error) {
    return <Panel title={t('serverState.listeners.title')}><SectionError msg={data.error} /></Panel>
  }
  return (
    <Panel title={t('serverState.listeners.title')}>
      <div className="grid grid-cols-1 text-xs sm:grid-cols-2">
        <KV label={t('serverState.listeners.totalRegistered')} value={data.totalRegistered} />
      </div>
      <div className="mt-2">
        <div className="mb-1 text-xs font-medium text-muted-foreground">{t('serverState.listeners.byPlugin')}</div>
        <BoundedTable
          data={data.byPlugin}
          rowKey={(p) => p.plugin}
          columns={[
            { header: t('serverState.listeners.plugin'), cell: (p) => p.plugin },
            { header: t('serverState.listeners.count'), cell: (p) => p.count, className: 'text-right' },
          ]}
        />
      </div>
    </Panel>
  )
}

/** 降级提示卡（探针未连入 / 本次采集不可用）。 */
function DegradedCard({ title, hint, detail }: { title: string; hint: string; detail?: string }) {
  return (
    <Panel>
      <div className="space-y-1 p-2 text-xs">
        <p className="font-medium text-amber-600 dark:text-amber-400">{title}</p>
        <p className="text-muted-foreground">{hint}</p>
        {detail && <p className="text-muted-foreground/80">{detail}</p>}
      </div>
    </Panel>
  )
}

/** 全状态分区网格（仅在 available 时渲染）。 */
function StateSections({ state }: { state: ProbeServerState }) {
  return (
    <div className="grid grid-cols-1 items-start gap-3 lg:grid-cols-2 2xl:grid-cols-3">
      <ServerPanel data={state.server} />
      <JvmPanel data={state.jvm} />
      <ClassloaderPanel data={state.classloader} />
      <WorldsPanel data={state.worlds} />
      <SchedulerPanel data={state.scheduler} />
      <ListenersPanel data={state.listeners} />
    </div>
  )
}

/** 
 * 「服务器状态」段：按需展示探针采集的全量 Bukkit 内部状态。
 *
 * 开 tab 即首拉一次（外壳的 `useServerState` enabled），之后**仅手动「刷新」**（按需，不持续轮询）。
 * 状态分区以风格密集表呈现（server/worlds/jvm/classloader 专区/scheduler/listeners）；
 * 探针未连入 / 本次采集超时一律清晰降级提示；插件/世界/加载器等大数据折叠展开纯前端切片不卡。
 *
 * 受控视图：不取数——状态响应与拉取态由外壳注入，自动刷新间隔与手动刷新
 * 也经回调上报（间隔是 `useServerState` 的入参，只有外壳能改）。分区渲染、折叠展开、
 * 降级提示留在视图内。
 */
export interface ServerStateSegmentProps {
  /** 状态响应；未取到时 undefined。 */
  data?: ServerStateResponse
  /** 拉取中（刷新按钮据此禁用）。 */
  fetching?: boolean
  /** 拉取失败。 */
  error?: boolean
  /** 自动刷新间隔（false=关）。 */
  autoRefreshMs: number | false
  /** 切换自动刷新间隔。 */
  onAutoRefreshChange: (ms: number | false) => void
  /** 手动刷新。 */
  onRefresh: () => void
}

/** 自动刷新间隔选项：默认关（非侵入，全量快照较重）；可选 5s/15s 打开期间自动重拉。 */
const AUTO_REFRESH_OPTIONS: { key: string; ms: number | false }[] = [
  { key: 'off', ms: false },
  { key: '5s', ms: 5000 },
  { key: '15s', ms: 15000 },
]

export default function ServerStateSegment({
  data,
  fetching = false,
  error = false,
  autoRefreshMs,
  onAutoRefreshChange,
  onRefresh,
}: ServerStateSegmentProps) {
  const { t } = useTranslation()

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-baseline gap-2">
          <h3 className="text-xs font-semibold">{t('serverState.title')}</h3>
          {data?.available && data.state?.collectedAt && (
            <span className="text-[10px] text-muted-foreground">
              {t('serverState.collectedAt')} {new Date(data.state.collectedAt).toLocaleTimeString()}
            </span>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-[10px] text-muted-foreground">{t('serverState.autoRefresh', '自动刷新')}</span>
          <Segments aria-label={t('serverState.autoRefresh', '自动刷新')}>
            {AUTO_REFRESH_OPTIONS.map((o) => (
              <Segment
                key={o.key}
                active={autoRefreshMs === o.ms}
                onClick={() => onAutoRefreshChange(o.ms)}
                className="tabular-nums px-1.5 py-0.5"
              >
                {o.key === 'off' ? t('serverState.autoOff', '关') : o.key}
              </Segment>
            ))}
          </Segments>
          <Button size="sm" variant="outline" disabled={fetching} onClick={onRefresh}>
            {fetching ? t('serverState.loading') : t('serverState.refresh')}
          </Button>
        </div>
      </div>

      {error && <DegradedCard title={t('serverState.unavailable')} hint={t('serverState.unavailableHint')} />}

      {!data && fetching && <div className="p-2 text-xs text-muted-foreground">{t('serverState.loading')}</div>}

      {data && !data.connected && (
        <DegradedCard
          title={t('serverState.notConnected')}
          hint={t('serverState.notConnectedHint')}
          detail={data.error}
        />
      )}

      {data && data.connected && !data.available && (
        <DegradedCard title={t('serverState.unavailable')} hint={t('serverState.unavailableHint')} detail={data.error} />
      )}

      {data && data.available && data.state && <StateSections state={data.state} />}
    </div>
  )
}
