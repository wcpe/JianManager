import { useState } from 'react'
import { useInstanceDraft } from '@/lib/console/use-instance-draft'
import { useTranslation } from 'react-i18next'
import { Braces, Info, Plus, RotateCcw, Save, Search, Trash2 } from 'lucide-react'
import { cn } from '@jianmanager/ui'
import { Badge } from '@jianmanager/ui/components/badge'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@jianmanager/ui/components/table'

interface EnvRow {
  /** 行 id：只服务于渲染 key，不参与保存载荷（保存只取 k/v）。 */
  id: string
  k: string
  v: string
}

/** 环境变量行的 id 序号（模块级单调递增，同一页面生命周期内唯一即可）。 */
let envRowSeq = 0

/** 铸一个新的环境变量行 id。 */
function nextEnvRowId(): string {
  envRowSeq += 1
  return `env-row-${envRowSeq}`
}

/** 
 * 环境变量页签：上区编辑自定义启动环境变量（保存写入 instance.EnvVars，启动时 Worker 物化为 .env
 * 并注入进程）；下区展示运行中 JVM 进程的实际完整环境（含继承 PATH/JAVA_HOME，只读）。
 *
 * 受控视图：不取数、不发请求、不弹 toast——三份数据经 props 注入，
 * 保存经 `onSave` 上报。重挂策略留在视图内：`configured` 内容变化时按内容作 key 重挂编辑器，
 * 令其从最新值重新初始化草稿；轮询内容不变则 key 稳定、用户未保存的编辑不被清
 * （这是为了避免「在 effect 里 setState」的反模式，属视图自身的实现细节）。
 */
export interface InstanceEnvSegmentProps {
  /** 已配置的启动环境变量。 */
  configured?: Record<string, string> | null
  /** 运行中进程的实际环境（只读展示）。 */
  runtime?: Record<string, string> | null
  /** 运行环境是否可取。 */
  runtimeAvailable?: boolean | null
  /** 不可取时的说明（后端给出，如「实例未运行」）。 */
  note?: string | null
  /** 保存在途。 */
  saving?: boolean
  /** 保存自定义环境变量（空对象=清空）。返回是否成功。 */
  onSave: (envVars: Record<string, string>) => Promise<boolean>
}

export default function InstanceEnvSegment({
  configured,
  runtime,
  runtimeAvailable,
  note,
  saving = false,
  onSave,
}: InstanceEnvSegmentProps) {
  const { t } = useTranslation()
  // configured 内容变（首载 / 保存后 invalidate 刷新）时按 key 重挂编辑器，令其从最新值重新初始化草稿；
  // 轮询内容不变时 key 稳定不重挂，用户未保存编辑不被清（避免在 effect 里 setState 的反模式）。
  const configuredKey = configured ? JSON.stringify(configured) : 'loading'
  const runtimeEntries = runtime ? Object.entries(runtime).sort((a, b) => a[0].localeCompare(b[0])) : []

  return (
    <div className="space-y-3">
      <div className="overflow-hidden rounded-xl border border-border/70 bg-card shadow-xs">
        <div className="flex flex-wrap items-start justify-between gap-2 border-b border-border/60 bg-muted/20 px-3.5 py-2.5">
          <div className="min-w-0">
            <div className="text-xs font-semibold text-foreground">{t('env.customTitle')}</div>
            <p className="mt-0.5 text-[10px] text-muted-foreground">{t('env.customHint')}</p>
          </div>
        </div>
        <EnvEditor key={configuredKey} initial={configured ?? {}} saving={saving} onSave={onSave} />
      </div>

      <details
        className="group overflow-hidden rounded-xl border border-border/70 bg-card shadow-xs"
        open={runtimeAvailable === true ? undefined : undefined}
      >
        <summary className="flex cursor-pointer list-none items-center justify-between gap-2 px-3.5 py-2.5 [&::-webkit-details-marker]:hidden">
          <div className="min-w-0">
            <div className="text-xs font-semibold text-foreground">{t('env.runtimeTitle')}</div>
            <p className="mt-0.5 text-[10px] text-muted-foreground">
              {runtimeAvailable && runtimeEntries.length > 0
                ? t('env.runtimeCount', { count: runtimeEntries.length })
                : t('env.runtimeSummaryHint', { defaultValue: '点击展开查看当前运行进程的实际环境（只读）' })}
            </p>
          </div>
          <span className="rounded-full border border-border/70 bg-muted/40 px-2 py-0.5 text-[10px] text-muted-foreground">
            {t('common.expand', { defaultValue: '展开' })}
          </span>
        </summary>
        <div className="border-t border-border/60 p-3">
          <RuntimeEnvList entries={runtimeEntries} runtimeAvailable={runtimeAvailable} note={note} />
        </div>
      </details>
    </div>
  )
}

