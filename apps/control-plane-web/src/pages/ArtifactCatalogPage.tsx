import { useState } from 'react'
import { Link, useLocation } from 'react-router'
import { useTranslation } from 'react-i18next'
import { isAxiosError } from 'axios'
import { ArrowLeft, Package, RefreshCw, Search, SearchX, Upload } from 'lucide-react'
import { toast } from 'sonner'
import { Button } from '@jianmanager/ui/components/button'
import { EmptyState } from '@jianmanager/ui/components/empty-state'
import { Input } from '@jianmanager/ui/components/input'
import { PageHeader, PageShell } from '@jianmanager/ui/components/layout'
import { NativeSelect, NativeSelectOption } from '@jianmanager/ui/components/native-select'
import { PaginationBar } from '@jianmanager/ui/components/pagination'
import { Panel } from '@jianmanager/ui/components/panel'
import {
  CATALOG_STATES, SERVER_ARTIFACT_TYPES, useArtifactCatalog, useCatalogDetail, useRegisterArtifact,
  type CatalogEntry, type CatalogFilters,
} from '@/api/artifactCatalog'
import { CatalogDetailDialog, CatalogTable, RegisterDialog } from '@/components/views/artifacts/ArtifactCatalogView'
import { ImportAssetDialog } from '@/components/views/runtime-assets/RuntimeAssetsPageView'
import { useAssetImport } from '@/lib/hooks/use-asset-import'
import { useDebounced } from '@/lib/hooks/use-debounced'

const INITIAL_FILTERS: CatalogFilters = { page: 1, pageSize: 20 }
type CatalogDialog = { kind: 'import' } | { kind: 'register' | 'detail'; entry: CatalogEntry }

/** 按操作区分通用错误，业务错误只呈现已翻译的原因，避免暴露存储细节。 */
function errorKey(error: unknown, action: 'list' | 'register' | 'detail') {
  if (isAxiosError<{ error?: string }>(error)) {
    const code = error.response?.data?.error
    if (error.response?.status === 401) return 'artifactCatalog.errors.UNAUTHORIZED'
    if (error.response?.status === 403) return 'artifactCatalog.errors.FORBIDDEN'
    if (code === 'ASSET_NOT_FOUND' || code === 'ASSET_UNAVAILABLE' || code === 'CHECKSUM_MISMATCH'
      || code === 'ASSET_TYPE_MISMATCH' || code === 'VERSION_CONFLICT' || (code === 'INVALID_REQUEST' && action === 'register')) {
      return `artifactCatalog.errors.${code}`
    }
  }
  return `artifactCatalog.errors.${action}`
}

function AssetDetails({ entry, onClose }: { entry: CatalogEntry; onClose: () => void }) {
  const { t } = useTranslation()
  const detail = useCatalogDetail(entry.assetId)
  return (
    <CatalogDetailDialog entry={entry} detail={detail.data} onClose={onClose}
      error={detail.isError ? t(errorKey(detail.error, 'detail')) : undefined}
      onRetry={() => void detail.refetch()} />
  )
}

