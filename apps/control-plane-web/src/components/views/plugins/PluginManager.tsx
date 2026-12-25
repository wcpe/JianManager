import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { AlertTriangle, Puzzle, Store, UploadCloud } from 'lucide-react'
import type { PluginInfo } from '@/lib/plugins/plugin-contracts'
import type { AssetInfo } from '@/lib/artifacts/asset-contracts'
import type { InstanceInfo } from '@/lib/instances/instance-types'
import { Button } from '@jianmanager/ui/components/button'
import { Badge } from '@jianmanager/ui/components/badge'
import { Checkbox } from '@jianmanager/ui/components/checkbox'
import { EmptyState } from '@jianmanager/ui/components/empty-state'
import { Panel } from '@jianmanager/ui/components/panel'
import { Progress } from '@jianmanager/ui/components/progress'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@jianmanager/ui/components/dialog'
import { Input } from '@jianmanager/ui/components/input'
import { scrollableDialogContentClass, ScrollableDialogBody } from '@jianmanager/ui/components/scrollable-dialog'
import { cn } from '@jianmanager/ui'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@jianmanager/ui/components/table'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@jianmanager/ui/components/select'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import { formatFileSize } from '@/lib/shared/format-file-size'

const MANAGED_DIRS = ['plugins', 'mods', 'resourcepacks', 'datapacks'] as const

type ManagedDir = (typeof MANAGED_DIRS)[number]

const UPLOAD_ACCEPT: Record<ManagedDir, string> = {
  plugins: '.jar',
  mods: '.jar',
  resourcepacks: '.zip',
  datapacks: '.zip',
}

interface UploadCandidate {
  file: File
  dir: ManagedDir
}

interface UploadProgress {
  fileName: string
  loaded: number
  total: number
}

/** 插件/模组单服管理面板：列表 + 启用/禁用 + 上传 + 删除（二次确认）。 */
export interface PluginManagerProps {
  /** 当前实例 id */
  instanceId: number
  /** 制品列表（应用侧 `usePlugins`）。 */
  plugins?: PluginInfo[]
  isLoading?: boolean
  /** 读取失败原因（有值时展示失败态）。 */
  errorText?: string
  /** 上传中（按钮禁用 + 进度态）。 */
  isUploading?: boolean
  /** 上传一个文件（应用侧 `useUploadPlugin`）；进度经 onProgress 回传，结束时调 onSettled。 */
  onUpload?: (args: {
    file: File
    dir: string
    overwrite: boolean
    onProgress: (loaded: number, total: number) => void
    onSettled: () => void
  }) => void
  /** 启用/禁用中。 */
  isToggling?: boolean
  onToggle?: (args: { name: string; dir: string }) => void
  /** 删除中。 */
  isDeleting?: boolean
  onDelete?: (args: { name: string; dir: string }) => void
  /** 制品库中的插件制品（应用侧 `useRuntimeAssetsOverview`）。 */
  assets?: AssetInfo[]
  isAssetsLoading?: boolean
  /** 目标实例候选（应用侧 `useInstanceSearch`）。 */
  instances?: InstanceInfo[]
  isInstancesLoading?: boolean
  /** 批量部署中。 */
  isDeploying?: boolean
  onBatchDeploy?: (args: {
    assetIds: number[]
    target: { ids: number[] }
    destination: 'plugins' | 'mods'
    overwrite: boolean
  }) => void
  /** 部署结果（成功后展示回执）。 */
  deployResult?: {
    total: number
    succeeded: number
    failed: number
    /** 被跳过的目标数（实例不可用等）。 */
    skipped?: number
    /** 本次请求的实例数 / 资产数（回执里写明，便于核对）。 */
    requestedInstances?: number
    requestedAssets?: number
  } | null
  /** 批量部署对话框的实例搜索词变化（应用侧据此外发查询）。 */
  onInstanceQueryChange?: (query: string) => void
  /** 提示通道：视图算好文案交外壳展示（本包不弹 toast）。 */
  onNotify?: (kind: 'success' | 'error' | 'info', message: string) => void
}