/** 运行时环境只读表：支持按变量名/值过滤，避免长环境列表难以查找。 */
function RuntimeEnvList({
  entries,
  runtimeAvailable,
  note,
}: {
  entries: [string, string][]
  runtimeAvailable?: boolean | null
  note?: string | null
}) {
  const { t } = useTranslation()
  const [query, setQuery] = useState('')
  const normalizedQuery = query.trim().toLowerCase()
  const filtered = normalizedQuery
    ? entries.filter(([k, v]) => k.toLowerCase().includes(normalizedQuery) || v.toLowerCase().includes(normalizedQuery))
    : entries

  if (!runtimeAvailable || entries.length === 0) {
    return (
      <div className="flex flex-col items-center gap-1.5 rounded-lg border border-dashed bg-muted/15 px-3 py-6 text-center">
        <Info className="size-4 text-muted-foreground" aria-hidden />
        <p className="text-xs text-muted-foreground">{note || t('env.runtimeUnavailable')}</p>
      </div>
    )
  }

  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center gap-2">
        <div className="relative min-w-0 flex-1 sm:max-w-xs">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground" aria-hidden />
          <Input
            aria-label={t('env.runtimeSearch')}
            placeholder={t('env.runtimeSearchPlaceholder')}
            className="h-8 pl-8 text-xs"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            data-testid="env-runtime-search"
          />
        </div>
        <Badge variant="outline" className="text-[11px] font-normal text-muted-foreground">
          {t('env.runtimeCount', { count: filtered.length })}
        </Badge>
      </div>
      {filtered.length === 0 ? (
        <p className="rounded-lg border border-dashed px-3 py-5 text-center text-xs text-muted-foreground">
          {t('env.runtimeNoMatch')}
        </p>
      ) : (
        <div className="max-h-96 overflow-auto rounded-lg border">
          {/* Table 自带外层横向滚动容器，纵向滚动与圆角边框仍由本层控制 */}
          <Table className="text-xs">
            <TableHeader className="sticky top-0 z-10 bg-muted/70 backdrop-blur-sm">
              <TableRow>
                <TableHead className="h-8 px-2.5 text-[11px]">{t('env.keyColumn')}</TableHead>
                <TableHead className="h-8 px-2.5 text-[11px]">{t('env.valueColumn')}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {filtered.map(([k, v]) => (
                <TableRow key={k}>
                  <TableCell className="w-1/3 whitespace-nowrap px-2.5 py-1.5 align-top font-mono font-medium text-muted-foreground">{k}</TableCell>
                  {/* whitespace-normal：抵消 TableCell 基类的 whitespace-nowrap，让 break-all 长值能换行 */}
                  <TableCell className="whitespace-normal break-all px-2.5 py-1.5 align-top font-mono">{v}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      )}
    </div>
  )
}

/** 自定义启动 env 编辑器：草稿由 initial 初始化（父按 configured 内容 key 重挂），保存组装 map 上报。 */
function EnvEditor({
  initial,
  saving,
  onSave,
}: {
  initial: Record<string, string>
  saving: boolean
  onSave: (envVars: Record<string, string>) => Promise<boolean>
}) {
  const { t } = useTranslation()
  const makeInitialRows = () => Object.entries(initial).map(([k, v]) => ({ id: nextEnvRowId(), k, v }))
  const [rows, setRows] = useState<EnvRow[]>(makeInitialRows)

  const setRow = (i: number, patch: Partial<EnvRow>) => setRows((rs) => rs.map((r, j) => (j === i ? { ...r, ...patch } : r)))
  const addRow = () => setRows((rs) => [...rs, { id: nextEnvRowId(), k: '', v: '' }])
  const delRow = (i: number) => setRows((rs) => rs.filter((_, j) => j !== i))
  const reset = () => setRows((rs) => Object.entries(initial).map(([k, v], index) => ({ id: rs[index]?.id ?? nextEnvRowId(), k, v })))

  const baseline = JSON.stringify(Object.entries(initial))
  const current = JSON.stringify(rows.map(({ k, v }) => [k, v]))
  const dirty = current !== baseline
  useInstanceDraft('env', dirty)
  const configuredCount = rows.filter((row) => row.k.trim() !== '').length
  const firstIndexByKey = new Map<string, number>()
  rows.forEach((row, index) => {
    const key = row.k.trim()
    if (key && !firstIndexByKey.has(key)) firstIndexByKey.set(key, index)
  })

  const save = () => {
    // 去空键、后者覆盖前者；空对象=清空。
    const map: Record<string, string> = {}
    for (const { k, v } of rows) {
      const key = k.trim()
      if (key) map[key] = v
    }
    void onSave(map)
  }

  return (
    <div className="space-y-3 p-3">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0 flex-1" />
        <div className="flex shrink-0 flex-wrap items-center gap-1.5">
          <Badge variant="outline" className="text-[11px] font-normal text-muted-foreground">
            {t('env.configuredCount', { count: configuredCount })}
          </Badge>
          {dirty && (
            <Badge variant="secondary" className="text-[11px]" data-testid="env-unsaved-badge">
              {t('env.unsaved')}
            </Badge>
          )}
        </div>
      </div>

      <div className="overflow-hidden rounded-lg border bg-background">
        <div className="hidden items-center gap-2 border-b bg-muted/30 px-3 py-1.5 text-[11px] font-medium text-muted-foreground sm:flex">
          <span className="w-56 shrink-0">{t('env.keyLabel')}</span>
          <span className="min-w-0 flex-1">{t('env.valueLabel')}</span>
          <span className="w-8 shrink-0" />
        </div>
        {rows.length === 0 && (
          <div className="flex flex-col items-center justify-center gap-2 px-3 py-8 text-center" data-testid="env-empty">
            <span className="rounded-full bg-muted p-2 text-muted-foreground">
              <Braces className="size-4" aria-hidden />
            </span>
            <p className="text-xs text-muted-foreground">{t('env.empty')}</p>
          </div>
        )}
        {rows.map((r, i) => {
          const key = r.k.trim()
          const duplicate = key !== '' && firstIndexByKey.get(key) !== i
          const emptyKeyIgnored = key === '' && r.v.trim() !== ''
          const warning = duplicate ? t('env.duplicateKey') : emptyKeyIgnored ? t('env.emptyKeyIgnored') : ''
          return (
            // key 用行自己的稳定 id，不用下标：这是**可编辑行**，删掉中间一行时下标会让其后每行
            // 的 DOM 身份前移一格——正在编辑的输入框（焦点/光标/输入法组合态）会落到下一条数据上。
            <div
              key={r.id}
              data-testid="env-row"
              className={cn(
                'border-b px-2.5 py-2.5 last:border-b-0 sm:px-3',
                warning !== '' && 'bg-status-warning/[0.04]',
              )}
            >
              <div className="flex flex-col gap-2 sm:flex-row sm:items-start">
                <div className="min-w-0 sm:w-56 sm:shrink-0">
                  <Input
                    className="h-8 font-mono text-xs"
                    placeholder="KEY"
                    aria-label={t('env.keyLabel')}
                    aria-invalid={warning !== '' || undefined}
                    value={r.k}
                    onChange={(e) => setRow(i, { k: e.target.value })}
                  />
                  {warning !== '' && <p className="mt-1 text-[11px] text-status-warning">{warning}</p>}
                </div>
                <div className="min-w-0 flex-1">
                  <Input
                    className="h-8 font-mono text-xs"
                    placeholder="value"
                    aria-label={t('env.valueLabel')}
                    value={r.v}
                    onChange={(e) => setRow(i, { v: e.target.value })}
                  />
                </div>
                <Button
                  type="button"
                  size="icon"
                  variant="ghost"
                  className="size-8 shrink-0 self-end text-muted-foreground hover:text-status-danger sm:self-start"
                  onClick={() => delRow(i)}
                  aria-label={t('common.delete')}
                >
                  <Trash2 className="size-3.5" />
                </Button>
              </div>
            </div>
          )
        })}
      </div>

      <div className="flex flex-wrap items-center gap-2 pt-0.5">
        <Button type="button" size="sm" variant="outline" onClick={addRow} data-testid="env-add">
          <Plus className="mr-1 size-3.5" />
          {t('env.add')}
        </Button>
        <div className="ml-auto flex flex-wrap items-center gap-2">
          <Button type="button" size="sm" variant="ghost" disabled={!dirty || saving} onClick={reset} data-testid="env-reset">
            <RotateCcw className="mr-1 size-3.5" />
            {t('env.reset')}
          </Button>
          <Button type="button" size="sm" disabled={!dirty || saving} onClick={save} data-testid="env-save">
            <Save className="mr-1 size-3.5" />
            {saving ? t('common.saving') : t('env.save')}
          </Button>
        </div>
      </div>
    </div>
  )
}
