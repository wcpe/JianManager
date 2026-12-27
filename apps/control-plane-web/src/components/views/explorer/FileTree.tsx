import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { ChevronRight, ChevronDown, Folder, FolderOpen, Home, Star } from 'lucide-react'
import type { FileInfo } from '@/lib/file-browser/file-entry'
import { joinPath } from '@/lib/shared/paths'
import { cn } from '@jianmanager/ui'
import { useVirtualRows } from '@/lib/shared/virtual-list'

/** 树节点（懒加载：children 为 undefined 表示未展开/未加载）。 */
interface TreeNode {
  name: string
  path: string
  children?: TreeNode[]
  loading?: boolean
}

interface VisibleTreeNode extends TreeNode {
  depth: number
  parentPath: string | null
}

interface FileTreeProps {
  instanceId: number
  /** 当前选中目录（高亮）。 */
  currentDir: string
  /** 点击目录回调。 */
  onSelectDir: (dir: string) => void
  /** 把某路径拖放到某目录回调（树内移动）。 */
  /** 第二参 dataTransfer 供跨窗解析条目。 */
  onDropMove: (targetDir: string, dt?: DataTransfer) => void
  /** 外部刷新信号变化时，重置树（增删改后）。 */
  refreshKey: number
  /** 
   * 拉取某目录下的条目（外壳注入，包内不依赖应用侧 api）。
   * 懒加载：仅在该目录首次展开时调用。
   */
  fetchEntries: (instanceId: number, path: string) => Promise<FileInfo[]>
  /** 用户置顶的目录路径。 */
  favorites?: string[]
  /** 切换目录收藏。 */
  onToggleFavorite?: (path: string) => void
}

const FILE_TREE_ROW_HEIGHT = 28

