import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { ArrowLeft, Download, FileQuestion, History, Loader2, Save, X } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from '@jianmanager/ui/components/sheet'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@jianmanager/ui/components/dialog'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import CodeEditor from '@/components/views/explorer/CodeEditor'
import EditorShortcutsHelp from '@/components/views/explorer/editor/EditorShortcutsHelp'
import ArchiveViewer from '@/components/views/explorer/ArchiveViewer'
import DecompileViewer from '@/components/views/explorer/DecompileViewer'
import FileTree from '@/components/views/explorer/FileTree'
import FileList from '@/components/views/explorer/FileList'
import Toolbar from '@/components/views/explorer/Toolbar'
import SearchPanel from '@/components/views/explorer/SearchPanel'
import PromptDialog from '@/components/views/explorer/PromptDialog'
import { emptySelection, clickSelect, selectAll as selectAllKeys, pruneSelection } from '@/lib/explorer/explorer-selection'
import type { SelectionState, ClickModifiers } from '@/lib/explorer/explorer-selection'
import { cutEntries, copyEntries, planPaste } from '@/lib/explorer/explorer-clipboard'
import type { Clipboard, ClipboardEntry, PasteOp } from '@/lib/explorer/explorer-clipboard'
import { setBusClipboard, getBusClipboard, clearBusClipboard, toClipboard, subscribeBusClipboard, writeDragToDataTransfer, readDragFromDataTransfer, setDragPayload } from '@/lib/explorer/explorer-clipboard-bus'
import { joinPath, baseName, isValidName } from '@/lib/shared/paths'
import { needsDiscardConfirm } from '@/lib/shared/discard-guard'
import { emptyNavHistory, navPush, navBack, navForward, canNavBack, canNavForward } from '@/lib/shared/nav-history'
import { loadSortState, saveSortState, loadViewMode, saveViewMode, sortFiles } from '@/lib/file-browser/file-sort'
import { formatFileSize } from '@/lib/shared/format-file-size'
import type { FileSortState, FileViewMode } from '@/lib/file-browser/file-sort'
import type { ArchiveEntries, ArchiveEntryContent, FileInfo, SearchMode, SearchResult, SearchScope } from '@/lib/file-browser/file-entry'

/** 提示通道：形状与 sonner 的 toast 一致——`loading` 返回 id，`success`/`error` 可带 id 更新同一条。 */
export interface ExplorerToast {
  loading: (message: string, opts?: { id?: string | number }) => string | number
  success: (message: string, opts?: { id?: string | number }) => void
  error: (message: string, opts?: { id?: string | number }) => void
  warning: (message: string, opts?: { id?: string | number }) => void
}

/** 文件操作取数（外壳注入，包内不依赖应用侧 api）。字段与原 `@/api/files` 逐一对齐。 */
export interface ExplorerFileApi {
  fetchFileList: (instanceId: number, dir: string) => Promise<FileInfo[]>
  readFileContent: (instanceId: number, path: string) => Promise<string>
  /**
   * 可选：读取文件尾部窗口（大日志在线预览）。
   *
   * 为何不用 readFileContent 直接放大上限：日志持续追写，任何固定上限都会被越过；
   * 只读尾部才能稳定拿到“最新若干行”，且不会把整份大文件搬进浏览器。
   * 未注入时保持旧行为（超大文件仅可下载）。
   */
  readFileTail?: (instanceId: number, path: string) => Promise<{ content: string; truncated: boolean; totalSize: number }>
  writeFileContent: (instanceId: number, path: string, content: string) => Promise<void>
  deleteFile: (instanceId: number, path: string) => Promise<void>
  renameFile: (instanceId: number, from: string, to: string) => Promise<void>
  uploadFile: (
    instanceId: number,
    dir: string,
    file: File,
    onProgress?: (percent: number) => void,
  ) => Promise<void>
  downloadFile: (instanceId: number, path: string) => Promise<void>
  downloadArchive: (instanceId: number, paths: string[], name: string) => Promise<void>
  checkFileAccess: (
    instanceId: number,
    path: string,
  ) => Promise<{ exists: boolean; readable: boolean; writable: boolean }>
  chmodFile: (instanceId: number, path: string, mode?: string) => Promise<{ modeOctal: string }>
}


/** 
 * 配置增强能力。注入后资源管理器在「配置」语义下复用：
 * 打开文件时改用配置编辑器（schema 双模式 + 跨文件校验 + 配置版本），
 * 左栏顶部插入收藏/已发现配置，历史按钮打开配置版本抽屉。不注入时为纯文件资源管理器。
 */
export interface ConfigCapabilities {
  /**
   * 可选：判断某路径是否可走配置端点（配置编辑器 / 配置版本抽屉）。
   *
   * 资源管理器的树/列表呈现工作目录**全部**文件（含日志、jar 等），而后端配置面
   * 只接受 `.properties/.yml/.yaml/.toml/.json/.conf`（`ValidateConfigInstancePath`，
   * 其余一律「仅允许操作配置文件」422）。提供本判定后，**非配置文件**的打开与历史
   * 都会退回普通文件能力（`files/read` + CodeEditor、`files/versions` + 文件版本抽屉），
   * 配置文件仍走配置语义。
   *
   * 省略时向后兼容：只要注入了 config 就一律按配置处理（调用方须自行保证注入面只含
   * 配置文件，否则会重现 422）。
   */
  isConfigPath?: (path: string) => boolean
  /** 
   * 渲染打开文件的编辑器（取代默认 CodeEditor 面板）。
   * 自行读取/保存内容（走配置端点，生成配置版本），保存后调用 onAfterSave 让资源管理器刷新树与版本缓存。
   */
  renderEditor: (args: {
    instanceId: number
    path: string
    name: string
    onClose: () => void
    onAfterSave: () => void
    onOpenVersions: () => void
    /** 编辑器内部 dirty 变化时上报，供资源管理器切换/关闭守卫判断（BUG-018 #36）。 */
    onDirtyChange: (dirty: boolean) => void
    /** 搜索命中跳转目标行（1 起）；未定位时 undefined。 */
    gotoLine?: number
    /** 定位 nonce：变化即重触发定位（同一行再次点击也能重跳）。 */
    gotoNonce?: number
  }) => ReactNode
  /** 左栏目录树上方的额外内容（收藏栏 + 已发现配置面板）。 */
  sidebarExtra?: ReactNode
  /** 
   * 渲染配置版本抽屉（取代文件版本抽屉）。
   * filePath 为当前查看版本的文件；onRolledBack 在回滚后触发（供编辑器重载）。
   */
  renderVersionDrawer: (args: {
    instanceId: number
    filePath: string | null
    open: boolean
    onOpenChange: (open: boolean) => void
    onRolledBack: () => void
  }) => ReactNode
}

/** 
 * 共享资源管理器。
 *
 * 双栏：左懒加载目录树 + 右目录内容/编辑器。统管选中/多选/剪贴板/编辑态/历史抽屉。
 * 是073/074/075/082/083/084 复用的入口——对外仅依赖 `instanceId`，
 * 所有文件操作经 `@/api/files`（既有后端端点 + 批量 zip）。
 *
 * 传入 `config`时叠加配置语义：打开文件改用配置编辑器、左栏插收藏/发现、历史走配置版本抽屉；
 * 不传时行为与完全一致。
 */
export interface ExplorerContextInfo {
  dir: string
  file?: string
  dirty: boolean
}

