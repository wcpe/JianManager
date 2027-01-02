import { useMemo, useState, type ReactNode } from 'react'
import { useInstanceDraft } from '@/lib/console/use-instance-draft'
import { useTranslation } from 'react-i18next'
import { ExternalLink, FileText, RotateCcw, Save, Search } from 'lucide-react'
import type { ConfigSourceKind, ConfigSurfaceItem, ConfigSurfaceUpdateItem } from '@/lib/config-explorer/config-surface'
import { Badge } from '@jianmanager/ui/components/badge'
import { Button } from '@jianmanager/ui/components/button'
import { Card } from '@jianmanager/ui/components/card'
import { Input } from '@jianmanager/ui/components/input'
import { NativeSelect } from '@jianmanager/ui/components/native-select'
import { Switch } from '@jianmanager/ui/components/switch'
import { Textarea } from '@jianmanager/ui/components/textarea'
import { cn } from '@jianmanager/ui'
import { StartupConfigEditor } from './StartupConfigEditor'
import { validateLaunchSpec } from './startup-config'

/** 
 * 实例「关键配置」面板。
 *
 * 把启动参数 + `server.properties` 关键项明面化：每项显式声明来源——
 * **内联值**（平台持有、可编辑）或**文件引用**（外部文件提供、平台不覆写，只读展示生效值预览）。
 * 两态互斥，杜绝「平台改了却被文件覆盖」的静默冲突。`server.properties` 与启动命令均**下次启动生效**。
 *
 * 取数与保存由 props 注入：本视图不触达 api / 路由。
 */

export interface InstanceConfigSurfacePanelProps {
  /** 受管配置项清单（应用侧取数）。 */
  items?: ConfigSurfaceItem[]
  isLoading?: boolean
  /** 保存中（应用侧 mutation 的 pending）。 */
  isSaving?: boolean
  /** 保存改动项（应用侧 mutation）。 */
  onSave: (updates: ConfigSurfaceUpdateItem[]) => void
  /** 打开文件预览/编辑小窗（应用侧复用文件读写 API）。 */
  onOpenFile?: (path: string) => void
  /** 兼容旧调用方的文件链接渲染器；新接线优先使用 onOpenFile。 */
  renderLink?: (args: { to: string; className?: string; children: ReactNode }) => ReactNode
  /** 实例 ID（拼文件页地址用）。 */
  instanceId: number
}

interface DraftState {
  source: ConfigSourceKind
  inlineValue: string
  filePath: string
  /** 用户是否显式编辑过内联值：用于区分「文件预览不可用时的空占位」与「用户主动清空」。 */
  inlineEdited?: boolean
}

/** 单项草稿初值（与清单同源；buildDrafts 与草稿兜底共用，保证两者构造方式一致）。 */
function draftFromItem(it: ConfigSurfaceItem): DraftState {
  return {
    source: it.source,
    inlineValue: it.inlineValue ?? (it.effectiveSource === 'inline' ? it.effectiveValue : ''),
    filePath: it.filePath ?? 'server.properties',
  }
}

/** 从清单构造草稿（保存前不改真源）。 */
function buildDrafts(items: ConfigSurfaceItem[]): Record<string, DraftState> {
  const out: Record<string, DraftState> = {}
  for (const it of items) out[it.itemKey] = draftFromItem(it)
  return out
}

/** 单项草稿是否与原始清单不同（来源、内联值或引用文件路径任一变化）。 */
function isItemChanged(it: ConfigSurfaceItem, draft: DraftState): boolean {
  const initial = draftFromItem(it)
  if (draft.source !== initial.source) return true
  if (draft.source === 'inline') return draft.inlineValue !== initial.inlineValue
  return draft.filePath !== initial.filePath
}

/** 草稿与原始清单的内容指纹（变则重挂编辑器，避免 effect 内 setState）。 */
function draftsKey(items: ConfigSurfaceItem[] | undefined): string {
  if (!items) return 'loading'
  return JSON.stringify(items.map((i) => [i.itemKey, i.source, i.inlineValue, i.effectiveValue, i.filePath, i.fileKey]))
}

/** 字段类型徽标的 i18n 键；未知类型或普通文本不额外加徽标。 */
function configTypeLabelKey(item: ConfigSurfaceItem): string | null {
  if (item.type === 'bool') return 'configSurface.typeBool'
  if (item.type === 'int') return 'configSurface.typeInt'
  if (item.type === 'json' || item.itemKey === 'startup.launchSpec') return 'configSurface.typeJson'
  if ((item.choices?.length ?? 0) > 0) return 'configSurface.typeEnum'
  return null
}