/** 仅在管理员路由下挂载。筛选分页由目录接口完成，避免载入全量资产与运行时清单。 */
export default function ArtifactCatalogPage() {
  const { t } = useTranslation()
  const { state } = useLocation()
  const [filters, setFilters] = useState<CatalogFilters>(() => ({
    ...INITIAL_FILTERS, type: SERVER_ARTIFACT_TYPES.find(type => type === state?.assetType),
  }))
  const [search, setSearch] = useState<string>(() => typeof state?.assetName === 'string' ? state.assetName.slice(0, 128) : '')
  const keyword = useDebounced(search.trim(), 300)
  const [dialog, setDialog] = useState<CatalogDialog | null>(null)
  const list = useArtifactCatalog({ ...filters, keyword: keyword || undefined })
  const registration = useRegisterArtifact()
  const importer = useAssetImport((asset) => {
    // 清掉可能挡住新资产的筛选条件，用入库后返回的原名定位去重命中的旧文件。
    setSearch(asset.name || '')
    setFilters({ ...INITIAL_FILTERS, type: asset.type === 'plugin' ? 'plugin' : 'core' })
  })
  const data = list.data
  const filtered = !!(keyword || filters.type || filters.state)
  function filter(change: Partial<CatalogFilters>) {
    setFilters((current) => ({ ...current, ...change, page: 1 }))
  }
  function close() {
    setDialog(null)
    registration.reset()
  }

  return (
    <PageShell data-page="artifact-catalog">
      <PageHeader title={t('artifactCatalog.title')} description={t('artifactCatalog.intro')}
        className="max-sm:[&>div]:flex-wrap"
        actions={<>
          <Button asChild size="sm" variant="outline">
            <Link to="/runtime-assets"><ArrowLeft />{t('artifactCatalog.back')}</Link>
          </Button>
          <Button size="sm" onClick={() => setDialog({ kind: 'import' })}><Upload />{t('runtimeAssets.import')}</Button>
        </>} />
      <div className="flex flex-wrap items-center gap-2">
        <div className="relative min-w-0 flex-1 basis-64 max-sm:basis-full">
          <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input type="search" className="h-8 w-full pl-9" value={search} maxLength={128}
            aria-label={t('artifactCatalog.search')} placeholder={t('artifactCatalog.search')}
            onChange={(e) => { setSearch(e.target.value); filter({}) }} />
        </div>
        <NativeSelect className="max-sm:flex-1" size="sm" aria-label={t('artifactCatalog.type')} value={filters.type ?? ''}
          onChange={(e) => filter({ type: SERVER_ARTIFACT_TYPES.find((type) => type === e.target.value) })}>
          <NativeSelectOption value="">{t('artifactCatalog.allTypes')}</NativeSelectOption>
          {SERVER_ARTIFACT_TYPES.map((type) => <NativeSelectOption key={type} value={type}>{t(`artifactCatalog.types.${type}`)}</NativeSelectOption>)}
        </NativeSelect>
        <NativeSelect className="max-sm:flex-1" size="sm" aria-label={t('artifactCatalog.state')} value={filters.state ?? ''}
          onChange={(e) => filter({ state: CATALOG_STATES.find((state) => state === e.target.value) })}>
          <NativeSelectOption value="">{t('artifactCatalog.allStates')}</NativeSelectOption>
          {CATALOG_STATES.map((state) => <NativeSelectOption key={state} value={state}>{t(`artifactCatalog.states.${state}`)}</NativeSelectOption>)}
        </NativeSelect>
        <Button size="sm" variant="ghost" disabled={!filtered && !search && filters.page === 1 && filters.pageSize === 20} onClick={() => { setSearch(''); setFilters(INITIAL_FILTERS) }}>{t('common.reset')}</Button>
        <Button size="sm" variant="outline" className="ml-auto" disabled={list.isFetching} onClick={() => void list.refetch()}>
          <RefreshCw className={list.isFetching ? 'animate-spin motion-reduce:animate-none' : ''} />{t('common.refresh')}
        </Button>
      </div>
      <Panel bodyClassName="p-0" className="min-w-0 shrink-0" footer={data && !list.isError && (
        <div className="flex flex-wrap items-center gap-3">
          <label className="flex items-center gap-2 text-xs text-muted-foreground">
            {t('artifactCatalog.pageSize')}
            <NativeSelect size="sm" value={filters.pageSize} onChange={(e) => filter({ pageSize: Number(e.target.value) })}>
              {[20, 50, 100].map((size) => <NativeSelectOption key={size} value={size}>{size}</NativeSelectOption>)}
            </NativeSelect>
          </label>
          <PaginationBar className="flex-1 flex-wrap" page={data.page} totalPages={Math.max(1, Math.ceil(data.total / data.pageSize))}
            total={data.total} totalLabel={t('artifactCatalog.total', { count: data.total })}
            prevLabel={t('common.prevPage')} nextLabel={t('common.nextPage')}
            onChange={(page) => setFilters((current) => ({ ...current, page }))} />
        </div>
      )}>
        {list.isError ? (
          <div role="alert" className="flex flex-wrap items-center gap-3 p-4 text-sm text-danger-ink">
            {t(errorKey(list.error, 'list'))}
            <Button variant="outline" size="sm" onClick={() => void list.refetch()}>{t('common.retry')}</Button>
          </div>
        ) : !data ? <p role="status" className="p-4 text-sm text-muted-foreground">{t('common.loading')}</p>
          : data.items.length === 0 ? (
            <EmptyState icon={filtered ? <SearchX /> : <Package />} title={t(filtered ? 'artifactCatalog.noMatch' : 'artifactCatalog.empty')}
              description={filtered ? undefined : t('artifactCatalog.emptyHint')} />
          ) : (
            <CatalogTable items={data.items} onDetails={(entry) => setDialog({ kind: 'detail', entry })}
              onRegister={(entry) => setDialog({ kind: 'register', entry })} />
          )}
      </Panel>
      {dialog?.kind === 'import' && (
        <ImportAssetDialog open onOpenChange={(open) => { if (!open) close() }} types={SERVER_ARTIFACT_TYPES}
          initialType={filters.type} {...importer} />
      )}
      {dialog?.kind === 'detail' && <AssetDetails entry={dialog.entry} onClose={close} />}
      {dialog?.kind === 'register' && (
        <RegisterDialog entry={dialog.entry} pending={registration.isPending} onClose={close}
          error={registration.isError ? t(errorKey(registration.error, 'register')) : undefined}
          onSubmit={(payload) => registration.mutate(payload, {
            onSuccess: () => {
              toast.success(t('artifactCatalog.registered'))
              if (filters.state === 'pending') filter({ state: 'registered' })
              close()
            },
          })} />
      )}
    </PageShell>
  )
}
