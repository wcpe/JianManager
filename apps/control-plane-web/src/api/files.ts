import { useQuery } from '@tanstack/react-query'
import api from '@/api/client'

/** 文件/目录信息（与后端 service.FileInfo 对应权限元数据加性）。 */
// 条目类型已回迁应用侧（迁包已撤销）；此处转出，调用点零改动。
import type { FileInfo } from '@/lib/file-browser/file-entry'
export type { FileInfo } from '@/lib/file-browser/file-entry'

/** 写前/浏览前权限探测结果。 */
export interface PathAccess {
  exists: boolean
  isDir: boolean
  readable: boolean
  writable: boolean
  modeOctal?: string
  modeString?: string
  owner?: string
  group?: string
  reason?: string
}

export interface FileTrashEntry {
  id: number
  instanceId: number
  originalPath: string
  name: string
  isDir: boolean
  size: number
  authorId: number
  deletedAt: string
}

export async function listFileTrash(instanceId: number): Promise<FileTrashEntry[]> {
  const { data } = await api.get<{ items: FileTrashEntry[] }>(`/instances/${instanceId}/files/trash`)
  return data.items ?? []
}

export async function restoreFileTrash(instanceId: number, entryId: number): Promise<void> {
  await api.post(`/instances/${instanceId}/files/trash/${entryId}/restore`)
}

export async function purgeFileTrash(instanceId: number, entryId: number): Promise<void> {
  await api.delete(`/instances/${instanceId}/files/trash/${entryId}`)
}

/** 探测实例内路径可读/可写。 */
export async function checkFileAccess(instanceId: number, path: string): Promise<PathAccess> {
  const { data } = await api.post<PathAccess>(`/instances/${instanceId}/files/check-access`, { path })
  return data
}

/** 
 * 单 path 非递归 chmod。
 * mode 省略时由 Worker 保证属主可读写（目录含 x）。
 */
export async function chmodFile(
  instanceId: number,
  path: string,
  mode?: string,
): Promise<{ modeOctal: string }> {
  const { data } = await api.post<{ message: string; modeOctal: string }>(
    `/instances/${instanceId}/files/chmod`,
    { path, mode },
  )
  return { modeOctal: data.modeOctal }
}

/** 列出某目录内容。空 path 为工作目录根。 */
export function useFileList(instanceId: number, path: string) {
  return useQuery({
    queryKey: ['files', instanceId, path],
    queryFn: async () => {
      const { data } = await api.get<FileInfo[]>(`/instances/${instanceId}/files`, {
        params: { path },
      })
      return data
    },
    enabled: !!instanceId,
  })
}

/** 直接拉取某目录内容（不走 React Query 缓存；树懒加载子目录用）。 */
export async function fetchFileList(instanceId: number, path: string): Promise<FileInfo[]> {
  const { data } = await api.get<FileInfo[]>(`/instances/${instanceId}/files`, {
    params: { path },
  })
  return data
}

/** 读取文件文本内容。 */
export async function readFileContent(instanceId: number, path: string): Promise<string> {
  const { data } = await api.get(`/instances/${instanceId}/files/read`, {
    params: { path },
    responseType: 'text',
  })
  return data as string
}

/** 超大文件在线预览的尾部窗口（字节）。与后端 Worker 硬上限 512KiB 对齐。 */
export const FILE_TAIL_PREVIEW_BYTES = 256 * 1024

/** 尾部读取结果：正文 + 是否仅为尾部 + 文件总字节数。 */
export interface FileTailContent {
  content: string
  /** true = 仅返回尾部窗口，界面必须如实提示，不得当完整正文。 */
  truncated: boolean
  /** 文件总字节数（后端未给出时为 0）。 */
  totalSize: number
}

/**
 * 读取大文件尾部窗口（用于持续追写的日志在线预览）。
 *
 * 为何不直接放大全量上限：日志一直在追加，任何固定上限都会被越过；
 * 只读尾部既让调用方稳定拿到「最新若干行」，也不会把整份大文件搬进浏览器。
 */
export async function readFileTail(
  instanceId: number,
  path: string,
  tailBytes: number = FILE_TAIL_PREVIEW_BYTES,
): Promise<FileTailContent> {
  const response = await api.get(`/instances/${instanceId}/files/read`, {
    params: { path, tailBytes },
    responseType: 'text',
  })
  const truncated = response.headers?.['x-file-truncated'] === '1'
  const totalRaw = response.headers?.['x-file-total-size']
  const totalSize = totalRaw ? Number(totalRaw) : 0
  return {
    content: (response.data as string) ?? '',
    truncated,
    totalSize: Number.isFinite(totalSize) ? totalSize : 0,
  }
}