/** 
 * 分栏（spec §3.1 插件 62:38）：左 62% 是插件表（5 列 × 4 个目录分组，横向要空间、纵向要行数），
 * 右 38% 收「需关注」（重启提示）+ 上传投放 + 插件市场——这些都是内容驱动的窄块，
 * 原先横铺整宽压在表格上方，把表格挤到折叠线以下（重启横幅 + 投放区 ≈ 110px 纯装饰高度）。
 *
 * 高度策略统一为「内容驱动高度 + 栏高封顶（`max-h-full min-h-0 flex-none`）+ 卡内滚动」（spec §3.2）：
 * 插件多时撑到栏高上限后表体内部滚，少时贴合内容；右栏三块一律 `flex-none`，
 * 空白落在栏位空隙而非卡片内部。
 */
export function PluginManager({
  instanceId,
  plugins,
  isLoading,
  errorText,
  isUploading = false,
  onUpload,
  isToggling = false,
  onToggle,
  isDeleting = false,
  onDelete,
  assets = [],
  isAssetsLoading = false,
  instances = [],
  isInstancesLoading = false,
  isDeploying = false,
  onBatchDeploy,
  deployResult = null,
  onInstanceQueryChange,
  onNotify,
}: PluginManagerProps) {
  const { t } = useTranslation()
  const notify = (kind: 'success' | 'error' | 'info', message: string) => onNotify?.(kind, message)
  // 插件列表与四种操作均由 props 注入：本视图不触达 api。

  const fileInputRef = useRef<HTMLInputElement>(null)
  // 上传目标目录：插件 / 模组 / 资源包 / 数据包。
  const [uploadDir, setUploadDir] = useState<ManagedDir>('plugins')
  // 待删除插件（用于二次确认对话框）。
  const [deleteTarget, setDeleteTarget] = useState<PluginInfo | null>(null)
  const [overwriteTarget, setOverwriteTarget] = useState<UploadCandidate | null>(null)
  const [dragActive, setDragActive] = useState(false)
  const [uploadProgress, setUploadProgress] = useState<UploadProgress | null>(null)
  const [batchDeployOpen, setBatchDeployOpen] = useState(false)
  const [query, setQuery] = useState('')
  const [statusFilter, setStatusFilter] = useState<'all' | 'enabled' | 'disabled'>('all')
  const allPlugins = plugins || []
  const normalizedQuery = query.trim().toLocaleLowerCase()
  const filteredPlugins = allPlugins.filter((plugin) => {
    const metadata = pluginMetadata(plugin)
    const searchable = [plugin.name, plugin.dir, dirLabel(t, plugin.dir), metadata].join(' ').toLocaleLowerCase()
    const matchesQuery = !normalizedQuery || searchable.includes(normalizedQuery)
    const matchesStatus = statusFilter === 'all' || (statusFilter === 'enabled' ? plugin.enabled : !plugin.enabled)
    return matchesQuery && matchesStatus
  })
  // 按受管目录分组展示（plugins / mods / resourcepacks / datapacks）。
  const grouped = MANAGED_DIRS.map((dir) => ({
    dir,
    items: filteredPlugins.filter((p) => p.dir === dir),
    total: allPlugins.filter((p) => p.dir === dir).length,
  }))
  const enabledCount = filteredPlugins.filter((plugin) => plugin.enabled).length
  const disabledCount = filteredPlugins.length - enabledCount
  const totalSize = filteredPlugins.reduce((sum, plugin) => sum + plugin.size, 0)
  const hasFilters = query.trim().length > 0 || statusFilter !== 'all'
  const clearFilters = () => {
    setQuery('')
    setStatusFilter('all')
  }

  const onPickFile = (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0]
    if (file) handleUploadFile(file, uploadDir)
    if (fileInputRef.current) fileInputRef.current.value = ''
  }

  const handleUploadFile = (file: File, dir: ManagedDir, overwrite = false) => {
    if (!isAcceptedUpload(file, dir)) {
      notify('error', t('plugins.invalidUploadType', { extensions: UPLOAD_ACCEPT[dir] }))
      return
    }
    if (!overwrite && plugins?.some((p) => p.dir === dir && p.name === file.name)) {
      setOverwriteTarget({ file, dir })
      return
    }
    setUploadProgress({ fileName: file.name, loaded: 0, total: file.size })
    onUpload?.({
      file,
      dir,
      overwrite,
      onProgress: (loaded, total) => {
        setUploadProgress({ fileName: file.name, loaded, total: total || file.size })
      },
      // 请求结束（成功或失败）都要清进度态，否则失败时进度条会一直挂着。
      onSettled: () => setUploadProgress(null),
    })
  }

  const onDrop = (e: React.DragEvent<HTMLDivElement>) => {
    e.preventDefault()
    setDragActive(false)
    const file = e.dataTransfer.files?.[0]
    if (file) handleUploadFile(file, uploadDir)
  }

  const confirmDelete = () => {
    if (deleteTarget) onDelete?.({ name: deleteTarget.name, dir: deleteTarget.dir })
    setDeleteTarget(null)
  }

  const confirmOverwrite = () => {
    if (overwriteTarget) handleUploadFile(overwriteTarget.file, overwriteTarget.dir, true)
    setOverwriteTarget(null)
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-2 xl:flex-row">
      {/* 左栏 62%：插件表。批量部署留在卡头 actions——它作用于表内容，滚动时也需常驻可点。 */}
      <div className="flex flex-none flex-col xl:min-h-0 xl:flex-[1.6]">
        <Panel
          className="max-h-full min-h-0 flex-none"
          bodyClassName="flex min-h-0 flex-col overflow-hidden p-0"
          icon={<Puzzle className="size-3.5" />}
          title={t('plugins.title')}
          actions={
            <Button size="sm" variant="outline" onClick={() => setBatchDeployOpen(true)}>
              {t('plugins.batchDeploy.action')}
            </Button>
          }
        >
          {isLoading ? (
            <p className="p-3 text-sm text-muted-foreground">{t('plugins.loading')}</p>
          ) : errorText ? (
            <p className="p-3 text-sm text-destructive">{errorText || t('plugins.loadFailed')}</p>
          ) : allPlugins.length === 0 ? (
            /* 空态高度按内容走（spec §3.2）：去掉原 p-8 虚线大方块，不再为一句话占固定高度。 */
            <EmptyState icon={<Puzzle />} title={t('plugins.empty')} />
          ) : (
            <div className="min-h-0 space-y-3 overflow-auto p-3">
              <div className="grid gap-2 sm:grid-cols-2 xl:grid-cols-4" aria-label={t('plugins.summaryTitle', { defaultValue: '汇总' })}>
                {MANAGED_DIRS.map((dir) => {
                  const items = allPlugins.filter((plugin) => plugin.dir === dir)
                  const enabled = items.filter((plugin) => plugin.enabled).length
                  return (
                    <div key={dir} className="rounded-lg border bg-muted/20 p-2.5">
                      <div className="flex items-center justify-between gap-2">
                        <span className="text-xs font-semibold">{dirLabel(t, dir)}</span>
                        <Badge variant="outline">{items.length}</Badge>
                      </div>
                      <div className="mt-1 text-[11px] text-muted-foreground">
                        {t('plugins.summaryStatus', { defaultValue: '启用 {{enabled}} · 禁用 {{disabled}}', enabled, disabled: items.length - enabled })}
                      </div>
                      <div className="mt-1 text-xs tabular-nums text-muted-foreground">
                        {t('plugins.summarySize', { defaultValue: '总大小 {{size}}', size: formatFileSize(items.reduce((sum, plugin) => sum + plugin.size, 0)) })}
                      </div>
                    </div>
                  )
                })}
              </div>

              <div className="flex flex-col gap-2 rounded-lg border bg-card p-2.5 md:flex-row md:items-center">
                <Input
                  value={query}
                  onChange={(event) => setQuery(event.target.value)}
                  placeholder={t('plugins.searchPlaceholder', { defaultValue: '搜索名称 / 目录 / 元数据' })}
                  aria-label={t('plugins.searchPlaceholder', { defaultValue: '搜索名称 / 目录 / 元数据' })}
                  className="h-8 min-w-0 text-xs md:flex-1"
                />
                <Select value={statusFilter} onValueChange={(value) => setStatusFilter(value as 'all' | 'enabled' | 'disabled')}>
                  <SelectTrigger size="sm" className="w-full text-xs md:w-32" aria-label={t('plugins.statusFilter', { defaultValue: '状态筛选' })}>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="all">{t('plugins.filterAll', { defaultValue: '全部' })}</SelectItem>
                    <SelectItem value="enabled">{t('plugins.filterEnabled', { defaultValue: '已启用' })}</SelectItem>
                    <SelectItem value="disabled">{t('plugins.filterDisabled', { defaultValue: '已禁用' })}</SelectItem>
                  </SelectContent>
                </Select>
                {hasFilters && (
                  <Button size="sm" variant="ghost" onClick={clearFilters}>
                    {t('plugins.clearFilters', { defaultValue: '清除筛选' })}
                  </Button>
                )}
              </div>

              <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
                <span>{t('plugins.summaryTotal', { defaultValue: '当前 {{current}} / 总数 {{total}}', current: filteredPlugins.length, total: allPlugins.length })}</span>
                <span>{t('plugins.summaryEnabled', { defaultValue: '已启用 {{count}}', count: enabledCount })}</span>
                <span>{t('plugins.summaryDisabled', { defaultValue: '已禁用 {{count}}', count: disabledCount })}</span>
                <span>{t('plugins.summaryTotalSize', { defaultValue: '总大小 {{size}}', size: formatFileSize(totalSize) })}</span>
              </div>

              {filteredPlugins.length === 0 ? (
                <EmptyState
                  icon={<Puzzle />}
                  title={t('plugins.filterEmpty', { defaultValue: '没有匹配的文件' })}
                  description={t('plugins.filterEmptyHint', { defaultValue: '请调整名称、目录、元数据或状态筛选条件。' })}
                  action={
                    <Button size="sm" variant="outline" onClick={clearFilters}>
                      {t('plugins.clearFilters', { defaultValue: '清除筛选' })}
                    </Button>
                  }
                />
              ) : (
                grouped.map(({ dir, items, total }) => (
                  <section key={dir} aria-label={dirLabel(t, dir)} className="rounded-lg border">
                    <div className="flex items-center gap-2 border-b bg-muted/50 px-3 py-2">
                      <h3 className="text-sm font-semibold">{dirLabel(t, dir)}</h3>
                      <Badge variant="outline">{items.length} / {total}</Badge>
                    </div>
                    {items.length === 0 ? (
                      <p className="px-3 py-3 text-center text-sm text-muted-foreground">{t('plugins.sectionEmpty')}</p>
                    ) : (
                      <Table className="block md:table" containerClassName="overflow-visible md:overflow-x-auto">
                        <TableHeader className="hidden md:table-header-group">
                          <TableRow>
                            <TableHead>{t('plugins.name')}</TableHead>
                            <TableHead>{t('plugins.metadata')}</TableHead>
                            <TableHead className="w-24">{t('plugins.status')}</TableHead>
                            <TableHead className="w-24 text-right">{t('plugins.size')}</TableHead>
                            <TableHead className="w-44 text-right">{t('plugins.actions')}</TableHead>
                          </TableRow>
                        </TableHeader>
                        <TableBody className="block md:table-row-group">
                          {items.map((p) => (
                            <TableRow
                              key={`${p.dir}/${p.name}`}
                              className="block rounded-md border-b bg-card px-2 py-2 last:border-b-0 md:table-row md:rounded-none md:px-0 md:py-0"
                            >
                              <TableCell className="block px-1 py-1.5 md:table-cell md:px-2 md:py-1.5">
                                <div className="font-mono text-xs break-all">{p.name}</div>
                                <div className="mt-1 text-xs text-muted-foreground">{p.dir}</div>
                              </TableCell>
                              <TableCell className="block px-1 py-1.5 text-xs text-muted-foreground md:table-cell md:px-2 md:py-1.5">
                                <span className="mr-2 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground md:hidden">
                                  {t('plugins.metadata')}
                                </span>
                                {pluginMetadata(p)}
                              </TableCell>
                              <TableCell className="block px-1 py-1.5 md:table-cell md:px-2 md:py-1.5">
                                <span className="mr-2 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground md:hidden">
                                  {t('plugins.status')}
                                </span>
                                {p.enabled ? (
                                  <Badge className="bg-emerald-500/15 text-emerald-600 dark:text-emerald-400">
                                    {t('plugins.statusEnabled')}
                                  </Badge>
                                ) : (
                                  <Badge variant="secondary">{t('plugins.statusDisabled')}</Badge>
                                )}
                              </TableCell>
                              <TableCell className="block px-1 py-1.5 tabular-nums text-xs text-muted-foreground md:table-cell md:px-2 md:py-1.5 md:text-right">
                                <span className="mr-2 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground md:hidden">
                                  {t('plugins.size')}
                                </span>
                                {formatFileSize(p.size)}
                              </TableCell>
                              <TableCell className="block px-1 py-1.5 md:table-cell md:px-2 md:py-1.5 md:text-right">
                                <span className="mr-2 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground md:hidden">
                                  {t('plugins.actions')}
                                </span>
                                <div className="flex flex-wrap gap-1.5 md:justify-end">
                                  <Button
                                    size="xs"
                                    variant="outline"
                                    disabled={isToggling}
                                    onClick={() => onToggle?.({ name: p.name, dir: p.dir })}
                                  >
                                    {p.enabled ? t('plugins.disable') : t('plugins.enable')}
                                  </Button>
                                  <Button
                                    size="xs"
                                    variant="ghost"
                                    className="text-destructive hover:text-destructive"
                                    disabled={isDeleting}
                                    onClick={() => setDeleteTarget(p)}
                                  >
                                    {t('plugins.delete')}
                                  </Button>
                                </div>
                              </TableCell>
                            </TableRow>
                          ))}
                        </TableBody>
                      </Table>
                    )}
                  </section>
                ))
              )}
            </div>
          )}
        </Panel>
      </div>

      {/* 右栏 38%：需关注 + 上传投放 + 市场。xl 以下退成整页纵向堆叠，权重只在 xl 生效——
          窄屏若仍按权重分高度，两栏会互相挤压，页面该滚的时候滚不动。 */}
      <div className="flex flex-none flex-col gap-2 xl:min-h-0 xl:flex-1">
        {/* 需关注：重启才生效是本页最容易踩的坑，原先是横铺整宽的琥珀条，现在收成一张窄卡。 */}
        <Panel
          className="flex-none"
          tone="warning"
          icon={<AlertTriangle className="size-3.5" />}
          title={t('plugins.noticeTitle')}
        >
          <p className="text-xs text-status-warning">{t('plugins.restartHint')}</p>
        </Panel>

        {/* 上传投放：目录选择 / 上传按钮 / 拖拽区 / 进度条同属一件事，合到一张卡里，
            不再让「选目录」在页头、「拖到这里」在页中隔着一条横幅。 */}
        <Panel
          className="flex-none"
          bodyClassName="flex flex-col gap-2 p-3"
          icon={<UploadCloud className="size-3.5" />}
          title={t('plugins.upload')}
        >
          <div className="flex flex-wrap items-center gap-2">
            <Select value={uploadDir} onValueChange={(v) => setUploadDir(v as ManagedDir)}>
              <SelectTrigger size="sm" className="w-32">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {MANAGED_DIRS.map((dir) => (
                  <SelectItem key={dir} value={dir}>
                    {dirLabel(t, dir)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Button size="sm" disabled={isUploading} onClick={() => fileInputRef.current?.click()}>
              {t('plugins.upload')}
            </Button>
            <input
              ref={fileInputRef}
              type="file"
              accept={UPLOAD_ACCEPT[uploadDir]}
              className="hidden"
              onChange={onPickFile}
            />
          </div>
          <div className="grid gap-1 rounded-md bg-muted/30 px-2.5 py-2 text-xs text-muted-foreground sm:grid-cols-3">
            <span>
              {t('plugins.uploadTarget', { defaultValue: '目标目录：{{dir}}', dir: dirLabel(t, uploadDir) })}
            </span>
            <span>
              {t('plugins.uploadFormats', { defaultValue: '允许格式：{{extensions}}', extensions: UPLOAD_ACCEPT[uploadDir] })}
            </span>
            <span>{t('plugins.uploadOverwriteHint', { defaultValue: '同名文件需确认覆盖，通常重启后生效。' })}</span>
          </div>
          <div
            data-testid="plugin-dropzone"
            className={cn(
              'rounded-lg border border-dashed px-3 py-2.5 text-xs transition-colors',
              dragActive ? 'border-primary bg-primary/5 text-primary' : 'border-muted-foreground/30 text-muted-foreground',
            )}
            onDragEnter={(e) => {
              e.preventDefault()
              setDragActive(true)
            }}
            onDragOver={(e) => {
              e.preventDefault()
              e.dataTransfer.dropEffect = 'copy'
            }}
            onDragLeave={() => setDragActive(false)}
            onDrop={onDrop}
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span>{t('plugins.dropUploadHint', { dir: dirLabel(t, uploadDir), extensions: UPLOAD_ACCEPT[uploadDir] })}</span>
              {uploadProgress && (
                <span className="font-mono text-xs" role="status">
                  {t('plugins.uploadProgress', {
                    name: uploadProgress.fileName,
                    percent: uploadPercent(uploadProgress),
                  })}
                </span>
              )}
            </div>
            {uploadProgress && (
              <Progress
                className="mt-2 h-1.5 bg-muted"
                value={uploadPercent(uploadProgress)}
                aria-label={t('plugins.uploadProgress', {
                  name: uploadProgress.fileName,
                  percent: uploadPercent(uploadProgress),
                })}
              />
            )}
          </div>
        </Panel>

        {/* 市场：入口尚未接通（按钮 disabled），单独一张窄卡说明缘由，不再占页头一格。 */}
        <Panel className="flex-none" bodyClassName="flex flex-col items-start gap-2 p-3" icon={<Store className="size-3.5" />} title={t('plugins.market')}>
          <EmptyState
            className="w-full px-2 py-3"
            icon={<Store />}
            title={t('plugins.marketEmpty', { defaultValue: '插件市场暂不可用' })}
            description={t('plugins.marketSoon')}
            action={
              <Button size="sm" variant="outline" disabled title={t('plugins.marketSoon')}>
                <Store className="mr-1 size-3.5" aria-hidden="true" />
                {t('plugins.market')}
              </Button>
            }
          />
        </Panel>
      </div>

      <DangerConfirm
        open={!!deleteTarget}
        title={t('plugins.deleteTitle')}
        description={t('plugins.deleteConfirm', { name: deleteTarget?.name ?? '' })}
        confirmLabel={t('plugins.delete')}
        confirmText={deleteTarget?.name ?? ''}
        scope="group"
        onConfirm={confirmDelete}
        onCancel={() => setDeleteTarget(null)}
      />
      <DangerConfirm
        open={!!overwriteTarget}
        title={t('plugins.overwriteTitle')}
        description={t('plugins.overwriteConfirm', { name: overwriteTarget?.file.name ?? '' })}
        confirmLabel={t('plugins.overwrite')}
        onConfirm={confirmOverwrite}
        onCancel={() => setOverwriteTarget(null)}
      />
      {batchDeployOpen && (
        <PluginBatchDeployDialog
          defaultTargetId={instanceId}
          onOpenChange={setBatchDeployOpen}
          assets={assets}
          isAssetsLoading={isAssetsLoading}
          instances={instances}
          isInstancesLoading={isInstancesLoading}
          isDeploying={isDeploying}
          onBatchDeploy={onBatchDeploy}
          deployResult={deployResult}
          onInstanceQueryChange={onInstanceQueryChange}
        />
      )}
    </div>
  )
}

function PluginBatchDeployDialog({
  defaultTargetId,
  onOpenChange,
  assets = [],
  isAssetsLoading = false,
  instances = [],
  isInstancesLoading = false,
  isDeploying = false,
  onBatchDeploy,
  deployResult = null,
  onInstanceQueryChange,
}: {
  defaultTargetId: number
  onOpenChange: (open: boolean) => void
  assets?: AssetInfo[]
  isAssetsLoading?: boolean
  instances?: InstanceInfo[]
  isInstancesLoading?: boolean
  isDeploying?: boolean
  onBatchDeploy?: (args: {
    assetIds: number[]
    target: { ids: number[] }
    destination: 'plugins' | 'mods'
    overwrite: boolean
  }) => void
  deployResult?: {
    total: number
    succeeded: number
    failed: number
    skipped?: number
    requestedInstances?: number
    requestedAssets?: number
  } | null
  /** 实例搜索词变化通知（应用侧据此外发查询）。 */
  onInstanceQueryChange?: (query: string) => void
}) {
  const { t } = useTranslation()
  const [query, setQuery] = useState('')
  const [selectedAssets, setSelectedAssets] = useState<Set<number>>(new Set())
  const [selectedInstances, setSelectedInstances] = useState<Set<number>>(new Set([defaultTargetId]))
  const [destination, setDestination] = useState<'plugins' | 'mods'>('plugins')
  const [overwrite, setOverwrite] = useState(false)
  const [confirming, setConfirming] = useState(false)
  const suppressParentCloseRef = useRef(false)

  // 资产与实例候选由 props 注入：本视图不触达 api。
  const pluginAssets = assets
  const result = deployResult
  const canSubmit = selectedAssets.size > 0 && selectedInstances.size > 0 && !isDeploying

  const toggleAsset = (id: number) => {
    setSelectedAssets((current) => toggleSetValue(current, id))
  }
  const toggleInstance = (id: number) => {
    setSelectedInstances((current) => toggleSetValue(current, id))
  }

  const handleDialogOpenChange = (open: boolean) => {
    if (!open && (confirming || suppressParentCloseRef.current)) return
    onOpenChange(open)
  }
  const suppressParentClose = () => {
    suppressParentCloseRef.current = true
    setTimeout(() => {
      suppressParentCloseRef.current = false
    }, 200)
  }
  const submit = () => {
    if (!canSubmit) return
    suppressParentClose()
    setConfirming(true)
  }
  const cancelConfirm = () => {
    suppressParentClose()
    setConfirming(false)
  }
  const confirmDeploy = () => {
    if (!canSubmit) return
    suppressParentClose()
    setConfirming(false)
    onBatchDeploy?.({
      assetIds: [...selectedAssets],
      target: { ids: [...selectedInstances] },
      destination,
      overwrite,
    })
  }

  return (
    <>
      <Dialog open onOpenChange={handleDialogOpenChange}>
        <DialogContent className={`${scrollableDialogContentClass} sm:max-w-3xl`}>
          <DialogHeader>
            <DialogTitle>{t('plugins.batchDeployTitle')}</DialogTitle>
          </DialogHeader>
          <ScrollableDialogBody className="space-y-4">
          <section className="space-y-2">
            <div className="flex items-center justify-between gap-2">
              <h3 className="text-sm font-semibold">{t('plugins.batchAssets')}</h3>
              <Badge variant="outline">{selectedAssets.size}</Badge>
            </div>
            {isAssetsLoading ? (
              <p className="text-xs text-muted-foreground">{t('common.loading')}</p>
            ) : pluginAssets.length === 0 ? (
              <p className="rounded-md border border-dashed p-4 text-center text-xs text-muted-foreground">
                {t('plugins.batchNoAssets')}
              </p>
            ) : (
              <div className="grid gap-2 sm:grid-cols-2">
                {pluginAssets.map((asset) => (
                  <PluginBatchAssetOption
                    key={asset.id}
                    asset={asset}
                    checked={selectedAssets.has(asset.id)}
                    onCheckedChange={() => toggleAsset(asset.id)}
                  />
                ))}
              </div>
            )}
          </section>

          <section className="space-y-2">
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="text-sm font-semibold">{t('plugins.batchTargets')}</h3>
              <Badge variant="outline">{selectedInstances.size}</Badge>
              <Input
                value={query}
                onChange={(e) => {
                  setQuery(e.target.value)
                  // 搜索词变化即通知外壳（查询在应用侧，视图只持有输入态）。
                  onInstanceQueryChange?.(e.target.value)
                }}
                placeholder={t('plugins.batchSearchTargets')}
                className="ml-auto h-8 w-56 text-xs"
              />
            </div>
            {isInstancesLoading ? (
              <p className="text-xs text-muted-foreground">{t('common.loading')}</p>
            ) : (
              <div className="grid max-h-56 gap-2 overflow-auto pr-1 sm:grid-cols-2">
                {instances.map((instance) => (
                  <PluginBatchInstanceOption
                    key={instance.id}
                    instance={instance}
                    checked={selectedInstances.has(instance.id)}
                    onCheckedChange={() => toggleInstance(instance.id)}
                  />
                ))}
              </div>
            )}
          </section>

          <section className="grid gap-3 sm:grid-cols-2">
            <label className="flex flex-col gap-1 text-xs">
              <span className="text-muted-foreground">{t('plugins.batchDestination')}</span>
              <Select value={destination} onValueChange={(v) => setDestination(v as 'plugins' | 'mods')}>
                <SelectTrigger size="sm">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="plugins">{t('plugins.dirPlugins')}</SelectItem>
                  <SelectItem value="mods">{t('plugins.dirMods')}</SelectItem>
                </SelectContent>
              </Select>
            </label>
            <label className="flex items-center gap-2 self-end rounded-md border p-2 text-xs">
              <Checkbox checked={overwrite} onCheckedChange={(v) => setOverwrite(v === true)} />
              <span>{t('plugins.batchOverwrite')}</span>
            </label>
          </section>

          {result && (
            <div className="rounded-md border bg-muted/30 p-3 text-xs">
              <div className="font-semibold">
                {t('plugins.batchResult', {
                  succeeded: result.succeeded,
                  failed: result.failed,
                  skipped: result.skipped,
                })}
              </div>
              <div className="mt-1 text-muted-foreground">
                {t('plugins.batchRequested', {
                  instances: result.requestedInstances,
                  assets: result.requestedAssets,
                })}
              </div>
            </div>
          )}
          </ScrollableDialogBody>
          <DialogFooter>
            <Button variant="outline" onClick={() => onOpenChange(false)}>
              {t('common.cancel')}
            </Button>
            <Button disabled={!canSubmit} onClick={submit}>
              {isDeploying ? t('plugins.batchDeploying') : t('plugins.batchSubmit')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <DangerConfirm
        open={confirming}
        title={t('plugins.batchConfirmTitle')}
        description={t('plugins.batchConfirmDesc', {
          instances: selectedInstances.size,
          assets: selectedAssets.size,
        })}
        confirmLabel={t('plugins.batchConfirm')}
        onConfirm={confirmDeploy}
        onCancel={cancelConfirm}
      />
    </>
  )
}

function PluginBatchAssetOption({
  asset,
  checked,
  onCheckedChange,
}: {
  asset: AssetInfo
  checked: boolean
  onCheckedChange: () => void
}) {
  const { t } = useTranslation()
  return (
    <label className="flex cursor-pointer items-start gap-2 rounded-md border p-2 text-xs hover:bg-accent/40">
      <Checkbox
        checked={checked}
        onCheckedChange={onCheckedChange}
        aria-label={t('plugins.batchSelectAsset', { name: asset.filename })}
      />
      <span className="min-w-0">
        <span className="block truncate font-medium">{asset.filename}</span>
        <span className="block text-muted-foreground">
          {asset.version || '—'} · {formatFileSize(asset.size)}
        </span>
      </span>
    </label>
  )
}

function PluginBatchInstanceOption({
  instance,
  checked,
  onCheckedChange,
}: {
  instance: InstanceInfo
  checked: boolean
  onCheckedChange: () => void
}) {
  const { t } = useTranslation()
  return (
    <label className="flex cursor-pointer items-center gap-2 rounded-md border p-2 text-xs hover:bg-accent/40">
      <Checkbox
        checked={checked}
        onCheckedChange={onCheckedChange}
        aria-label={t('plugins.batchSelectInstance', { name: instance.name })}
      />
      <span className="min-w-0">
        <span className="block truncate font-medium">{instance.name}</span>
        <span className="block text-muted-foreground">
          {instance.status} · {instance.role}
        </span>
      </span>
    </label>
  )
}

function toggleSetValue(values: Set<number>, value: number): Set<number> {
  const next = new Set(values)
  if (next.has(value)) next.delete(value)
  else next.add(value)
  return next
}

function uploadPercent(progress: UploadProgress): number {
  if (progress.total <= 0) return 0
  return Math.max(0, Math.min(100, Math.round((progress.loaded / progress.total) * 100)))
}

function isAcceptedUpload(file: File, dir: ManagedDir): boolean {
  return UPLOAD_ACCEPT[dir].split(',').some((ext) => file.name.toLowerCase().endsWith(ext.trim().toLowerCase()))
}

function dirLabel(t: ReturnType<typeof useTranslation>['t'], dir: ManagedDir | string): string {
  const key: Record<string, string> = {
    plugins: 'plugins.dirPlugins',
    mods: 'plugins.dirMods',
    resourcepacks: 'plugins.dirResourcepacks',
    datapacks: 'plugins.dirDatapacks',
  }
  return t(key[dir] || 'plugins.dirPlugins')
}

function pluginMetadata(p: PluginInfo): string {
  const parts = [p.version, p.author, ...(p.dependencies || [])].filter(Boolean)
  return parts.length > 0 ? parts.join(' · ') : '—'
}