interface ResourceExplorerProps {
  /** 实例 ID。 */
  instanceId: number
  /** 配置增强。省略即为纯文件资源管理器。 */
  config?: ConfigCapabilities
  /** 允许外部打开指定相对路径文件（收藏/发现面板点选）。 */
  openPathRef?: (open: (path: string) => void) => void
  /** 挂载时初始目录（相对工作目录，空=根）。 */
  initialDir?: string
  /** 挂载后打开的文件相对路径。 */
  initialFile?: string
  /** 目录/打开文件/脏态变化回传（多标签标题与草稿）。 */
  onContextChange?: (ctx: ExplorerContextInfo) => void
  /** 
   *：草稿登记 key 后缀（默认 resource-file）；多标签时用 resource-tab:${id}，
   * 避免同实例多 Explorer 互相覆盖草稿登记。
   */
  draftKey?: string
  /** 
   *：透传给工具栏左端插槽的宿主控件（如资源卡的「管理/文件/浏览」分段）。
   * 宿主借此把自己的分段切换并入工具栏这一条横栏，而不是在其上再叠一条。
   */
  toolbarLeading?: ReactNode
  /** 文件操作取数（外壳注入，包内不依赖应用侧 api）。 */
  fileApi: ExplorerFileApi
  /** 提示通道（形状同 sonner 的 toast）。 */
  toast: ExplorerToast & { dismiss: (id: string | number) => void }
  /** 草稿登记（外壳注入 console-draft-registry）。 */
  reportDraft: (instanceId: number, key: string, dirty: boolean) => void
  /** 版本缓存失效（外壳注入 queryClient.invalidateQueries(['fileVersions', …])）。 */
  invalidateVersions: (path: string) => void
  /** 解析后的主题（外壳从主题 store 读出注入），透传给内嵌编辑器。 */
  /** 
   * 版本抽屉的数据与动作（外壳注入；`filePath`/`open`/`onOpenChange`/`onRolledBack`
   * 由本组件自己的状态驱动，不在此列）。
   */
  renderVersionDrawer?: (args: {
    instanceId: number
    filePath: string | null
    open: boolean
    onOpenChange: (open: boolean) => void
    onRolledBack: () => void
  }) => ReactNode
  /** 回收站抽屉，由应用侧注入实例级数据与恢复/清理请求。 */
  renderTrashDrawer?: (args: { open: boolean; onOpenChange: (open: boolean) => void }) => ReactNode
  /** 独立回收站页面链接。提供后优先使用页面导航，避免把回收站塞进目录抽屉。 */
  trashHref?: string
  theme: 'light' | 'dark'
  /** 跨文件搜索（透传给内嵌 SearchPanel）。 */
  searchFiles: (
    instanceId: number,
    query: string,
    mode?: SearchMode,
    maxResults?: number,
    scope?: SearchScope,
  ) => Promise<SearchResult>
  /** 列举归档条目（透传给内嵌 ArchiveViewer）。 */
  listArchiveEntries: (instanceId: number, path: string) => Promise<ArchiveEntries>
  /** 读取归档内条目（透传给内嵌 ArchiveViewer）。 */
  readArchiveEntry: (instanceId: number, path: string, entry: string) => Promise<ArchiveEntryContent>
  /** 反编译 class/jar（透传给内嵌 ArchiveViewer 与 DecompileViewer）。 */
  decompile: (
    instanceId: number,
    path: string,
    entry?: string,
  ) => Promise<{ success: boolean; error?: string; source: string; truncated: boolean; decompiler?: string }>
}

/** 打开的编辑文件状态。 */
interface OpenFile {
  /** 相对工作目录的完整路径。 */
  path: string
  /** 文件名（决定语言高亮）。 */
  name: string
  /** 已保存的内容（用于脏标记比较）。 */
  saved: string
  /** 当前编辑内容。 */
  draft: string
  /** 
   * 搜索命中跳转的目标行（1 起）。每次跳转用单调递增的 nonce 拼进 key
   * 以重触发定位（即便同一行被再次点击）。0 表示不定位。
   */
  gotoLine?: number
  /** 定位 nonce：用于强制编辑器重定位（搭配 gotoLine）。 */
  gotoNonce?: number
  /**
   * 尾部窗口预览：true 表示 draft 只是文件末尾的一段，不是完整正文。
   *
   * 这种文件必须只读（尾部窗口写回去会丢掉前面的全部内容），且界面要说清
   * “仅显示尾部”。
   */
  tailOnly?: boolean
  /** 被预览文件的总字节数（tailOnly 时用于提示）。 */
  totalSize?: number
}

type BlockedPreviewReason = 'binary' | 'too-large'

interface BlockedPreview {
  path: string
  name: string
  size: number
  reason: BlockedPreviewReason
}

interface BatchFailure {
  path: string
  message: string
}

interface BatchOperationState {
  label: string
  total: number
  completed: number
  skipped: number
  failed: BatchFailure[]
  done: boolean
}

const TEXT_EDIT_LIMIT_BYTES = 1024 * 1024

const BINARY_PREVIEW_EXTENSIONS = new Set([
  '.bin',
  '.class',
  '.dat',
  '.db',
  '.dll',
  '.dylib',
  '.exe',
  '.gif',
  '.gz',
  '.ico',
  '.jpeg',
  '.jpg',
  '.mp3',
  '.mp4',
  '.ogg',
  '.pdf',
  '.png',
  '.rar',
  '.so',
  '.sqlite',
  '.webp',
  '.xz',
  '.7z',
])

function fileExt(name: string): string {
  const dot = name.lastIndexOf('.')
  return dot >= 0 ? name.slice(dot).toLowerCase() : ''
}

function blockedPreviewFor(
  file: FileInfo,
  path: string,
  canTailPreview: boolean,
): BlockedPreview | null {
  if (file.isDir) return null
  if (BINARY_PREVIEW_EXTENSIONS.has(fileExt(file.name))) {
    return { path, name: file.name, size: file.size, reason: 'binary' }
  }
  // 超大文本：能读尾部就走尾部窗口预览（日志持续追写，只读尾部才能稳定拿到最新行）；
  // 不能读尾部时保持旧的“仅可下载”降级，不得敲开 1MiB 以上文件全量读的坑。
  if (file.size > TEXT_EDIT_LIMIT_BYTES && !canTailPreview) {
    return { path, name: file.name, size: file.size, reason: 'too-large' }
  }
  return null
}

function errorMessage(err: unknown): string {
  const data = (err as { response?: { data?: { message?: string; error?: string } } })?.response?.data
  return data?.message || data?.error || (err instanceof Error ? err.message : '')
}

function BatchOperationNotice({
  state,
  onDismiss,
}: {
  state: BatchOperationState | null
  onDismiss: () => void
}) {
  const { t } = useTranslation()
  if (!state) return null
  const failed = state.failed.length
  return (
    <div
      role="status"
      className="border-b bg-muted/20 px-3 py-2 text-xs text-muted-foreground"
    >
      <div className="flex items-start justify-between gap-3">
        <div className="space-y-1">
          <div className="font-medium text-foreground">
            {t('files.batchProgress', { label: state.label, completed: state.completed, total: state.total })}
            {failed > 0 && <span className="ml-2 text-destructive">{t('files.batchFailed', { count: failed })}</span>}
            {state.skipped > 0 && <span className="ml-2">{t('files.batchSkipped', { count: state.skipped })}</span>}
          </div>
          {failed > 0 && (
            <ul className="space-y-0.5">
              {state.failed.map((item) => (
                <li key={item.path} className="font-mono text-[11px] text-destructive">
                  {item.path}: {item.message || t('common.error')}
                </li>
              ))}
            </ul>
          )}
        </div>
        {state.done && (
          <Button type="button" variant="link" size="xs" className="h-auto shrink-0 p-0" onClick={onDismiss}>
            {t('common.close')}
          </Button>
        )}
      </div>
    </div>
  )
}

const DEFAULT_FAVORITE_DIRS = ['config', 'plugins', 'logs']

