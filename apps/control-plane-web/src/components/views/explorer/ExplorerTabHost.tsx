import { useCallback, useRef, useState, type PointerEvent as ReactPointerEvent, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import {
  ExternalLink,
  PanelTop,
  Plus,
  X,
  AppWindow,
} from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { cn } from '@jianmanager/ui'
import { emptyTabsState, openTab, closeTab, activateTab, floatTab, dockTab, updateTabContext } from '@/lib/explorer/explorer-tabs'
import type { ExplorerTabsState } from '@/lib/explorer/explorer-tabs'

interface ExplorerTabHostProps {
  instanceId: number
  /** 可选初始目录（深链页可传）。 */
  initialDir?: string
  initialFile?: string
  /** 
   *：标签条左端插槽。宿主的分段切换塞进已有的标签条，
   * 避免在标签条之上再多一条只放几个 pill 的横栏。
   */
  leading?: ReactNode
  /** 提示通道（本包不弹 toast）。 */
  notify: (kind: 'error', message: string) => void
  /** 
   * 透传给每个标签内 ResourceExplorer 的注入项（外壳提供）。
   /**
    * 渲染单个标签内的资源管理器（外壳注入）。
    * 包内视图不自行实例化它——那需要一整套取数注入，只有接线层才有。
    * `instanceId`/`initialDir`/`initialFile`/`draftKey`/`onContextChange` 由本组件按标签给出。
    */
   renderExplorer: (args: {
     instanceId: number
     initialDir: string
     initialFile?: string
     draftKey: string
     onContextChange: (ctx: { dir: string; file?: string; dirty: boolean }) => void
   }) => ReactNode
   }

   interface FloatGeom {
     x: number
     y: number
     w: number
     h: number
}

const MIN_W = 480
const MIN_H = 360
const DEFAULT_W = 720
const DEFAULT_H = 520

function defaultGeom(index: number): FloatGeom {
  return {
    x: 48 + index * 28,
    y: 72 + index * 28,
    w: DEFAULT_W,
    h: DEFAULT_H,
  }
}

function boundedGeom(geom: FloatGeom): FloatGeom {
  if (typeof window === 'undefined') return geom
  const maxW = Math.max(280, window.innerWidth - 16)
  const maxH = Math.max(240, window.innerHeight - 16)
  const w = Math.min(geom.w, maxW)
  const h = Math.min(geom.h, maxH)
  return {
    x: Math.max(8, Math.min(geom.x, window.innerWidth - w - 8)),
    y: Math.max(8, Math.min(geom.y, window.innerHeight - h - 8)),
    w,
    h,
  }
}

/** 
 * 资源管理器多标签 + 浮动宿主。
 * 每个标签独立 ResourceExplorer（key=tabId）；浮动时同一实例改 fixed 定位，不 remount 以保状态。
 */
export default function ExplorerTabHost({
  instanceId,
  initialDir = '',
  initialFile,
  leading,
  notify,
  renderExplorer,
}: ExplorerTabHostProps) {
  const { t } = useTranslation()
  const [state, setState] = useState<ExplorerTabsState>(() =>
    emptyTabsState({ currentDir: initialDir, openFilePath: initialFile }),
  )
  const [geoms, setGeoms] = useState<Record<string, FloatGeom>>({})
  const [zTop, setZTop] = useState(40)
  const [zMap, setZMap] = useState<Record<string, number>>({})
  const zRef = useRef(40)

  const focusFloat = useCallback((id: string) => {
    zRef.current += 1
    setZTop(zRef.current)
    setZMap((m) => ({ ...m, [id]: zRef.current }))
  }, [])

  const ensureGeom = useCallback((id: string, index: number) => {
    setGeoms((g) => (g[id] ? g : { ...g, [id]: defaultGeom(index) }))
  }, [])

  const onNewTab = () => {
    setState((s) => {
      const r = openTab(s, { currentDir: '' })
      if (!r.ok) {
        notify('error', t('files.tabsMaxReached', { max: 8 }))
        return s
      }
      return r.state
    })
  }

  const onCloseTab = (id: string) => {
    const tab = state.tabs.find((x) => x.id === id)
    if (tab?.dirty) {
      if (!window.confirm(t('files.unsavedConfirm'))) return
    }
    setState((s) => closeTab(s, id))
  }

  const onFloat = (id: string) => {
    setState((s) => {
      const r = floatTab(s, id)
      if (!r.ok) {
        if (r.reason === 'max_floats') notify('error', t('files.floatMaxReached', { max: 3 }))
        return s
      }
      const idx = r.state.tabs.findIndex((x) => x.id === id)
      ensureGeom(id, Math.max(0, idx))
      focusFloat(id)
      return r.state
    })
  }

  const onDock = (id: string) => {
    setState((s) => dockTab(s, id))
  }

  const onOpenBrowser = (id: string) => {
    const tab = state.tabs.find((x) => x.id === id)
    if (!tab) return
    const q = new URLSearchParams()
    // 目录链接保留末尾分隔符，使带点的目录也能直接打开。
    if (tab.currentDir) q.set('path', tab.openFilePath ? tab.currentDir : `${tab.currentDir}/`)
    if (tab.openFilePath) q.set('file', tab.openFilePath)
    const url = `${window.location.origin}/instances/${instanceId}/files${q.toString() ? `?${q}` : ''}`
    window.open(url, '_blank', 'noopener,noreferrer')
  }

  const onContext = useCallback((tabId: string, ctx: { dir: string; file?: string; dirty: boolean }) => {
    setState((s) => {
      const tab = s.tabs.find((x) => x.id === tabId)
      if (!tab) return s
      const nextFile = ctx.file
      if (
        tab.currentDir === ctx.dir &&
        tab.openFilePath === nextFile &&
        tab.dirty === ctx.dirty
      ) {
        return s
      }
      return updateTabContext(s, tabId, {
        dir: ctx.dir,
        file: nextFile ?? null,
        dirty: ctx.dirty,
      })
    })
  }, [])

  // 指针拖拽 / 缩放
  const dragRef = useRef<{
    id: string
    mode: 'move' | 'resize'
    startX: number
    startY: number
    orig: FloatGeom
  } | null>(null)

  const onPointerMove = useCallback((e: PointerEvent) => {
    const d = dragRef.current
    if (!d) return
    const dx = e.clientX - d.startX
    const dy = e.clientY - d.startY
    setGeoms((g) => {
      const cur = g[d.id] ?? d.orig
      if (d.mode === 'move') {
        return {
          ...g,
          [d.id]: {
            ...cur,
            x: Math.max(0, d.orig.x + dx),
            y: Math.max(0, d.orig.y + dy),
          },
        }
      }
      return {
        ...g,
        [d.id]: {
          ...cur,
          w: Math.max(MIN_W, d.orig.w + dx),
          h: Math.max(MIN_H, d.orig.h + dy),
        },
      }
    })
  }, [])

  // 具名函数声明可自引用 removeEventListener，且不触发 hooks 对 useCallback 自引用的 immutability 误报。
  function endDrag() {
    dragRef.current = null
    window.removeEventListener('pointermove', onPointerMove)
    window.removeEventListener('pointerup', endDrag)
  }

  const startDrag = (id: string, mode: 'move' | 'resize', e: ReactPointerEvent) => {
    e.preventDefault()
    focusFloat(id)
    const orig = geoms[id] ?? defaultGeom(0)
    dragRef.current = {
      id,
      mode,
      startX: e.clientX,
      startY: e.clientY,
      orig,
    }
    window.addEventListener('pointermove', onPointerMove)
    window.addEventListener('pointerup', endDrag)
  }

  const dockedTabs = state.tabs.filter((t) => !t.floated)
  const activeDocked = dockedTabs.some((t) => t.id === state.activeId)
    ? state.activeId
    : dockedTabs[0]?.id

  return (
    // min-h：停靠 pane 为 absolute，不撑开父级；控制台资源卡等祖先未给满高时避免高度塌成 0（真机）
    <div className="flex h-full min-h-0 flex-col" data-testid="explorer-tab-host">
      {/* 标签条：仅非浮动签。左端先放宿主插槽（横栏合并）。 */}
      <div className="flex shrink-0 items-center gap-1 border-b bg-muted/20 px-1 py-1">
        {leading}
        <div className="flex min-w-0 flex-1 items-center gap-0.5 overflow-x-auto">
          {dockedTabs.map((tab) => (
            <div
              key={tab.id}
              className={cn(
                'group flex max-w-[10rem] shrink-0 items-center gap-0.5 rounded-md border px-2 py-1 text-xs',
                tab.id === activeDocked
                  ? 'border-primary/40 bg-background text-foreground'
                  : 'border-transparent bg-transparent text-muted-foreground hover:bg-accent/50',
              )}
            >
              <Button
                type="button"
                variant="invisible"
                size="auto"
                className="min-w-0 truncate text-xs font-medium"
                onClick={() => setState((s) => activateTab(s, tab.id))}
                title={tab.title}
              >
                {tab.dirty ? '• ' : ''}
                {tab.title}
              </Button>
              {/* 标签条上的三个小动作钮是 16px 紧凑位（p-0.5 + size-3 图标），
                  库的 icon-xs 是 24px 会把整条标签撑高，故用 invisible+auto 保原尺寸 */}
              <Button
                type="button"
                variant="invisible"
                size="auto"
                className="rounded p-0.5 opacity-60 hover:bg-accent hover:opacity-100"
                title={t('files.floatPop')}
                aria-label={t('files.floatPop')}
                onClick={() => onFloat(tab.id)}
              >
                <PanelTop className="size-3" />
              </Button>
              <Button
                type="button"
                variant="invisible"
                size="auto"
                className="rounded p-0.5 opacity-60 hover:bg-accent hover:opacity-100"
                title={t('files.openInBrowserTab')}
                aria-label={t('files.openInBrowserTab')}
                onClick={() => onOpenBrowser(tab.id)}
              >
                <ExternalLink className="size-3" />
              </Button>
              {state.tabs.length > 1 && (
                <Button
                  type="button"
                  variant="invisible"
                  size="auto"
                  className="rounded p-0.5 opacity-60 hover:bg-destructive/10 hover:text-destructive hover:opacity-100"
                  title={t('common.close')}
                  aria-label={t('common.close')}
                  onClick={() => onCloseTab(tab.id)}
                >
                  <X className="size-3" />
                </Button>
              )}
            </div>
          ))}
        </div>
        <Button
          type="button"
          size="sm"
          variant="ghost"
          className="h-7 shrink-0 gap-1 px-2 text-xs"
          onClick={onNewTab}
          title={t('files.newTab')}
        >
          <Plus className="size-3.5" />
          {t('files.newTab')}
        </Button>
      </div>

      {/* 停靠内容区 + 各标签 Explorer（浮动的用 fixed）；min-h 与 absolute 子级配套，避免 flex 链塌缩 */}
      <div className="relative min-h-0 flex-1">
        {state.tabs.map((tab, index) => {
          const floated = tab.floated
          const geom = boundedGeom(geoms[tab.id] ?? defaultGeom(index))
          const visibleDocked = !floated && tab.id === activeDocked
          return (
            <div
              key={tab.id}
              data-testid={floated ? `explorer-float-${tab.id}` : `explorer-pane-${tab.id}`}
              data-floated={floated ? '1' : '0'}
              className={cn(
                floated
                  ? 'fixed flex max-w-[calc(100vw-1rem)] max-h-[calc(100dvh-1rem)] flex-col overflow-hidden rounded-lg border bg-background shadow-xl'
                  : visibleDocked
                    ? 'absolute inset-0 flex flex-col'
                    : 'hidden',
              )}
              style={
                floated
                  ? {
                      left: geom.x,
                      top: geom.y,
                      width: geom.w,
                      height: geom.h,
                      zIndex: zMap[tab.id] ?? zTop,
                    }
                  : undefined
              }
              onMouseDown={() => {
                if (floated) focusFloat(tab.id)
              }}
            >
              {floated && (
                <div
                  className="flex shrink-0 cursor-move items-center gap-1 border-b bg-muted/40 px-2 py-1 text-xs"
                  onPointerDown={(e) => startDrag(tab.id, 'move', e)}
                >
                  <AppWindow className="size-3.5 text-muted-foreground" />
                  <span className="min-w-0 flex-1 truncate font-medium">
                    {tab.dirty ? '• ' : ''}
                    {tab.title}
                  </span>
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    className="h-6 px-1.5 text-xs"
                    onClick={() => onDock(tab.id)}
                    onPointerDown={(e) => e.stopPropagation()}
                  >
                    {t('files.floatDock')}
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    className="h-6 px-1.5"
                    title={t('files.openInBrowserTab')}
                    onClick={() => onOpenBrowser(tab.id)}
                    onPointerDown={(e) => e.stopPropagation()}
                  >
                    <ExternalLink className="size-3" />
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    className="h-6 px-1.5"
                    title={t('common.close')}
                    onClick={() => onCloseTab(tab.id)}
                    onPointerDown={(e) => e.stopPropagation()}
                  >
                    <X className="size-3" />
                  </Button>
                </div>
              )}
              <div className="min-h-0 flex-1">
                {renderExplorer({
                  instanceId,
                  initialDir: tab.currentDir,
                  initialFile: tab.openFilePath,
                  draftKey: `resource-tab:${tab.id}`,
                  onContextChange: (ctx) => onContext(tab.id, ctx),
                })}
                </div>
              {floated && (
                <div
                  className="absolute bottom-0 right-0 h-3 w-3 cursor-se-resize"
                  onPointerDown={(e) => startDrag(tab.id, 'resize', e)}
                  aria-hidden
                />
              )}
            </div>
          )
        })}
      </div>
    </div>
  )
}