export function InstanceConfigSurfacePanel({
  items,
  isLoading,
  isSaving,
  onSave,
  onOpenFile,
  renderLink,
  instanceId,
}: InstanceConfigSurfacePanelProps) {
  const { t } = useTranslation()
  // 启动命令/启动规格已归「启动参数」分区；关键配置只保留 server.properties 等非启动项，
  // 避免同一份启动命令在两个设置分区重复出现（用户反馈的重复文字根因之一）。
  const surfaceItems = useMemo(() => (items ?? []).filter((it) => !it.itemKey.startsWith('startup.')), [items])
  const key = useMemo(() => draftsKey(surfaceItems), [surfaceItems])

  if (isLoading) {
    return <p className="p-4 text-xs text-muted-foreground">{t('common.loading')}</p>
  }
  if (surfaceItems.length === 0) {
    return <p className="p-4 text-xs text-muted-foreground">{t('configSurface.empty')}</p>
  }
  // 内容变即重挂编辑器，草稿从最新清单重建（与 InstanceEnvSegment 同手法）。
  return (
    <SurfaceEditor
      key={key}
      instanceId={instanceId}
      items={surfaceItems}
      isSaving={isSaving}
      onSave={onSave}
      onOpenFile={onOpenFile}
      renderLink={renderLink}
    />
  )
}

/** 文件引用的生效值是否可用（读取失败/为空时不可用作内联初值）。 */
function filePreviewUsable(item: ConfigSurfaceItem): boolean {
  return item.effectiveSource === 'file' && !item.previewError && item.effectiveValue !== ''
}