export default function ResourceExplorer({
  instanceId,
  config,
  openPathRef,
  initialDir = '',
  initialFile,
  onContextChange,
  draftKey = 'resource-file',
  toolbarLeading,
  fileApi,
  toast,
  reportDraft,
  invalidateVersions,
  renderVersionDrawer,
  renderTrashDrawer,
  trashHref,
  searchFiles,
  listArchiveEntries,
  readArchiveEntry,
  decompile,
  theme,
}: ResourceExplorerProps) {
  const { t } = useTranslation()
  // 十个文件操作函数与提示通道从注入对象解构，调用点保持原名零改动。
  const {
    fetchFileList,
    readFileContent,
    readFileTail,
    writeFileContent,
    deleteFile,
    renameFile,
    uploadFile,
    downloadFile,
    downloadArchive,
    checkFileAccess,
    chmodFile,
  } = fileApi
  const configMode = config != null
  // 注入方给出的「能否走配置面」判定（缺省时向后兼容为「注入即配置」）。
  const configPathPredicate = config?.isConfigPath
  /** 该路径是否应使用配置语义（配置编辑器 + 配置版本抽屉）。 */
  const usesConfigSemantics = useCallback(
    (path: string): boolean => configMode && (configPathPredicate ? configPathPredicate(path) : true),
    [configMode, configPathPredicate],
  )

  // 当前目录（相对工作目录，空串=根）导航/排序/视图。
  const [nav, setNav] = useState(() => emptyNavHistory(initialDir))
  const currentDir = nav.current
  const [files, setFiles] = useState<FileInfo[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [fileSort, setFileSort] = useState<FileSortState>(() => loadSortState())
  const [viewMode, setViewMode] = useState<FileViewMode>(() => loadViewMode())
  const explorerRootRef = useRef<HTMLDivElement>(null)
  const [mobileSidebarOpen, setMobileSidebarOpen] = useState(false)
  const favoriteStorageKey = `jm-explorer-favorites:${instanceId}`
  const favoriteSeedKey = `jm-explorer-favorites-seeded:${instanceId}`
  const [favoriteDirs, setFavoriteDirs] = useState<string[]>(() => {
    if (typeof window === 'undefined') return DEFAULT_FAVORITE_DIRS
    try {
      const raw = window.localStorage.getItem(favoriteStorageKey)
      const parsed = raw ? JSON.parse(raw) : []
      const stored = Array.isArray(parsed)
        ? parsed.filter((path): path is string => typeof path === 'string' && path.length > 0)
        : []
      if (stored.length > 0 || window.localStorage.getItem(favoriteSeedKey) === '1') return stored
      window.localStorage.setItem(favoriteSeedKey, '1')
      return DEFAULT_FAVORITE_DIRS
    } catch {
      return DEFAULT_FAVORITE_DIRS
    }
  })

  useEffect(() => {
    try {
      window.localStorage.setItem(favoriteStorageKey, JSON.stringify(favoriteDirs))
      window.localStorage.setItem(favoriteSeedKey, '1')
    } catch {
      // 浏览器隐私模式禁用 storage 时仍保留内存收藏。
    }
  }, [favoriteDirs, favoriteSeedKey, favoriteStorageKey])

  const toggleFavoriteDir = useCallback((path: string) => {
    if (!path) return
    setFavoriteDirs((current) => current.includes(path) ? current.filter((item) => item !== path) : [...current, path])
  }, [])

  // 树刷新信号（增删改后递增以重置树缓存）。
  const [treeRefresh, setTreeRefresh] = useState(0)

  // 选中态 + 剪贴板（：真源为实例级总线，本地 state 仅为订阅镜像）。
  const [selection, setSelection] = useState<SelectionState>(emptySelection)
  const explorerSourceId = useRef(
    // eslint-disable-next-line react-hooks/purity -- 实例级总线 sourceId 仅挂载一次生成
    `re-${instanceId}-${Math.random().toString(36).slice(2, 9)}`,
  ).current
  const [clipboard, setClipboardLocal] = useState<Clipboard | null>(() =>
    toClipboard(getBusClipboard(instanceId)),
  )
  useEffect(() => {
    /* eslint-disable react-hooks/set-state-in-effect -- 订阅实例级剪贴板总线镜像，属外部系统同步 */
    setClipboardLocal(toClipboard(getBusClipboard(instanceId)))
    return subscribeBusClipboard(instanceId, (bus) => {
      setClipboardLocal(toClipboard(bus))
    })
    /* eslint-enable react-hooks/set-state-in-effect */
  }, [instanceId])
  const setClipboard = useCallback(
    (next: Clipboard | null) => {
      if (!next || next.entries.length === 0) {
        clearBusClipboard(instanceId, explorerSourceId)
        setClipboardLocal(null)
        return
      }
      const bus = setBusClipboard(instanceId, next.mode, next.entries, explorerSourceId)
      setClipboardLocal(toClipboard(bus))
    },
    [instanceId, explorerSourceId],
  )
  const [batchOperation, setBatchOperation] = useState<BatchOperationState | null>(null)

  // 编辑器打开的文件。
  const [openFile, setOpenFile] = useState<OpenFile | null>(null)
  /** 当前打开文件相对 Worker 是否可写（null=未知/探测中）。 */
  const [openFileWritable, setOpenFileWritable] = useState<boolean | null>(null)
  const [blockedPreview, setBlockedPreview] = useState<BlockedPreview | null>(null)
  // 始终持最新 openFile，供事件回调读「未保存」态而不必把 openFile 列入各 useCallback 依赖。
  const openFileRef = useRef<OpenFile | null>(null)
  useEffect(() => {
    openFileRef.current = openFile
  }, [openFile])
  // 配置模式下编辑器在子组件内自管 dirty，经此 ref 上报，供切换/关闭守卫一并判断（BUG-018 #36）。
  const configDirtyRef = useRef(false)
  const setConfigDirty = useCallback((d: boolean) => {
    configDirtyRef.current = d
    // 淘汰偏好：配置编辑器脏态同步登记到实例草稿注册表。
    reportDraft(instanceId, 'resource-config', d)
    // reportDraft 由外壳注入的模块级登记函数，引用恒定。
  }, [instanceId, reportDraft])
  const [discardAction, setDiscardAction] = useState<{ action: () => void } | null>(null)

  // 切换/关闭文件前若有未保存草稿则二次确认，避免静默丢失编辑（BUG-018）。
  const hasDiscardConflict = useCallback(
    (nextPath?: string): boolean => needsDiscardConfirm(openFileRef.current, configDirtyRef.current, nextPath),
    [],
  )
  const runOrAskDiscard = useCallback(
    (action: () => void, nextPath?: string) => {
      if (hasDiscardConflict(nextPath)) {
        setDiscardAction({ action })
        return
      }
      action()
    },
    [hasDiscardConflict],
  )

  // 搜索面板开关。打开时占据文件列表列。
  const [searchOpen, setSearchOpen] = useState(false)
  // 归档浏览（jar/zip）/ 反编译（class/jar）视图。与文本编辑器互斥占用右栏。
  const [archiveFor, setArchiveFor] = useState<{ path: string; name: string } | null>(null)
  const [decompileFor, setDecompileFor] = useState<{ path: string; name: string } | null>(null)

  // 对话框/抽屉状态。
  const [prompt, setPrompt] = useState<
    | { kind: 'newFile' | 'newFolder' | 'rename'; initial: string; oldName?: string }
    | null
  >(null)
  const [deleteTargets, setDeleteTargets] = useState<string[] | null>(null)
  const [versionFor, setVersionFor] = useState<string | null>(null)
  const [trashOpen, setTrashOpen] = useState(false)

  // 有序文件名（shift 范围选择 / 全选基于此；与列表展示排序一致）。
  const orderedNames = useMemo(() => sortFiles(files, fileSort).map((f) => f.name), [files, fileSort])
  const existingNames = useMemo(() => new Set(orderedNames), [orderedNames])

  /** 
   *：当前目录汇总（条目数 + 文件字节总计），供工具栏在面包屑旁显示。
   * 加载中/出错时为 undefined——此时 `files` 是空数组或上一目录的残留，报 0 会是编造的事实。
   * 字节只累计非目录条目：后端给目录的 size 无意义（不递归），加进去等于凭空放大总量。
   */
  const dirSummary = useMemo(() => {
    if (loading || error) return undefined
    return {
      itemCount: files.length,
      totalSize: files.reduce((sum, f) => (f.isDir ? sum : sum + f.size), 0),
    }
  }, [files, loading, error])

  /** 拉取某目录内容并复位选中/错误。 */
  const loadDir = useCallback(
    async (dir: string) => {
      setLoading(true)
      setError('')
      try {
        const data = await fetchFileList(instanceId, dir)
        setFiles(data)
        setSelection((s) => pruneSelection(s, data.map((f) => f.name)))
      } catch (err: unknown) {
        const axiosMsg = (err as { response?: { data?: { message?: string } } })?.response?.data
          ?.message
        setError(axiosMsg || (err instanceof Error ? err.message : t('files.loadFailed')))
        setFiles([])
      } finally {
        setLoading(false)
      }
    },
    [instanceId, t, fetchFileList],
  )

  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- 目录/刷新信号变化时手动拉取列表，属合法同步
    void loadDir(currentDir)
  }, [loadDir, currentDir, treeRefresh])

  /** 切换目录：推导航历史并清空选中。 */
  const navigate = useCallback((dir: string) => {
    setNav((s) => navPush(s, dir))
    setSelection(emptySelection())
  }, [])

  const goBack = useCallback(() => {
    setNav((s) => {
      if (!canNavBack(s)) return s
      return navBack(s)
    })
    setSelection(emptySelection())
  }, [])

  const goForward = useCallback(() => {
    setNav((s) => {
      if (!canNavForward(s)) return s
      return navForward(s)
    })
    setSelection(emptySelection())
  }, [])

  // 鼠标侧键后退/前进（button 3/4）
  useEffect(() => {
    const el = explorerRootRef.current
    if (!el) return
    const onUp = (e: MouseEvent) => {
      if (e.button === 3) {
        e.preventDefault()
        goBack()
      } else if (e.button === 4) {
        e.preventDefault()
        goForward()
      }
    }
    const onDown = (e: MouseEvent) => {
      if (e.button === 3 || e.button === 4) e.preventDefault()
    }
    el.addEventListener('mouseup', onUp)
    el.addEventListener('mousedown', onDown)
    return () => {
      el.removeEventListener('mouseup', onUp)
      el.removeEventListener('mousedown', onDown)
    }
  }, [goBack, goForward])

  // 有历史时拦截浏览器后退
  useEffect(() => {
    const onPop = () => {
      setNav((s) => {
        if (!canNavBack(s)) return s
        window.history.pushState({ jmExplorer: 1 }, '')
        return navBack(s)
      })
      setSelection(emptySelection())
    }
    window.history.pushState({ jmExplorer: 1 }, '')
    window.addEventListener('popstate', onPop)
    return () => window.removeEventListener('popstate', onPop)
  }, [])

  const changeViewMode = useCallback((mode: FileViewMode) => {
    setViewMode(mode)
    saveViewMode(mode)
  }, [])

  const changeSort = useCallback((s: FileSortState) => {
    setFileSort(s)
    saveSortState(s)
  }, [])


  /** 整目录刷新（增删改后调用）：刷新列表 + 重置树。 */
  const refreshAll = useCallback(() => {
    setTreeRefresh((n) => n + 1)
  }, [])

  // ---- 选择 ----
  const onRowClick = useCallback(
    (name: string, mods: ClickModifiers) => {
      setSelection((s) => clickSelect(s, name, orderedNames, mods))
    },
    [orderedNames],
  )
  const onSelectAll = useCallback(() => setSelection(selectAllKeys(orderedNames)), [orderedNames])
  const onClearSelection = useCallback(() => setSelection(emptySelection()), [])

  const selectedNames = useMemo(() => [...selection.selected], [selection])
  const selectedPaths = useMemo(
    () => selectedNames.map((n) => joinPath(currentDir, n)),
    [selectedNames, currentDir],
  )

  // ---- 打开（双击 / 收藏·发现面板点选）----
  // 配置模式下编辑器自行读取内容（走配置端点），故只记录打开路径，不预读。
  const refreshOpenWritable = useCallback(
    async (path: string) => {
      try {
        const a = await checkFileAccess(instanceId, path)
        setOpenFileWritable(a.writable)
      } catch {
        setOpenFileWritable(null)
      }
    },
    [instanceId, checkFileAccess],
  )

  const tryFixOpenFilePerm = useCallback(async () => {
    const f = openFileRef.current
    if (!f) return
    try {
      await chmodFile(instanceId, f.path)
      toast.success(t('files.tryFixPerm'))
      await refreshOpenWritable(f.path)
    } catch (err: unknown) {
      toast.error(errorMessage(err) || t('files.saveFailed'))
    }
    // chmodFile / toast 均由外壳注入的模块级对象，引用恒定。
  }, [instanceId, refreshOpenWritable, t, chmodFile, toast])

  /**
   * 读取非配置文件的内容快照；超过编辑器上限且有尾部读取能力时只读尾部窗口。
   *
   * size 未知（如从搜索命中直接打开）时不预判：先整读，超过上限再退尾部。
   */
  const loadFileSnapshot = useCallback(
    async (path: string, knownSize?: number): Promise<{ saved: string; tailOnly?: boolean; totalSize?: number }> => {
      const maybeTail =
        readFileTail != null && knownSize != null && knownSize > TEXT_EDIT_LIMIT_BYTES ? readFileTail : null
      if (maybeTail) {
        const tail = await maybeTail(instanceId, path)
        return { saved: tail.content, tailOnly: true, totalSize: tail.totalSize || knownSize }
      }
      const content = await readFileContent(instanceId, path)
      // 未预知大小但实际很大：撞到上限后回退到尾部窗口，而不是把上 MB 文本塞进编辑器。
      if (readFileTail && content.length > TEXT_EDIT_LIMIT_BYTES) {
        const tail = await readFileTail(instanceId, path)
        return { saved: tail.content, tailOnly: true, totalSize: tail.totalSize || content.length }
      }
      return { saved: content }
    },
    [instanceId, readFileContent, readFileTail],
  )

  const openByPathNow = useCallback(
    async (path: string, name: string, knownSize?: number) => {
      // 打开文本编辑器即关闭归档/反编译视图（右栏互斥）。
      setArchiveFor(null)
      setDecompileFor(null)
      setBlockedPreview(null)
      setOpenFileWritable(null)
      // 只有「走配置面的文件」才由配置编辑器自行读取；其余（日志/jar 等）走 files/read。
      if (usesConfigSemantics(path)) {
        setOpenFile({ path, name, saved: '', draft: '' })
        void refreshOpenWritable(path)
        return
      }
      try {
        const snap = await loadFileSnapshot(path, knownSize)
        setOpenFile({ path, name, saved: snap.saved, draft: snap.saved, tailOnly: snap.tailOnly, totalSize: snap.totalSize })
        void refreshOpenWritable(path)
      } catch {
        toast.error(t('files.loadFailed'))
      }
    },
    [usesConfigSemantics, loadFileSnapshot, refreshOpenWritable, t, toast],
  )
  const openByPath = useCallback(
    (path: string, name: string, knownSize?: number) => {
      runOrAskDiscard(() => { void openByPathNow(path, name, knownSize) }, path)
    },
    [openByPathNow, runOrAskDiscard],
  )

  const openEntry = useCallback(
    async (file: FileInfo) => {
      if (file.isDir) {
        navigate(joinPath(currentDir, file.name))
        return
      }
      const path = joinPath(currentDir, file.name)
      // 非配置文件（含配置模式下打开的日志/jar）仍走二进制/超大文件的预览拦截。
      const blocked = usesConfigSemantics(path)
        ? null
        : blockedPreviewFor(file, path, readFileTail != null)
      if (blocked) {
        runOrAskDiscard(() => {
          setOpenFile(null)
          setArchiveFor(null)
          setDecompileFor(null)
          setBlockedPreview(blocked)
        }, path)
        return
      }
      openByPath(path, file.name, file.size)
    },
    [usesConfigSemantics, currentDir, navigate, openByPath, runOrAskDiscard, readFileTail],
  )

  // 搜索命中点击：打开文件并定位到行。filename 模式 line=0 即仅打开不定位。
  // 配置模式下编辑器自行读取内容，gotoLine/gotoNonce 经 renderEditor 透传给配置编辑器定位。
  const openSearchHitNow = useCallback(
    async (path: string, line: number) => {
      const name = path.split('/').pop() || path
      setBlockedPreview(null)
      // 只对可走配置面的文件由配置编辑器自读；其余走 files/read（与双击打开一致）。
      if (usesConfigSemantics(path)) {
        setOpenFile({
          path,
          name,
          saved: '',
          draft: '',
          gotoLine: line > 0 ? line : undefined,
          gotoNonce: Date.now(),
        })
        return
      }
      try {
        const snap = await loadFileSnapshot(path)
        setOpenFile({
          path,
          name,
          saved: snap.saved,
          draft: snap.saved,
          gotoLine: line > 0 ? line : undefined,
          gotoNonce: Date.now(),
          tailOnly: snap.tailOnly,
          totalSize: snap.totalSize,
        })
      } catch {
        toast.error(t('files.loadFailed'))
      }
    },
    [usesConfigSemantics, loadFileSnapshot, t, toast],
  )
  const openSearchHit = useCallback(
    (path: string, line: number) => {
      runOrAskDiscard(() => { void openSearchHitNow(path, line) }, path)
    },
    [openSearchHitNow, runOrAskDiscard],
  )

  // 暴露「按路径打开」给外部（收藏/发现面板）。
  useEffect(() => {
    if (!openPathRef) return
    openPathRef((path: string) => {
      const name = path.split('/').pop() || path
      void openByPath(path, name)
    })
  }, [openPathRef, openByPath])

  // 深链/新标签 initialFile 仅挂载时打开一次。
  const initialFileOpened = useRef(false)
  useEffect(() => {
    if (initialFileOpened.current || !initialFile) return
    initialFileOpened.current = true
    const name = initialFile.split('/').pop() || initialFile
    void openByPathNow(initialFile, name)
  }, [initialFile, openByPathNow])

  // 上下文回传（标签标题 / 脏态）；回调用 ref，避免父组件未 memo 时空转。
  const onContextChangeRef = useRef(onContextChange)
  // 渲染期写入 ref.current 是 React 官方「最新回调」模式；不读 current 参与 JSX。
  // eslint-disable-next-line react-hooks/refs -- 仅同步最新回调指针，不读 ref 做渲染决策
  onContextChangeRef.current = onContextChange
  useEffect(() => {
    onContextChangeRef.current?.({
      dir: currentDir,
      file: openFile?.path,
      dirty: openFile !== null && openFile.draft !== openFile.saved,
    })
  }, [currentDir, openFile])

  // ---- 归档浏览 / 反编译----
  // 三类右栏内容（文本编辑器 / 归档浏览 / 反编译）互斥：打开一个即关闭其余。
  const openArchive = useCallback((file: FileInfo) => {
    const path = joinPath(currentDir, file.name)
    runOrAskDiscard(() => {
      setOpenFile(null)
      setBlockedPreview(null)
      setDecompileFor(null)
      setArchiveFor({ path, name: file.name })
    })
  }, [currentDir, runOrAskDiscard])

  const openDecompile = useCallback((file: FileInfo) => {
    const path = joinPath(currentDir, file.name)
    runOrAskDiscard(() => {
      setOpenFile(null)
      setBlockedPreview(null)
      setArchiveFor(null)
      setDecompileFor({ path, name: file.name })
    })
  }, [currentDir, runOrAskDiscard])

  // ---- 保存（Ctrl+S）----
  // saving 守卫防 Ctrl+S 连击重复提交；toast.loading→success/error 给即时反馈。
  const [saving, setSaving] = useState(false)
  const saveOpenFile = useCallback(async () => {
    if (!openFile || saving) return
    // 尾部窗口只是文件末尾一段：写回去会丢掉前面的全部内容，故一律拒绝保存。
    if (openFile.tailOnly) {
      toast.error(t('files.tailPreviewReadOnly'))
      return
    }
    setSaving(true)
    const toastId = toast.loading(t('files.saving'))
    try {
      await writeFileContent(instanceId, openFile.path, openFile.draft)
      setOpenFile((f) => (f ? { ...f, saved: f.draft } : f))
      // 保存改前生成快照，失效该文件版本缓存。
      invalidateVersions(openFile.path)
      toast.success(t('files.saved'), { id: toastId })
    } catch {
      toast.error(t('files.saveFailed'), { id: toastId })
    } finally {
      setSaving(false)
    }
  }, [openFile, saving, instanceId, t, invalidateVersions, toast, writeFileContent])

  // ---- 新建 / 重命名（PromptDialog）----
  const validateName = useCallback(
    (value: string): string => {
      const name = value.trim()
      if (!isValidName(name)) return t('files.nameInvalid')
      // 重命名到自身允许；其余同名冲突拒绝。
      if (prompt?.kind === 'rename' && name === prompt.oldName) return ''
      if (existingNames.has(name)) return t('files.nameExists')
      return ''
    },
    [existingNames, prompt, t],
  )

  const submitPrompt = useCallback(
    async (value: string) => {
      if (!prompt) return
      const name = value.trim()
      const kind = prompt.kind
      setPrompt(null)
      // toast.loading→success/error：新建/重命名点击后即时反馈。
      const toastId = toast.loading(kind === 'rename' ? t('files.renaming') : t('files.creating'))
      try {
        if (kind === 'newFile') {
          // 后端无独立 create 端点：写空内容即创建文件。
          await writeFileContent(instanceId, joinPath(currentDir, name), '')
          toast.success(t('files.createSuccess'), { id: toastId })
        } else if (kind === 'newFolder') {
          // 通过在新目录下写占位文件创建目录（后端按路径自动建父目录）。
          await writeFileContent(instanceId, joinPath(joinPath(currentDir, name), '.gitkeep'), '')
          toast.success(t('files.createSuccess'), { id: toastId })
        } else if (kind === 'rename' && prompt.oldName) {
          if (name !== prompt.oldName) {
            await renameFile(
              instanceId,
              joinPath(currentDir, prompt.oldName),
              joinPath(currentDir, name),
            )
            toast.success(t('files.renamed'), { id: toastId })
          } else {
            toast.dismiss(toastId)
          }
        }
        refreshAll()
      } catch {
        toast.error(kind === 'rename' ? t('files.renameFailed') : t('files.createFailed'), { id: toastId })
      }
    },
    [prompt, instanceId, currentDir, refreshAll, t, renameFile, toast, writeFileContent],
  )

  // ---- 删除（DangerConfirm 二次确认）----
  const confirmDelete = useCallback(async () => {
    if (!deleteTargets) return
    const paths = deleteTargets
    setDeleteTargets(null)
    // 批量删除可能几秒（多文件），toast.loading 给即时反馈。
    const toastId = toast.loading(t('files.deleting'))
    try {
      await Promise.all(paths.map((p) => deleteFile(instanceId, p)))
      // 若删除的是当前打开的文件/归档/反编译目标，关闭对应右栏（避免展示已删条目）。
      if (openFile && paths.includes(openFile.path)) setOpenFile(null)
      if (blockedPreview && paths.includes(blockedPreview.path)) setBlockedPreview(null)
      if (archiveFor && paths.includes(archiveFor.path)) setArchiveFor(null)
      if (decompileFor && paths.includes(decompileFor.path)) setDecompileFor(null)
      toast.success(t('files.deleted'), { id: toastId })
      refreshAll()
    } catch {
      toast.error(t('files.deleteFailed'), { id: toastId })
    }
  }, [deleteTargets, instanceId, openFile, blockedPreview, archiveFor, decompileFor, refreshAll, t, deleteFile, toast])

  // ---- 上传（拖拽 / 按钮，批量逐文件）----
  // 逐文件上传，toast 实时显示当前文件名 + 百分比；批量时带 i/N 计数。
  const handleUpload = useCallback(
    async (fileList: FileList) => {
      const arr = [...fileList]
      const toastId = toast.loading(t('files.uploading'))
      try {
        for (let i = 0; i < arr.length; i++) {
          const f = arr[i]!
          const dest = joinPath(currentDir, f.name)
          const prefix = arr.length > 1 ? `${i + 1}/${arr.length} · ` : ''
          await uploadFile(instanceId, dest, f, (percent) => {
            toast.loading(
              percent < 0 ? `${prefix}${f.name}` : `${prefix}${f.name} ${percent}%`,
              { id: toastId },
            )
          })
          // 覆盖已存在文件会改前快照。
          invalidateVersions(dest)
        }
        toast.success(t('files.uploaded'), { id: toastId })
        refreshAll()
      } catch {
        toast.error(t('files.uploadFailed'), { id: toastId })
      }
    },
    [currentDir, instanceId, refreshAll, t, invalidateVersions, toast, uploadFile],
  )

  // ---- 下载（单文件流式 / 多选 zip）----
  // 下载点击后即时反馈：流式取字节到浏览器期间显「下载中…」，落盘成功即消。
  const downloadSingle = useCallback(
    (file: FileInfo) => {
      const toastId = toast.loading(t('files.downloading'))
      void downloadFile(instanceId, joinPath(currentDir, file.name))
        .then(() => toast.success(t('files.downloaded'), { id: toastId }))
        .catch(() => toast.error(t('files.downloadFailed'), { id: toastId }))
    },
    [instanceId, currentDir, t, downloadFile, toast],
  )
  const downloadSelected = useCallback(() => {
    if (selectedPaths.length === 0) return
    // 单个非目录选中走单文件流式；否则批量 zip。
    const single = selectedPaths.length === 1 && files.find((f) => f.name === selectedNames[0])
    if (single && !single.isDir) {
      downloadSingle(single)
      return
    }
    void downloadArchive(instanceId, selectedPaths, 'files.zip').catch(() =>
      toast.error(t('files.downloadFailed')),
    )
  }, [selectedPaths, selectedNames, files, instanceId, downloadSingle, t, downloadArchive, toast])

  // ---- 剪切 / 复制 / 粘贴 / 拖拽移动 ----
  const entriesFor = useCallback(
    (names: string[]): ClipboardEntry[] =>
      names.map((n) => ({
        path: joinPath(currentDir, n),
        isDir: files.find((f) => f.name === n)?.isDir ?? false,
      })),
    [currentDir, files],
  )

  const cutSelection = useCallback(
    (names: string[]) => setClipboard(cutEntries(entriesFor(names))),
    [entriesFor, setClipboard],
  )
  const copySelection = useCallback(
    (names: string[]) => setClipboard(copyEntries(entriesFor(names))),
    [entriesFor, setClipboard],
  )

  const runFileOps = useCallback(
    async (
      label: string,
      ops: PasteOp[],
      skipped: number,
      action: (op: PasteOp) => Promise<void>,
    ): Promise<BatchFailure[]> => {
      const failures: BatchFailure[] = []
      setBatchOperation({ label, total: ops.length, completed: 0, skipped, failed: [], done: false })
      for (const op of ops) {
        try {
          await action(op)
        } catch (err) {
          failures.push({ path: op.from, message: errorMessage(err) })
        } finally {
          setBatchOperation((prev) => (
            prev
              ? { ...prev, completed: Math.min(prev.completed + 1, prev.total), failed: [...failures] }
              : prev
          ))
        }
      }
      setBatchOperation((prev) => (prev ? { ...prev, completed: ops.length, failed: [...failures], done: true } : prev))
      return failures
    },
    [],
  )

  /** 在目标目录粘贴剪贴板内容（move=rename；copy=read+write，仅文件）。 */
  const pasteInto = useCallback(
    async (targetDir: string) => {
      if (!clipboard) return
      // 目标目录已有名字集合：目标==当前目录用现成列表，否则现拉一次。
      let names: Set<string>
      if (targetDir === currentDir) {
        names = existingNames
      } else {
        try {
          const entries = await fetchFileList(instanceId, targetDir)
          names = new Set(entries.map((e) => e.name))
        } catch {
          names = new Set()
        }
      }
      const plan = planPaste(clipboard, targetDir, names)
      if (plan.ops.length === 0) {
        toast.error(t('files.pasteNothing'))
        return
      }
      const failures = await runFileOps(t('files.paste'), plan.ops, plan.skipped.length, async (op) => {
        if (op.kind === 'move') {
          await renameFile(instanceId, op.from, op.to)
          return
        }
        // 复制：读源写目标（仅文件，目录已在 planPaste 中剔除）。
        const content = await readFileContent(instanceId, op.from)
        await writeFileContent(instanceId, op.to, content)
      })
      if (clipboard.mode === 'cut') {
        const failedPaths = new Set(failures.map((failure) => failure.path))
        // 完整成功则清空总线，避免幽灵剪切
        setClipboard(
          failures.length > 0
            ? cutEntries(clipboard.entries.filter((entry) => failedPaths.has(entry.path)))
            : null,
        )
      }
      if (failures.length === 0) toast.success(t('files.pasteSuccess'))
      else if (failures.length < plan.ops.length) toast.warning(t('files.pastePartialFailed'))
      else toast.error(t('files.pasteFailed'))
      refreshAll()
    },
    [clipboard, currentDir, existingNames, instanceId, refreshAll, runFileOps, setClipboard, t, fetchFileList, readFileContent, renameFile, toast, writeFileContent],
  )

  // 拖拽源：记录被拖动的文件名集合（拖单个未选中项时仅拖该项）。
  // 同时写入 dataTransfer MIME + 总线 drag payload，供跨 Explorer 放置。
  const [dragName, setDragName] = useState<string | null>(null)
  const onDragStartItem = useCallback(
    (name: string, dt: DataTransfer) => {
      // 拖动已选中项时移动整个选区；否则仅移动该项。
      setDragName(name)
      let names: string[]
      if (!selection.selected.has(name)) {
        setSelection(clickSelect(emptySelection(), name, orderedNames))
        names = [name]
      } else {
        names = [...selection.selected]
      }
      writeDragToDataTransfer(dt, instanceId, entriesFor(names))
    },
    [selection, orderedNames, instanceId, entriesFor],
  )
  const runMoveEntries = useCallback(
    (entries: ClipboardEntry[], targetDir: string) => {
      const clip = cutEntries(entries)
      void (async () => {
        let existing: Set<string>
        try {
          const list = await fetchFileList(instanceId, targetDir)
          existing = new Set(list.map((e) => e.name))
        } catch {
          existing = new Set()
        }
        const plan = planPaste(clip, targetDir, existing)
        if (plan.ops.length === 0) {
          toast.error(t('files.pasteNothing'))
          return
        }
        const failures = await runFileOps(t('files.move'), plan.ops, plan.skipped.length, (op) =>
          renameFile(instanceId, op.from, op.to),
        )
        if (failures.length === 0) toast.success(t('files.moveSuccess'))
        else if (failures.length < plan.ops.length) toast.warning(t('files.movePartialFailed'))
        else toast.error(t('files.moveFailed'))
        setDragPayload(null)
        refreshAll()
      })()
    },
    [instanceId, refreshAll, runFileOps, t, fetchFileList, renameFile, toast],
  )
  const onDropMove = useCallback(
    (targetDir: string, dt?: DataTransfer) => {
      // 优先跨窗 MIME / 总线 payload，其次本组件 dragName
      const remote = readDragFromDataTransfer(dt ?? null, instanceId)
      if (remote && remote.length > 0) {
        setDragName(null)
        runMoveEntries(remote, targetDir)
        return
      }
      if (dragName === null) return
      const names = selection.selected.has(dragName) ? [...selection.selected] : [dragName]
      setDragName(null)
      runMoveEntries(entriesFor(names), targetDir)
    },
    [dragName, selection, entriesFor, instanceId, runMoveEntries],
  )
  /** 列表区放置：资源条目 → 移入 currentDir */
  const onDropEntriesToCurrent = useCallback(
    (dt: DataTransfer) => {
      const remote = readDragFromDataTransfer(dt, instanceId)
      if (!remote || remote.length === 0) return
      runMoveEntries(remote, currentDir)
    },
    [instanceId, currentDir, runMoveEntries],
  )

  const dirty = openFile !== null && openFile.draft !== openFile.saved

  // 淘汰偏好：文本编辑器脏态登记到实例草稿注册表——热缓存宿主据此优先淘汰
  // 无草稿实例、被迫淘汰带草稿者时 toast 警示。故意无 effect 清理：Activity 隐藏会卸
  // effects 但草稿 DOM 状态仍在；真卸载由宿主 clearInstanceDrafts 统一清签。
  // 多标签用 draftKey 区分，避免互相覆盖。
  useEffect(() => {
    reportDraft(instanceId, draftKey, dirty)
  }, [dirty, instanceId, draftKey, reportDraft])

  const renderSidebar = (closeAfterNavigate: boolean) => (
    <>
      {config?.sidebarExtra}
      <div className="min-h-0 flex-1 overflow-auto overscroll-contain p-1">
        <FileTree
          instanceId={instanceId}
          currentDir={currentDir}
          onSelectDir={(dir) => {
            navigate(dir)
            if (closeAfterNavigate) setMobileSidebarOpen(false)
          }}
          onDropMove={onDropMove}
          refreshKey={treeRefresh}
          fetchEntries={fetchFileList}
          favorites={favoriteDirs}
          onToggleFavorite={toggleFavoriteDir}
        />
      </div>
    </>
  )

  return (
    <div
      ref={explorerRootRef}
      className="flex h-full min-h-0 w-full min-w-0 overflow-hidden rounded-lg border"
      data-testid="resource-explorer"
    >
      {/* 桌面端保留双栏；手机端目录树与收藏/发现收进左侧抽屉。 */}
      <div className="hidden h-full min-h-0 w-64 shrink-0 flex-col overflow-hidden border-r bg-muted/20 xl:w-72 lg:flex">
        {renderSidebar(false)}
      </div>
      <Sheet open={mobileSidebarOpen} onOpenChange={setMobileSidebarOpen}>
        <SheetContent
          side="left"
          className="isolate flex w-[min(88vw,20rem)] flex-col gap-0 border-r bg-background p-0 shadow-2xl sm:max-w-sm lg:hidden"
          data-testid="resource-mobile-sidebar"
        >
          <SheetHeader className="border-b px-4 py-3 text-left">
            <SheetTitle className="text-base">{t('files.treeLabel')}</SheetTitle>
            <SheetDescription className="sr-only">{t('files.treeLabel')}</SheetDescription>
          </SheetHeader>
          <div className="flex min-h-0 flex-1 flex-col overflow-hidden bg-muted/20">
            {renderSidebar(true)}
          </div>
        </SheetContent>
      </Sheet>

      {/* 右：工具栏 + 内容/编辑器 */}
      <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
        <Toolbar
          currentDir={currentDir}
          selectedCount={selection.selected.size}
          canPaste={clipboard !== null && clipboard.entries.length > 0}
          canBack={canNavBack(nav)}
          canForward={canNavForward(nav)}
          onBack={goBack}
          onForward={goForward}
          onNavigate={navigate}
          onNewFile={() => setPrompt({ kind: 'newFile', initial: '' })}
          onNewFolder={() => setPrompt({ kind: 'newFolder', initial: '' })}
          onUpload={handleUpload}
          onDownloadSelected={downloadSelected}
          onDeleteSelected={() => setDeleteTargets(selectedPaths)}
          onPaste={() => void pasteInto(currentDir)}
          onSelectAll={onSelectAll}
          onClearSelection={onClearSelection}
          onToggleSearch={() => setSearchOpen((v) => !v)}
          searchActive={searchOpen}
          viewMode={viewMode}
          onViewModeChange={changeViewMode}
          leading={toolbarLeading}
          onOpenSidebar={() => setMobileSidebarOpen(true)}
          onOpenTrash={renderTrashDrawer ? () => setTrashOpen(true) : undefined}
          trashHref={trashHref}
          itemCount={dirSummary?.itemCount}
          totalSize={dirSummary?.totalSize}
        />

        <BatchOperationNotice state={batchOperation} onDismiss={() => setBatchOperation(null)} />

        <div className="flex min-h-0 flex-1 overflow-hidden">
          {/* 目录内容列表 / 搜索面板。打开归档/反编译查看器时**整列收起**——目录树仍在左栏可导航，
              查看器（ArchiveViewer flex-1 / DecompileViewer flex-1）占满右栏，避免树｜列表｜查看器三栏挤。
              打开文本编辑器时与编辑器并排 w-1/2（编辑场景需对照文件列表，保留）。 */}
          {!archiveFor && !decompileFor && (
            <div
              className={
                openFile || blockedPreview
                  ? 'hidden min-h-0 w-full flex-col overflow-hidden border-r lg:flex lg:w-1/2'
                  : 'flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden'
              }
            >
              {searchOpen ? (
                <SearchPanel
                  instanceId={instanceId}
                  onOpenHit={(path, line) => void openSearchHit(path, line)}
                  onClose={() => setSearchOpen(false)}
                  search={searchFiles}
                />
              ) : (
                <FileList
                  files={files}
                  loading={loading}
                  error={error}
                  selection={selection}
                  onRowClick={onRowClick}
                  onOpen={openEntry}
                  onDragStartItem={onDragStartItem}
                  onDropUpload={handleUpload}
                  onDropEntries={onDropEntriesToCurrent}
                  onRename={(name) => setPrompt({ kind: 'rename', initial: name, oldName: name })}
                  onDelete={(name) => setDeleteTargets([joinPath(currentDir, name)])}
                  onDownload={downloadSingle}
                  onCut={() => cutSelection(selectedNames.length ? selectedNames : [])}
                  onCopy={() => copySelection(selectedNames.length ? selectedNames : [])}
                  onOpenArchive={openArchive}
                  onDecompile={openDecompile}
                  sort={fileSort}
                  onSortChange={changeSort}
                  viewMode={viewMode}
                />
              )}
            </div>
          )}

          {/* 编辑器：可走配置面的文件用注入的配置编辑器，其余（日志/jar 等）用默认 CodeEditor */}
          {openFile &&
            (config != null && usesConfigSemantics(openFile.path) ? (
              <div className="flex min-h-0 min-w-0 flex-1 flex-col lg:w-1/2 lg:flex-none">
                <div className="flex shrink-0 items-center border-b bg-muted/30 px-2 py-1 lg:hidden">
                  <Button
                    size="sm"
                    variant="ghost"
                    className="h-7 gap-1 px-1.5 text-xs"
                    aria-label={t('files.navBack')}
                    onClick={() => runOrAskDiscard(() => setOpenFile(null))}
                  >
                    <ArrowLeft className="size-3.5" /> {t('files.navBack')}
                  </Button>
                </div>
                <div className="min-h-0 flex-1">
                  {/* eslint-disable-next-line react-hooks/refs -- runOrAskDiscard/setConfigDirty 仅在回调内访问 ref，renderEditor 渲染期不读 ref 值 */}
                  {config.renderEditor({
                  instanceId,
                  path: openFile.path,
                  name: openFile.name,
                  onClose: () => runOrAskDiscard(() => setOpenFile(null)),
                  onAfterSave: refreshAll,
                  onOpenVersions: () => setVersionFor(openFile.path),
                  onDirtyChange: setConfigDirty,
                  gotoLine: openFile.gotoLine,
                    gotoNonce: openFile.gotoNonce,
                  })}
                </div>
              </div>
            ) : (
              <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden lg:w-1/2 lg:flex-none">
                <div className="flex shrink-0 items-center justify-between border-b bg-muted/30 px-2 py-1 text-sm">
                  <span className="truncate font-medium">
                    {openFile.name}
                    {dirty && <span className="ml-1 text-amber-500">•</span>}
                    {openFileWritable === false && (
                      <span className="ml-2 text-xs text-muted-foreground">({t('files.readOnly')})</span>
                    )}
                    {openFileWritable === true && !openFile.tailOnly && (
                      <span className="ml-2 text-xs text-muted-foreground">({t('files.writable')})</span>
                    )}
                    {openFile.tailOnly && (
                      <span
                        className="ml-2 text-xs text-amber-600 dark:text-amber-400"
                        data-testid="open-file-tail-notice"
                        title={t('files.tailPreviewNotice', {
                          size: formatFileSize(openFile.totalSize ?? 0),
                        })}
                      >
                        {t('files.tailPreviewNotice', { size: formatFileSize(openFile.totalSize ?? 0) })}
                      </span>
                    )}
                  </span>
                  <div className="flex min-w-0 items-center gap-1">
                    <Button
                      size="sm"
                      variant="ghost"
                      className="h-7 gap-1 px-1.5 text-xs lg:hidden"
                      aria-label={t('files.navBack')}
                      onClick={() => runOrAskDiscard(() => setOpenFile(null))}
                    >
                      <ArrowLeft className="size-3.5" /> {t('files.navBack')}
                    </Button>
                    <EditorShortcutsHelp />
                    {openFileWritable === false && (
                      <Button
                        size="sm"
                        variant="outline"
                        className="h-7 gap-1 px-2 text-xs"
                        onClick={() => void tryFixOpenFilePerm()}
                      >
                        {t('files.tryFixPerm')}
                      </Button>
                    )}
                    <Button
                      size="sm"
                      variant="ghost"
                      className="h-7 gap-1 px-2 text-xs"
                      onClick={() => setVersionFor(openFile.path)}
                    >
                      <History className="size-3.5" /> {t('fileVersions.title')}
                    </Button>
                    <Button
                      size="sm"
                      variant="outline"
                      className="h-7 gap-1 px-2 text-xs"
                      disabled={!dirty || saving || openFileWritable === false || openFile.tailOnly === true}
                      title={openFile.tailOnly ? t('files.tailPreviewReadOnly') : undefined}
                      onClick={() => void saveOpenFile()}
                    >
                      {saving ? <Loader2 className="size-3.5 animate-spin" /> : <Save className="size-3.5" />}{' '}
                      {t('files.save')}
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      className="h-7 px-1.5"
                      title={t('common.close')}
                      onClick={() => runOrAskDiscard(() => setOpenFile(null))}
                    >
                      <X className="size-3.5" />
                    </Button>
                  </div>
                </div>
                <div className="min-h-0 flex-1">
                  <CodeEditor
                    value={openFile.draft}
                    filename={openFile.name}
                    readOnly={openFile.tailOnly === true}
                    gotoLine={openFile.gotoLine}
                    gotoNonce={openFile.gotoNonce}
                    onChange={(v) => setOpenFile((f) => (f ? { ...f, draft: v } : f))}
                    onSave={() => void saveOpenFile()}
                    theme={theme}
                  />
                </div>
              </div>
            ))}

          {blockedPreview && (
            <div className="flex min-h-0 min-w-0 flex-1 flex-col lg:w-1/2 lg:flex-none">
              <div className="flex items-center justify-between border-b bg-muted/30 px-2 py-1 text-sm">
                <span className="min-w-0 truncate font-medium">{blockedPreview.name}</span>
                <div className="flex shrink-0 items-center gap-1">
                  <Button
                    size="sm"
                    variant="ghost"
                    className="h-7 gap-1 px-1.5 text-xs lg:hidden"
                    aria-label={t('files.navBack')}
                    onClick={() => setBlockedPreview(null)}
                  >
                    <ArrowLeft className="size-3.5" /> {t('files.navBack')}
                  </Button>
                  <Button
                    size="sm"
                    variant="ghost"
                    className="h-7 px-1.5"
                    title={t('common.close')}
                    onClick={() => setBlockedPreview(null)}
                  >
                    <X className="size-3.5" />
                  </Button>
                </div>
              </div>
              <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-3 p-6 text-center">
                <FileQuestion className="size-8 text-muted-foreground" />
                <p className="max-w-sm text-sm text-muted-foreground">
                  {blockedPreview.reason === 'binary'
                    ? t('fileBrowser.binaryNotice')
                    : t('fileBrowser.tooLargeNotice', { size: formatFileSize(blockedPreview.size) })}
                </p>
                <p className="font-mono text-xs text-muted-foreground">{blockedPreview.path}</p>
                <Button
                  size="sm"
                  variant="outline"
                  className="gap-1"
                  onClick={() => {
                    void downloadFile(instanceId, blockedPreview.path).catch(() =>
                      toast.error(t('files.downloadFailed')),
                    )
                  }}
                >
                  <Download className="size-3.5" /> {t('files.download')}
                </Button>
              </div>
            </div>
          )}

          {/* 归档浏览（jar/zip）：内部条目树 + 只读查看/反编译。 */}
          {archiveFor && (
            <ArchiveViewer
              instanceId={instanceId}
              path={archiveFor.path}
              name={archiveFor.name}
              onClose={() => setArchiveFor(null)}
              listEntries={listArchiveEntries}
              readEntry={readArchiveEntry}
              decompile={decompile}
              theme={theme}
            />
          )}

          {/* 反编译（工作目录内 .class/.jar）：只读 Java 源码。 */}
          {decompileFor && (
            <DecompileViewer
              instanceId={instanceId}
              path={decompileFor.path}
              name={decompileFor.name}
              onClose={() => setDecompileFor(null)}
              decompile={decompile}
              theme={theme}
            />
          )}
        </div>
      </div>

      {/* 新建 / 重命名输入框 */}
      <PromptDialog
        open={prompt !== null}
        title={
          prompt?.kind === 'rename'
            ? t('files.renameTitle')
            : prompt?.kind === 'newFolder'
              ? t('files.newFolder')
              : t('files.newFile')
        }
        initialValue={prompt?.initial ?? ''}
        validate={validateName}
        onSubmit={(v) => void submitPrompt(v)}
        onCancel={() => setPrompt(null)}
      />

      {/* 删除二次确认。多选时提示数量。 */}
      <DangerConfirm
        open={deleteTargets !== null}
        title={t('files.delete')}
        description={
          deleteTargets && deleteTargets.length > 1
            ? t('files.deleteConfirmMany', { count: deleteTargets.length })
            : t('files.deleteConfirm', { name: deleteTargets ? baseName(deleteTargets[0] ?? '') : '' })
        }
        confirmLabel={t('files.delete')}
        scope="group"
        onConfirm={() => void confirmDelete()}
        onCancel={() => setDeleteTargets(null)}
      />

      <Dialog open={discardAction !== null} onOpenChange={(open) => { if (!open) setDiscardAction(null) }}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t('files.unsavedTitle')}</DialogTitle>
            <DialogDescription>{t('files.unsavedConfirm')}</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setDiscardAction(null)}>
              {t('common.cancel')}
            </Button>
            <Button
              variant="destructive"
              onClick={() => {
                const action = discardAction?.action
                setDiscardAction(null)
                action?.()
              }}
            >
              {t('common.confirm')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* 历史版本抽屉：可走配置面的文件用配置版本抽屉，其余（日志/jar 等）用文件版本抽屉。
          判定取「正在看版本的那个路径」，没有则回退当前打开文件——不能只看 config 是否注入。 */}
      {config != null && usesConfigSemantics(versionFor ?? openFile?.path ?? '') ? (
        config.renderVersionDrawer({
          instanceId,
          filePath: versionFor,
          open: versionFor !== null,
          onOpenChange: (o: boolean) => {
            if (!o) setVersionFor(null)
          },
          onRolledBack: () => {
            // 回滚改变文件内容：配置版本抽屉已失效配置读取缓存，配置编辑器经 React Query 自动重载。
          },
        })
      ) : (
        renderVersionDrawer?.({
          instanceId,
          filePath: versionFor,
          open: versionFor !== null,
          onOpenChange: (o) => {
            if (!o) setVersionFor(null)
          },
          onRolledBack: () => {
            // 回滚改变文件内容：若正编辑同一文件，重新载入。
            if (openFile && versionFor === openFile.path) {
              void readFileContent(instanceId, openFile.path).then((content) =>
                setOpenFile((f) => (f ? { ...f, saved: content, draft: content } : f)),
              )
            }
          },
        })
)}
      {renderTrashDrawer?.({ open: trashOpen, onOpenChange: setTrashOpen })}
</div>
)
}
