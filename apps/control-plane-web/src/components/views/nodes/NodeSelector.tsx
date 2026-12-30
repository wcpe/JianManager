import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Check, ChevronDown, Search, Server, ServerOff, Wrench } from 'lucide-react'

import { cn } from '@jianmanager/ui'
import { Popover, PopoverContent, PopoverTrigger } from '@jianmanager/ui/components/popover'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'

/**
 * 节点选择器（下拉）：替代原来的左侧节点列表。
 *
 * 【为什么改成下拉】原左栏是「列表页的弱化副本」——列表页已有完整的筛/排/分页，
 * 左栏只有名字和状态点，两处都能看节点列表，功能重叠（用户指出）。云厂商控制台的做法是
 * **顶部一个地域/实例选择器 + 内容占满宽度**：切换目标用选择器，看内容用大屏。
 * 现在左栏空间还给内容区（从 ~288px 变成全宽），切换仍然只需两次点击。
 *
 * 【为什么自带搜索】36~100 台时针点滚动找名字很慢；搜索是这一层唯一必需的筛选能力
 * （其余筛选统一回列表页做，避免又一次能力重复）。
 *
 * 【分组依据】按状态分组（离线 / 维护中 / 在线）：这三类的处理优先级不同，
 * 把「需要处理的」排在前面，比按字母序更有用。
 */
/** 节点选择器需要的最小字段集（活跃/归档节点都满足）。 */
export interface NodeSelectorItem {
  id: number
  name: string
  host: string
  status: number
  maintenance: boolean
}

export function NodeSelector({
  nodes,
  selectedId,
  onSelect,
  className,
}: {
  /** 只需要「能被选中的节点」这一子集：活跃节点与归档节点都能传（两者字段并不相同）。 */
  nodes: NodeSelectorItem[]
  selectedId: number | null
  onSelect: (id: number) => void
  className?: string
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')

  const selected = nodes.find((n) => n.id === selectedId) ?? null

  const groups = useMemo(() => {
    const q = query.trim().toLowerCase()
    const match = (n: NodeSelectorItem) =>
      q === '' || n.name.toLowerCase().includes(q) || n.host.toLowerCase().includes(q)
    const pool = nodes.filter(match)
    return [
      { key: 'starting', label: t('nodes.starting'), items: pool.filter(n => n.status === 2 && !n.maintenance), icon: Server },
      { key: 'offline', label: t('nodes.offline'), items: pool.filter((n) => n.status === 0), icon: ServerOff },
      {
        key: 'maintenance',
        label: t('nodes.maintenance'),
        items: pool.filter((n) => n.status !== 0 && n.maintenance),
        icon: Wrench,
      },
      {
        key: 'online',
        label: t('nodes.online'),
        items: pool.filter((n) => n.status === 1 && !n.maintenance),
        icon: Server,
      },
    ].filter((g) => g.items.length > 0)
  }, [nodes, query, t])

  if (!selected) return null

  return (
    <Popover open={open} onOpenChange={next => { setOpen(next); if (!next) setQuery('') }}>
      <PopoverTrigger asChild>
      <Button
        type="button"
        variant="outline"
        size="sm"
        aria-label={t('nodes.switchNode', { name: selected.name })}
        className={cn('h-9 max-w-[min(280px,42vw)] gap-1.5', className)}
      >
        <span
          className={cn(
            'size-2 shrink-0 rounded-full',
            selected.status === 1
              ? selected.maintenance
                ? 'bg-status-warning'
                : 'bg-status-success'
              : 'bg-status-danger',
          )}
          aria-hidden
        />
        <span className="truncate font-medium">{selected.name}</span>
        <span className="hidden max-w-36 truncate text-[11px] tabular-nums text-muted-foreground lg:inline">{selected.host}</span>
        <ChevronDown className={cn('size-3.5 shrink-0 transition-transform', open && 'rotate-180')} aria-hidden />
      </Button>

      </PopoverTrigger>
      <PopoverContent
        align="start" collisionPadding={12}
        aria-label={t('nodes.switchNodeList')} data-testid="node-selector-panel"
        className="flex max-h-[min(var(--radix-popover-content-available-height),460px)] w-[min(20rem,calc(100vw-1.5rem))] flex-col overflow-hidden p-0"
      >
            <div className="relative border-b p-2">
              <Search className="pointer-events-none absolute left-4 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground" />
              <Input
                autoFocus
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder={t('nodes.searchPlaceholder')}
                aria-label={t('nodes.searchPlaceholder')}
                className="h-8 pl-8 text-xs"
              />
            </div>
            <div role="listbox" aria-label={t('nodes.switchNodeList')} className="min-h-0 flex-1 overflow-y-auto p-1">
              {groups.length === 0 ? (
                <p className="px-2 py-4 text-center text-xs text-muted-foreground">{t('nodes.searchEmpty')}</p>
              ) : (
                groups.map((group) => (
                  <div key={group.key} className="mb-1 last:mb-0">
                    {/* 组头：状态 + 数量。离线排最前——需要处理的先看到。 */}
                    <div className="flex items-center gap-1 px-2 py-1 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground/70">
                      <group.icon className="size-3" aria-hidden />
                      {group.label}
                      <span className="tabular-nums">{group.items.length}</span>
                    </div>
                    {group.items.map((n) => {
                      const active = n.id === selectedId
                      return (
                        <button
                          key={n.id}
                          type="button"
                          role="option"
                          aria-selected={active}
                          data-testid="node-selector-option"
                          onClick={() => {
                            onSelect(n.id)
                            setOpen(false)
                            setQuery('')
                          }}
                          className={cn(
                            'flex min-h-10 w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs outline-none',
                            'transition-colors hover:bg-accent focus-visible:bg-accent',
                            active && 'bg-accent',
                          )}
                        >
                          <span
                            className={cn(
                              'size-1.5 shrink-0 rounded-full',
                              n.status === 1
                                ? n.maintenance
                                  ? 'bg-status-warning'
                                  : 'bg-status-success'
                                : 'bg-status-danger',
                            )}
                            aria-hidden
                          />
                          <span className="min-w-0 flex-1 truncate font-medium">{n.name}</span>
                          <span className="max-w-[45%] truncate text-[11px] tabular-nums text-muted-foreground">{n.host}</span>
                          {active && <Check className="size-3.5 shrink-0 text-primary" aria-hidden />}
                        </button>
                      )
                    })}
                  </div>
                ))
              )}
            </div>
      </PopoverContent>
    </Popover>
  )
}
