import { useRef } from 'react'
import { useTranslation } from 'react-i18next'
import {
  ArrowLeft, ArrowUpDown, Check, ChevronDown, Folder, FolderOpen, FolderPlus,
  Folders, GripVertical, List, Network, Server, SlidersHorizontal, Tags, X, Search,
} from 'lucide-react'
import { cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import {
  Select, SelectContent, SelectItem, SelectTrigger, SelectValue,
} from '@jianmanager/ui/components/select'
import {
  DropdownMenu, DropdownMenuCheckboxItem, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel,
  DropdownMenuRadioGroup, DropdownMenuRadioItem,
  DropdownMenuSeparator, DropdownMenuTrigger,
} from '@jianmanager/ui/components/dropdown-menu'
import { GROUP_MODES, SORT_MODES, type GroupMode, type SortMode } from '@/lib/console/sidebar-sections'
import type { StatusFilterKey } from '@/lib/console/sidebar-instance-status'
import type { InstanceGroupNode } from '@/lib/instances/instance-group'

const modes = {
  all: { label: 'modeAll', icon: List },
  free: { label: 'modeFree', icon: Folder },
  groupTree: { label: 'modeGroupTree', icon: Folders },
  node: { label: 'modeNode', icon: Server },
  network: { label: 'modeNetwork', icon: Network },
  tag: { label: 'modeTag', icon: Tags },
} as const

const sorts = {
  name: 'sortName', created: 'sortCreated', status: 'sortStatus', port: 'sortPort',
} as const
const filters = {
  running: 'filterRunning', transition: 'filterTransition', abnormal: 'filterAbnormal', stopped: 'filterStopped',
} as const satisfies Record<StatusFilterKey, string>

const menuMotion = 'motion-safe:data-[state=open]:animate-[jm-panel-up_150ms_ease-out] motion-safe:data-[state=closed]:animate-[jm-panel-down_100ms_ease-in] motion-reduce:animate-none'
const toolClass = 'h-8 shrink-0 rounded-md px-1.5 text-xs font-medium text-muted-foreground hover:bg-muted hover:text-foreground data-[state=open]:bg-muted data-[state=open]:text-foreground'

interface ToolbarProps {
  query: string
  onQueryChange: (query: string) => void
  mode: GroupMode
  onModeChange: (mode: GroupMode) => void
  sort: SortMode
  onSortChange: (sort: SortMode) => void
  statusFilter: ReadonlySet<StatusFilterKey>
  onToggleFilter: (key: StatusFilterKey) => void
  onClearFilters: () => void
  create?: { label: string; onClick: () => void; disabled: boolean; title?: string }
}

export function ServerListToolbar({
  query, onQueryChange, mode, onModeChange, sort, onSortChange,
  statusFilter, onToggleFilter, onClearFilters, create,
}: ToolbarProps) {
  const { t } = useTranslation()
  const input = useRef<HTMLInputElement>(null)
  const ModeIcon = modes[mode].icon
  const manual = mode === 'free' && !query.trim()
  const SortIcon = statusFilter.size ? SlidersHorizontal : manual ? GripVertical : ArrowUpDown
  const clearSearch = () => {
    onQueryChange('')
    input.current?.focus()
  }
  const sortLabel = t('sidebarResource.' + (manual ? 'sortManual' : sorts[sort] + 'Short'))
  return (
    <div data-slot="sidebar-resource-toolbar" className="mx-[9px] mt-2 mb-1 flex shrink-0 flex-col gap-1">
      <div className="relative">
        <Search className="pointer-events-none absolute top-1/2 left-2 size-3.5 -translate-y-1/2 text-muted-foreground/70" />
        <Input
          ref={input} value={query} onChange={event => onQueryChange(event.target.value)}
          onKeyDown={event => {
            if (event.key === 'Escape' && query && !event.nativeEvent.isComposing) {
              event.preventDefault()
              event.stopPropagation()
              clearSearch()
            }
          }}
          placeholder={t('sidebarResource.searchPlaceholder')}
          aria-label={t('sidebarResource.searchLabel')}
          className="h-8 bg-muted/30 pr-8 pl-7 text-xs shadow-none"
        />
        {query && (
          <Button type="button" variant="invisible" size="auto" aria-label={t('operations.clearSearch')}
            className="absolute top-0 right-0 size-8 text-muted-foreground hover:text-foreground" onClick={clearSearch}>
            <X className="size-3.5" />
          </Button>
        )}
      </div>
      <div className="flex min-w-0 items-center gap-0.5">
        <Select value={mode} onValueChange={value => onModeChange(value as GroupMode)}>
          <SelectTrigger
            data-testid="sidebar-group-mode-select" aria-label={t('sidebarResource.groupMode')} size="sm"
            className="min-w-0 flex-1 justify-start gap-1 border-transparent px-1.5 text-xs font-medium shadow-none hover:bg-muted data-[state=open]:bg-muted dark:bg-transparent [&>svg:last-child]:size-3.5 [&>svg:last-child]:transition-transform [&>svg:last-child]:duration-150 motion-reduce:[&>svg:last-child]:transition-none data-[state=open]:[&>svg:last-child]:rotate-180"
          >
            <ModeIcon className="size-3.5 text-primary" />
            <SelectValue>{t('sidebarResource.' + modes[mode].label)}</SelectValue>
          </SelectTrigger>
          <SelectContent position="popper" align="start" collisionPadding={8}
            className={cn('w-52 rounded-lg', menuMotion)}>
            {GROUP_MODES.map(item => {
              const { icon: Icon, label } = modes[item]
              return (
                <SelectItem key={item} value={item} data-value={item} textValue={t('sidebarResource.' + label)}
                  className="cursor-pointer rounded-md py-2 text-xs data-[state=checked]:bg-primary/10 data-[state=checked]:text-primary">
                  <Icon className="size-4" />
                  <span>
                    <span className="block font-medium">{t('sidebarResource.' + label)}</span>
                    <span aria-hidden="true" className="mt-0.5 block text-[11px] leading-4 text-muted-foreground">
                      {t('sidebarResource.' + label + 'Hint')}
                    </span>
                  </span>
                </SelectItem>
              )
            })}
          </SelectContent>
        </Select>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button type="button" variant="invisible" size="auto"
              aria-label={t('sidebarResource.filterAndSort')} title={t('sidebarResource.filterAndSort')}
              className={cn(toolClass, 'max-w-[40%] gap-1', statusFilter.size > 0 && 'bg-primary/10 text-primary')}>
              <SortIcon className="size-3.5 shrink-0" />
              <span className="truncate">{sortLabel}</span>
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" collisionPadding={8} className={cn('w-48 rounded-lg', menuMotion)}>
            <DropdownMenuLabel className="text-[11px] text-muted-foreground">
              {t('sidebarResource.sortMode')}
            </DropdownMenuLabel>
            {manual ? (
              <p className="px-2 py-1 text-xs text-muted-foreground">{t('sidebarResource.sortManualHint')}</p>
            ) : (
              <DropdownMenuRadioGroup value={sort} onValueChange={value => onSortChange(value as SortMode)}>
                {SORT_MODES.map(item => (
                  <DropdownMenuRadioItem key={item} value={item} className="cursor-pointer py-2 text-xs">
                    {t('sidebarResource.' + sorts[item])}
                  </DropdownMenuRadioItem>
                ))}
              </DropdownMenuRadioGroup>
            )}
            <DropdownMenuSeparator />
            <DropdownMenuLabel className="text-[11px] text-muted-foreground">{t('sidebarResource.filter')}</DropdownMenuLabel>
            {(Object.keys(filters) as StatusFilterKey[]).map(key => (
              <DropdownMenuCheckboxItem key={key} className="cursor-pointer py-2 text-xs"
                checked={statusFilter.has(key)} onCheckedChange={() => onToggleFilter(key)}>
                {t('sidebarResource.' + filters[key])}
              </DropdownMenuCheckboxItem>
            ))}
            {create && (
              <>
                <DropdownMenuSeparator />
                <DropdownMenuItem className="text-xs" disabled={create.disabled} title={create.title}
                  onSelect={create.onClick} data-testid={mode === 'free' ? 'sidebar-filter-menu-new-folder' : 'sidebar-filter-menu-new-group'}>
                  <FolderPlus className="size-3.5" />{create.label}
                </DropdownMenuItem>
              </>
            )}
          </DropdownMenuContent>
        </DropdownMenu>
        {create && (
          <Button type="button" variant="invisible" size="auto" className={cn(toolClass, 'size-8')}
            onClick={create.onClick} disabled={create.disabled} aria-label={create.label}
            title={create.title ?? create.label} data-testid={mode === 'free' ? 'sidebar-resource-new-folder' : 'sidebar-resource-new-group'}>
            <FolderPlus className="size-4" />
          </Button>
        )}
      </div>
      {statusFilter.size > 0 && (
        <Button type="button" variant="invisible" size="auto" onClick={onClearFilters}
          aria-label={t('sidebarResource.clearFilters')} title={t('sidebarResource.clearFilters')}
          className="mb-1 h-6 max-w-full gap-1 self-start rounded-full bg-primary/10 px-2 text-[11px] text-primary hover:bg-primary/15">
          <span className="truncate">{[...statusFilter].map(key => t('sidebarResource.' + filters[key])).join(' · ')}</span>
          <X className="size-3 shrink-0" />
        </Button>
      )}
    </div>
  )
}

export function FolderLocation({ path, onNavigate }: {
  path: InstanceGroupNode[]
  onNavigate: (id: number | null) => void
}) {
  const { t } = useTranslation()
  const current = path.at(-1)
  if (!current) return null
  return (
    <div className="mx-[9px] mb-1 flex min-w-0 shrink-0 items-center rounded-md bg-muted/60">
      <Button type="button" variant="invisible" size="auto" className={cn(toolClass, 'size-8')}
        aria-label={t('sidebarResource.goUp')} title={t('sidebarResource.goUp')}
        onClick={() => onNavigate(path.at(-2)?.id ?? null)}>
        <ArrowLeft className="size-4" />
      </Button>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button type="button" variant="invisible" size="auto"
            aria-label={t('sidebarResource.folderPath')} title={path.map(n => n.name).join(' / ')}
            className={cn(toolClass, 'min-w-0 flex-1 justify-start gap-1.5 text-foreground')}>
            <FolderOpen className="size-3.5 shrink-0 text-primary" />
            <span className="min-w-0 truncate">{current.name}</span>
            <ChevronDown className="ml-auto size-3.5 shrink-0" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start" collisionPadding={8} className={cn('max-h-72 w-52 overflow-y-auto', menuMotion)}>
          <DropdownMenuItem className="text-xs" onSelect={() => onNavigate(null)}>
            <Folders className="size-4" />{t('sidebarResource.rootFolder')}
          </DropdownMenuItem>
          {path.map(n => (
            <DropdownMenuItem key={n.id} onSelect={() => onNavigate(n.id)} className="text-xs">
              <Folder className="size-4 shrink-0" />
              <span className="truncate" title={n.name}>{n.name}</span>
              {n.id === current.id && <Check className="ml-auto size-3.5 text-primary" />}
            </DropdownMenuItem>
          ))}
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  )
}