function SurfaceEditor({
  instanceId,
  items,
  isSaving,
  onSave,
  onOpenFile,
  renderLink,
}: {
  instanceId: number
  items: ConfigSurfaceItem[]
  isSaving?: boolean
  onSave: (updates: ConfigSurfaceUpdateItem[]) => void
  onOpenFile?: (path: string) => void
  renderLink?: (args: { to: string; className?: string; children: ReactNode }) => ReactNode
}) {
  const { t } = useTranslation()
  const [drafts, setDrafts] = useState<Record<string, DraftState>>(() => buildDrafts(items))
  const [query, setQuery] = useState('')

  /** 
   * 取某清单项的草稿。
   *
   * `buildDrafts(items)` 覆盖全部 item，故命中是常态；万一取不到（items 已变而编辑器尚未按
   * `key` 重挂的那一帧），按同一构造方式用清单现值兜底——与「草稿表由当前 items 重建」同义。
   */
  const draftOf = (it: ConfigSurfaceItem): DraftState => drafts[it.itemKey] ?? draftFromItem(it)

  const setDraft = (it: ConfigSurfaceItem, patch: Partial<DraftState>) =>
    setDrafts((d) => ({ ...d, [it.itemKey]: { ...(d[it.itemKey] ?? draftFromItem(it)), ...patch } }))

  const resetItem = (it: ConfigSurfaceItem) =>
    setDrafts((d) => ({ ...d, [it.itemKey]: draftFromItem(it) }))

  const resetAll = () => setDrafts(buildDrafts(items))

  // 已改动项（来源、内联值或引用文件路径变化）。
  const changed = items.filter((it) => isItemChanged(it, draftOf(it)))
  useInstanceDraft('settings-config', changed.length > 0)
  const changedKeys = new Set(changed.map((it) => it.itemKey))
  const startupLaunchSpec = items.find((it) => it.itemKey === 'startup.launchSpec')
  const startupLaunchSpecInvalid = !!startupLaunchSpec
    && draftOf(startupLaunchSpec).source === 'inline'
    && !validateLaunchSpec(draftOf(startupLaunchSpec).inlineValue).valid

  const save = () => {
    if (startupLaunchSpecInvalid) return
    onSave(
      changed.map((it) => {
        const d = draftOf(it)
        if (d.source !== 'inline') {
          return { itemKey: it.itemKey, source: 'file' as const, filePath: d.filePath, fileKey: it.fileKey }
        }
        // 文件现值不可用（读取失败/为空）且用户未显式编辑时，不发送 inlineValue，
        // 交后端 file→inline 迁移读取文件现值兜底，避免把文件现值清成空串（破坏性写入）。
        if (it.source === 'file' && !filePreviewUsable(it) && !d.inlineEdited) {
          return { itemKey: it.itemKey, source: 'inline' as const }
        }
        return { itemKey: it.itemKey, source: 'inline' as const, inlineValue: d.inlineValue }
      }),
    )
  }

  // 分组渲染（后端提供中文 group/description，作为元数据直接展示）。
  const groups = useMemo(() => {
    const order: string[] = []
    const map = new Map<string, ConfigSurfaceItem[]>()
    for (const it of items) {
      const g = it.group || t('configSurface.otherGroup')
      if (!map.has(g)) {
        map.set(g, [])
        order.push(g)
      }
      map.get(g)!.push(it)
    }
    return order.map((g) => ({ group: g, items: map.get(g)! }))
  }, [items, t])

  const normalizedQuery = query.trim().toLowerCase()
  const filteredGroups = useMemo(() => {
    if (normalizedQuery === '') return groups
    return groups
      .map(({ group, items: groupItems }) => ({
        group,
        items: groupItems.filter((it) =>
          [it.description ?? '', it.itemKey, group, it.effectiveValue ?? ''].some((value) =>
            value.toLowerCase().includes(normalizedQuery),
          ),
        ),
      }))
      .filter(({ items: groupItems }) => groupItems.length > 0)
  }, [groups, normalizedQuery])

  return (
    <div className="space-y-3" data-testid="config-surface-panel">
      <div className="flex flex-col gap-2 rounded-xl border border-border/70 bg-muted/20 p-3 lg:flex-row lg:items-center lg:justify-between">
        <div className="min-w-0 space-y-1">
          <p className="text-[11px] text-muted-foreground">{t('configSurface.hint')}</p>
          {changed.length > 0 && (
            <p className="text-[11px] font-medium text-primary" data-testid="config-surface-change-summary">
              {t('configSurface.changedCount', { count: changed.length })}
            </p>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <div className="relative min-w-0 flex-1 basis-full sm:basis-auto lg:w-52 lg:flex-none">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground" aria-hidden />
            <Input
              aria-label={t('configSurface.searchLabel')}
              placeholder={t('configSurface.searchPlaceholder')}
              className="h-8 pl-8 text-xs"
              value={query}
              onChange={(event) => setQuery(event.target.value)}
              data-testid="config-surface-search"
            />
          </div>
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={changed.length === 0 || isSaving}
            onClick={resetAll}
            data-testid="config-surface-reset"
          >
            <RotateCcw className="mr-1 size-3.5" />
            {t('configSurface.reset')}
          </Button>
          <Button type="button" size="sm" disabled={changed.length === 0 || isSaving || startupLaunchSpecInvalid} onClick={save} data-testid="config-surface-save">
            <Save className="mr-1 size-3.5" />
            {isSaving ? t('common.saving') : t('common.save')}
            {changed.length > 0 ? ` (${changed.length})` : ''}
          </Button>
        </div>
      </div>

      {filteredGroups.length === 0 ? (
        <Card className="px-3 py-6 text-center text-xs text-muted-foreground">{t('configSurface.noMatch')}</Card>
      ) : filteredGroups.map(({ group, items: groupItems }) => (
        <Card key={group} className="min-w-0 overflow-hidden rounded-xl py-0 shadow-xs">
          <div className="flex items-center justify-between gap-2 border-b border-border/60 bg-muted/20 px-3.5 py-2">
            <h3 className="text-[11px] font-semibold text-muted-foreground">{group}</h3>
            <span className="rounded-full bg-background/70 px-1.5 py-0.5 text-[10px] text-muted-foreground">{t('configSurface.groupCount', { count: groupItems.length })}</span>
          </div>
          <div className="divide-y">
            {groupItems.map((it) => (
              <SurfaceRow
                key={it.itemKey}
                instanceId={instanceId}
                item={it}
                draft={draftOf(it)}
                changed={changedKeys.has(it.itemKey)}
                onChange={(patch) => setDraft(it, patch)}
                onReset={() => resetItem(it)}
                onOpenFile={onOpenFile}
                renderLink={renderLink}
              />
            ))}
          </div>
        </Card>
      ))}
    </div>
  )
}

/** 启动项不支持「引用文件」来源（后端同样拒绝）：启动命令须由平台持有才能对下次启动生效。 */
function isStartupItem(itemKey: string): boolean {
  return itemKey.startsWith('startup.')
}

function SurfaceRow({
  instanceId,
  item,
  draft,
  changed,
  onChange,
  onReset,
  onOpenFile,
  renderLink,
}: {
  instanceId: number
  item: ConfigSurfaceItem
  draft: DraftState
  changed: boolean
  onChange: (patch: Partial<DraftState>) => void
  onReset: () => void
  onOpenFile?: (path: string) => void
  renderLink?: (args: { to: string; className?: string; children: ReactNode }) => ReactNode
}) {
  const { t } = useTranslation()
  const startup = isStartupItem(item.itemKey)
  const isInline = startup || draft.source === 'inline'
  const choices = item.choices ?? []
  const isBool = item.type === 'bool'
  const isInt = item.type === 'int'
  const isJson = item.type === 'json' || item.itemKey === 'startup.launchSpec'
  const label = item.description || item.itemKey
  const typeLabelKey = configTypeLabelKey(item)

  return (
    <div
      className={cn(
        'flex flex-col gap-2.5 px-3 py-3 transition-colors sm:flex-row sm:items-start',
        changed && 'bg-primary/[0.04]',
      )}
      data-testid={`config-surface-row-${item.itemKey}`}
      data-changed={changed ? 'true' : undefined}
    >
      <div className="min-w-0 sm:w-56 sm:shrink-0">
        <div className="flex min-w-0 items-center gap-1.5">
          <p className="truncate text-sm font-medium" title={label}>{label}</p>
          {changed && (
            <Badge variant="secondary" className="shrink-0 px-1.5 py-0 text-[10px] font-medium">
              {t('configSurface.modified')}
            </Badge>
          )}
        </div>
        <div className="mt-1 flex min-w-0 flex-wrap items-center gap-1.5">
          <span className="truncate font-mono text-[11px] text-muted-foreground" title={item.itemKey}>{item.itemKey}</span>
          {typeLabelKey && (
            <Badge variant="outline" className="px-1.5 py-0 text-[10px] font-normal text-muted-foreground">
              {t(typeLabelKey)}
            </Badge>
          )}
        </div>
      </div>

      {/* 来源二态切换；启动项仅有内联态，不提供文件引用（后端拒绝，见 config_source.go 注）。 */}
      {!startup && (
        <div className="inline-flex shrink-0 self-start rounded-md border border-border/60 bg-muted/40 p-0.5" role="group" aria-label={t('configSurface.sourceLabel')}>
          <Button
            type="button"
            variant="invisible"
            size="auto"
            aria-pressed={isInline}
            onClick={() =>
              onChange({
                source: 'inline',
                // file→inline 迁移：以文件当前生效值预填草稿，避免提交空值把文件现值清掉。
                // 文件现值不可用（previewError/空）时不预填，并以 inlineEdited=false 标记
                // 「非用户编辑」，保存时省略 inlineValue 交后端迁移兜底（见 save）。
                ...(item.effectiveSource === 'file' && filePreviewUsable(item)
                  ? { inlineValue: item.effectiveValue }
                  : {}),
                inlineEdited: false,
              })
            }
            className={cn(
              'rounded-sm px-2.5 py-1 text-[11px] font-normal transition-colors',
              isInline ? 'bg-background font-semibold text-foreground shadow-sm' : 'text-muted-foreground hover:bg-background/60 hover:text-foreground',
            )}
          >
            {t('configSurface.sourceInline')}
          </Button>
          <Button
            type="button"
            variant="invisible"
            size="auto"
            aria-pressed={!isInline}
            onClick={() => onChange({ source: 'file' })}
            className={cn(
              'rounded-sm px-2.5 py-1 text-[11px] font-normal transition-colors',
              !isInline ? 'bg-background font-semibold text-foreground shadow-sm' : 'text-muted-foreground hover:bg-background/60 hover:text-foreground',
            )}
          >
            {t('configSurface.sourceFile')}
          </Button>
        </div>
      )}

      {/* 来源对应的编辑区 / 只读预览。 */}
      <div className="min-w-0 flex-1">
        {isInline ? (
          startup ? (
            <StartupConfigEditor
              itemKey={item.itemKey}
              label={label}
              value={draft.inlineValue}
              onChange={(inlineValue) => onChange({ inlineValue, inlineEdited: true })}
            />
          ) : isBool ? (
            <div className="flex h-8 items-center gap-2 rounded-md border border-border/60 bg-background px-2.5">
              <Switch
                size="sm"
                aria-label={label}
                checked={draft.inlineValue === 'true'}
                onCheckedChange={(checked) => onChange({ inlineValue: checked ? 'true' : 'false', inlineEdited: true })}
              />
              <span className={cn('text-xs font-medium', draft.inlineValue === 'true' ? 'text-foreground' : 'text-muted-foreground')}>
                {draft.inlineValue === 'true' ? t('configSurface.boolOn') : t('configSurface.boolOff')}
              </span>
              <span className="ml-auto font-mono text-[11px] text-muted-foreground">{draft.inlineValue}</span>
            </div>
          ) : choices.length > 0 ? (
            // `choices` 来自配置项自身枚举，长度不受控（可能上百）——不用 Radix Select 全量
            // 挂载选项，改走样式统一、语义原生的 NativeSelect。
            <NativeSelect
              aria-label={label}
              className="w-full font-mono text-xs"
              size="sm"
              value={draft.inlineValue}
              onChange={(e) => onChange({ inlineValue: e.target.value, inlineEdited: true })}
            >
              <option value="">—</option>
              {choices.map((c) => (
                <option key={c} value={c}>
                  {c}
                </option>
              ))}
            </NativeSelect>
          ) : isJson ? (
            <Textarea
              aria-label={label}
              className="min-h-16 py-1.5 font-mono text-xs"
              value={draft.inlineValue}
              onChange={(e) => onChange({ inlineValue: e.target.value, inlineEdited: true })}
            />
          ) : (
            <Input
              aria-label={label}
              type={isInt ? 'number' : undefined}
              inputMode={isInt ? 'numeric' : undefined}
              className="h-8 font-mono text-xs"
              value={draft.inlineValue}
              onChange={(e) => onChange({ inlineValue: e.target.value, inlineEdited: true })}
            />
          )
        ) : (
          <div className="rounded-md border border-dashed border-border/70 bg-muted/15 p-2">
            <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
              <div className="relative min-w-0 sm:max-w-56 sm:flex-1">
                <FileText className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground" aria-hidden />
                <Input
                  aria-label={t('configSurface.filePath')}
                  className="h-8 pl-8 font-mono text-xs"
                  value={draft.filePath}
                  onChange={(e) => onChange({ filePath: e.target.value })}
                  placeholder="server.properties"
                />
              </div>
              <div className="flex min-w-0 flex-1 items-center gap-1.5 text-xs text-muted-foreground">
                <span className="shrink-0 rounded border bg-background px-1.5 py-0.5 text-[10px]">{t('configSurface.effectiveValue')}</span>
                {item.source === 'file' && !item.previewError ? (
                  <span className="truncate font-mono text-foreground">{item.effectiveValue || '—'}</span>
                ) : (
                  <span className="truncate">{t('configSurface.previewPending')}</span>
                )}
              </div>
              {onOpenFile ? (
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  className="inline-flex shrink-0 items-center gap-1 text-[11px]"
                  onClick={() => onOpenFile(draft.filePath)}
                >
                  <FileText className="size-3" />
                  {t('configSurface.openFile')}
                </Button>
              ) : renderLink ? (
                renderLink({
                  to: `/instances/${instanceId}/files?file=${encodeURIComponent(draft.filePath)}`,
                  className: 'inline-flex shrink-0 items-center gap-1 text-[11px] text-primary underline-offset-2 hover:underline',
                  children: (
                    <>
                      <ExternalLink className="size-3" />
                      {t('configSurface.openFile')}
                    </>
                  ),
                })
              ) : null}
            </div>
          </div>
        )}
        {item.previewError && (
          <p className="mt-1 text-[11px] text-status-warning">{t('configSurface.previewError', { message: item.previewError })}</p>
        )}
      </div>

      {changed && (
        <Button
          type="button"
          size="icon"
          variant="ghost"
          className="size-7 shrink-0 self-end text-muted-foreground sm:self-start"
          aria-label={t('configSurface.resetItem', { name: label })}
          title={t('configSurface.resetItem', { name: label })}
          onClick={onReset}
        >
          <RotateCcw className="size-3.5" />
        </Button>
      )}
    </div>
  )
}