/** 写入文件内容（后端改前自动快照）。 */
export async function writeFileContent(
  instanceId: number,
  path: string,
  content: string,
): Promise<void> {
  await api.post(`/instances/${instanceId}/files/write`, { path, content })
}

/** 删除文件/目录（递归）。 */
export async function deleteFile(instanceId: number, path: string): Promise<void> {
  await api.delete(`/instances/${instanceId}/files`, { data: { path } })
}

/** 重命名/移动文件或目录（020；跨目录即移动）。 */
export async function renameFile(
  instanceId: number,
  oldPath: string,
  newPath: string,
): Promise<void> {
  await api.post(`/instances/${instanceId}/files/rename`, { oldPath, newPath })
}

/** 
 * 上传单个文件（multipart覆盖前自动快照）。
 *：目标路径经 query 参数传递——CP 流式读 multipart（不整块缓冲），
 * 读到 file 部分时必须已知目标路径，form 字段顺序不可依赖。
 */
export async function uploadFile(
  instanceId: number,
  destPath: string,
  file: File | Blob,
  onProgress?: (percent: number) => void,
): Promise<void> {
  const form = new FormData()
  form.append('file', file)
  await api.post(`/instances/${instanceId}/files/upload`, form, {
    params: { path: destPath },
    headers: { 'Content-Type': 'multipart/form-data' },
    // 上传进度百分比：total 可得时报 0~100，否则回落 -1（不确定态由调用方决定展示）。
    onUploadProgress: onProgress
      ? (e) => onProgress(e.total ? Math.round((e.loaded / e.total) * 100) : -1)
      : undefined,
  })
}

/** 触发浏览器下载并清理 object URL。 */
function triggerDownload(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  a.click()
  URL.revokeObjectURL(url)
}

/** 下载单个文件（流式）。 */
export async function downloadFile(instanceId: number, path: string): Promise<void> {
  const { data } = await api.get(`/instances/${instanceId}/files/download`, {
    params: { path },
    responseType: 'blob',
  })
  const name = path.split('/').pop() || 'download'
  triggerDownload(data as Blob, name)
}

/** 搜索模式。content=全文，filename=文件名快速打开。 */
export type SearchMode = 'content' | 'filename'

/** 一条搜索命中（与后端 service.SearchHit 对应）。 */
export interface SearchHit {
  /** 相对工作目录、以 / 分隔的路径。 */
  path: string
  /** 命中行号（1 起；filename 模式为 0）。 */
  line: number
  /** 命中行片段（仅 content 模式）。 */
  snippet: string
}

/** 搜索结果。 */
export interface SearchResult {
  hits: SearchHit[]
  /** 命中达到上限被截断。 */
  truncated: boolean
  /** 索引首建未就绪：hits 为空，应稍后用同一查询重试。 */
  indexing: boolean
}

export interface SearchScope {
  /** 限定在该相对目录内搜索，空表示全工作目录。 */
  rootPath?: string
  /** 限定文件扩展名，形如 .yml。空表示不限。 */
  extensions?: string[]
}

/** 
 * 跨文件全文搜索 / 文件名快速打开（POST /files/search）。
 * 转发到 Worker 本地倒排索引查询，返回命中文件+行+片段。
 */
export async function searchFiles(
  instanceId: number,
  query: string,
  mode: SearchMode = 'content',
  maxResults = 200,
  scope: SearchScope = {},
): Promise<SearchResult> {
  const { data } = await api.post<SearchResult>(`/instances/${instanceId}/files/search`, {
    query,
    mode,
    maxResults,
    rootPath: scope.rootPath,
    extensions: scope.extensions,
  })
  return data
}

/** 批量下载：选中的文件/目录即时打包 zip 下载（POST /files/archive）。 */
export async function downloadArchive(
  instanceId: number,
  paths: string[],
  zipName = 'files.zip',
): Promise<void> {
  const { data } = await api.post(`/instances/${instanceId}/files/archive`, { paths }, {
    responseType: 'blob',
  })
  triggerDownload(data as Blob, zipName)
}