/** 懒加载目录树（资源管理器左栏）。点目录展开拉取子目录；支持作为拖拽移动的放置目标。 */
export default function FileTree({
  instanceId,
  currentDir,
  onSelectDir,
  onDropMove,
  refreshKey,
  fetchEntries,
  favorites = [],
  onToggleFavorite,
}: FileTreeProps) {
  const { t } = useTranslation()
  const [root, setRoot] = useState<TreeNode>({ name: '/', path: '', children: undefined })
  const [expanded, setExpanded] = useState<Set<string>>(new Set(['']))
  const [dragOver, setDragOver] = useState<string | null>(null)
  const [focusedPath, setFocusedPath] = useState('')
  const itemRefs = useRef(new Map<string, HTMLDivElement>())

  const loadChildren = useCallback(
    async (path: string): Promise<TreeNode[]> => {
      const entries = await fetchEntries(instanceId, path)
      return entries
        .filter((e) => e.isDir)
        .map((e) => ({ name: e.name, path: joinPath(path, e.name), children: undefined }))
    },
    // fetchEntries 由外壳注入的模块级取数函数，引用恒定，列入依赖不会引起重建。
    [instanceId, fetchEntries],
  )

  // 挂载或刷新：重新加载根目录子目录，保留展开集合（失效的自然不渲染）。
  useEffect(() => {
    let alive = true
    loadChildren('')
      .then((children) => {
        if (alive) setRoot({ name: '/', path: '', children })
      })
      .catch(() => {
        if (alive) setRoot({ name: '/', path: '', children: [] })
      })
    return () => {
      alive = false
    }
  }, [loadChildren, refreshKey])

  const toggle = useCallback(
    async (node: TreeNode) => {
      const isOpen = expanded.has(node.path)
      const next = new Set(expanded)
      if (isOpen) {
        next.delete(node.path)
        setExpanded(next)
        return
      }
      next.add(node.path)
      setExpanded(next)
      // 懒加载子目录（仅首次）。
      if (node.children === undefined) {
        const children = await loadChildren(node.path)
        setRoot((prev) => updateNode(prev, node.path, (n) => ({ ...n, children })))
      }
    },
    [expanded, loadChildren],
  )

  const visibleNodes = useMemo(() => flattenVisibleNodes(root, expanded), [root, expanded])
  const focusablePath = visibleNodes.some((n) => n.path === focusedPath) ? focusedPath : ''
  const { containerRef, onScroll, range } = useVirtualRows({
    total: visibleNodes.length,
    itemSize: FILE_TREE_ROW_HEIGHT,
    overscan: 8,
    fallbackViewportSize: 420,
  })
  const virtualNodes = visibleNodes.slice(range.start, range.end)
  const quickAccess = useMemo(() => {
    const preferred = ['config', 'plugins', 'logs', 'backups', 'world', 'world_nether', 'world_the_end']
    const available = new Map((root.children ?? []).map((node) => [node.name, node]))
    return preferred.map((name) => available.get(name)).filter((node): node is TreeNode => node !== undefined)
  }, [root.children])
  const favoriteNodes = useMemo(() => {
    const byPath = new Map(visibleNodes.map((node) => [node.path, node]))
    return favorites.map((path) => byPath.get(path) ?? { name: path.split('/').pop() || '/', path })
  }, [favorites, visibleNodes])

  const focusPath = useCallback((path: string) => {
    setFocusedPath(path)
    const index = visibleNodes.findIndex((n) => n.path === path)
    if (index >= 0 && containerRef.current) {
      containerRef.current.scrollTop = Math.max(0, (index - 2) * FILE_TREE_ROW_HEIGHT)
      onScroll()
    }
    queueMicrotask(() => itemRefs.current.get(path)?.focus())
  }, [containerRef, onScroll, visibleNodes])

  const moveFocus = useCallback(
    (from: string, delta: number) => {
      const index = visibleNodes.findIndex((n) => n.path === from)
      if (index < 0) return
      const next = visibleNodes[Math.min(visibleNodes.length - 1, Math.max(0, index + delta))]
      if (next) focusPath(next.path)
    },
    [focusPath, visibleNodes],
  )

  const handleKeyDown = useCallback(
    (event: KeyboardEvent<HTMLDivElement>, node: VisibleTreeNode) => {
      if (event.key === 'ArrowDown') {
        event.preventDefault()
        moveFocus(node.path, 1)
      } else if (event.key === 'ArrowUp') {
        event.preventDefault()
        moveFocus(node.path, -1)
      } else if (event.key === 'ArrowRight') {
        event.preventDefault()
        if (!expanded.has(node.path)) {
          void toggle(node)
        } else if (node.children?.[0]) {
          focusPath(node.children[0].path)
        }
      } else if (event.key === 'ArrowLeft') {
        event.preventDefault()
        if (expanded.has(node.path) && node.path !== '') {
          setExpanded((prev) => {
            const next = new Set(prev)
            next.delete(node.path)
            return next
          })
        } else if (node.parentPath !== null) {
          focusPath(node.parentPath)
        }
      } else if (event.key === 'Enter' || event.key === ' ') {
        event.preventDefault()
        onSelectDir(node.path)
        void toggle(node)
      }
    },
    [expanded, focusPath, moveFocus, onSelectDir, toggle],
  )

  const renderNode = (node: VisibleTreeNode): React.ReactNode => {
    const isOpen = expanded.has(node.path)
    const isCurrent = node.path === currentDir
    const isDropTarget = dragOver === node.path
    return (
      <div key={node.path || '__root__'}>
        <div
          ref={(el) => {
            if (el) itemRefs.current.set(node.path, el)
            else itemRefs.current.delete(node.path)
          }}
          role="treeitem"
          aria-expanded={isOpen}
          aria-selected={isCurrent}
          aria-level={node.depth + 1}
          tabIndex={focusablePath === node.path ? 0 : -1}
          className={cn(
            'flex items-center gap-1 px-1 py-0.5 text-sm cursor-pointer rounded outline-none hover:bg-accent/50 focus-visible:ring-2 focus-visible:ring-ring/40',
            isCurrent && 'bg-accent font-medium',
            isDropTarget && 'ring-1 ring-primary bg-primary/10',
          )}
          style={{ minHeight: FILE_TREE_ROW_HEIGHT, paddingLeft: `${node.depth * 12 + 4}px` }}
          onFocus={() => setFocusedPath(node.path)}
          onKeyDown={(event) => handleKeyDown(event, node)}
          onClick={() => {
            onSelectDir(node.path)
            void toggle(node)
          }}
          onDragOver={(e) => {
            e.preventDefault()
            setDragOver(node.path)
          }}
          onDragLeave={() => setDragOver((d) => (d === node.path ? null : d))}
          onDrop={(e) => {
            e.preventDefault()
            setDragOver(null)
            onDropMove(node.path, e.dataTransfer)
          }}
        >
          <span
            className="shrink-0"
            onClick={(e) => {
              e.stopPropagation()
              void toggle(node)
            }}
          >
            {isOpen ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
          </span>
          {isOpen ? <FolderOpen className="size-4 text-amber-500" /> : <Folder className="size-4 text-amber-500" />}
          <span className="min-w-0 flex-1 truncate">{node.name === '/' ? '/' : node.name}</span>
          {onToggleFavorite && node.path !== '' && (
            <button
              type="button"
              className={cn('grid size-6 shrink-0 place-items-center rounded hover:bg-accent', favorites.includes(node.path) ? 'text-amber-500' : 'text-muted-foreground/50')}
              aria-label={favorites.includes(node.path) ? `取消收藏 ${node.name}` : `收藏 ${node.name}`}
              title={favorites.includes(node.path) ? '取消收藏' : '收藏目录'}
              onClick={(event) => {
                event.stopPropagation()
                onToggleFavorite(node.path)
              }}
            >
              <Star className={cn('size-3.5', favorites.includes(node.path) && 'fill-current')} />
            </button>
          )}
        </div>
      </div>
    )
  }

  return (
    <div className="flex h-full min-h-0 flex-col text-left">
      <div className="shrink-0 border-b bg-background/70 px-2 py-2" data-testid="explorer-quick-access">
        <p className="px-2 pb-1 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">快速访问</p>
        <button
          type="button"
          className={cn('flex min-h-8 w-full items-center gap-2 rounded-md px-2 text-sm hover:bg-accent/60', currentDir === '' && 'bg-accent font-medium')}
          onClick={() => onSelectDir('')}
        >
          <Home className="size-4 text-primary" />
          <span className="truncate">工作目录</span>
        </button>
        {quickAccess.map((node) => (
          <button
            key={node.path}
            type="button"
            className={cn('flex min-h-8 w-full items-center gap-2 rounded-md px-2 text-sm hover:bg-accent/60', currentDir === node.path && 'bg-accent font-medium')}
            onClick={() => onSelectDir(node.path)}
          >
            <Folder className="size-4 text-amber-500" />
            <span className="truncate">{node.name}</span>
          </button>
        ))}
      </div>
      <div className="shrink-0 border-b px-2 py-2" data-testid="explorer-favorites">
        <p className="px-2 pb-1 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">收藏目录</p>
        {favoriteNodes.length === 0 ? (
          <p className="px-2 text-xs text-muted-foreground">在目录树中点星标即可收藏</p>
        ) : favoriteNodes.map((node) => (
          <div key={node.path} className="group flex min-w-0 items-center gap-1">
            <button
              type="button"
              className={cn('flex min-h-8 min-w-0 flex-1 items-center gap-2 rounded-md px-2 text-sm hover:bg-accent/60', currentDir === node.path && 'bg-accent font-medium')}
              onClick={() => onSelectDir(node.path)}
            >
              <Star className="size-3.5 shrink-0 fill-current text-amber-500" />
              <span className="truncate">{node.name}</span>
            </button>
            {onToggleFavorite && (
              <button
                type="button"
                className="grid size-6 shrink-0 place-items-center rounded text-muted-foreground hover:bg-accent hover:text-foreground"
                aria-label={`取消收藏 ${node.name}`}
                onClick={() => onToggleFavorite(node.path)}
              >
                <Star className="size-3.5 fill-current" />
              </button>
            )}
          </div>
        ))}
      </div>
      <div className="min-h-0 flex-1 border-t px-1 pt-2">
        <p className="px-2 pb-1 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">目录树</p>
        <div
          ref={containerRef}
          onScroll={onScroll}
          role="tree"
          aria-label={t('files.treeLabel')}
          className="h-full overflow-auto"
        >
          {range.before > 0 && <div aria-hidden="true" style={{ height: range.before }} />}
          {virtualNodes.map(renderNode)}
          {range.after > 0 && <div aria-hidden="true" style={{ height: range.after }} />}
        </div>
      </div>
    </div>
  )
}

/** 在树中按 path 定位节点并以 updater 替换（不可变更新）。 */
function updateNode(node: TreeNode, path: string, updater: (n: TreeNode) => TreeNode): TreeNode {
  if (node.path === path) return updater(node)
  if (!node.children) return node
  return { ...node, children: node.children.map((c) => updateNode(c, path, updater)) }
}

function flattenVisibleNodes(root: TreeNode, expanded: Set<string>): VisibleTreeNode[] {
  const out: VisibleTreeNode[] = []
  const walk = (node: TreeNode, depth: number, parentPath: string | null) => {
    out.push({ ...node, depth, parentPath })
    if (!expanded.has(node.path)) return
    for (const child of node.children ?? []) walk(child, depth + 1, node.path)
  }
  walk(root, 0, null)
  return out
}
