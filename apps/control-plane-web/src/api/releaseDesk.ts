import { useQuery } from '@tanstack/react-query'
import { isAxiosError } from 'axios'
import { useAuthStore } from '@/stores/auth'
import api from './client'

export type Uploaded = { path: string; file: File }
export type Jar = { plugin: string; version: string; sha256: string }
export type Change = { path: string; repoPath: string; kind: 'added' | 'modified' | 'conflict' | 'unchanged'; before?: string; after: string; jar?: Jar }
export type Preview = { revision: number; items: Change[]; ignored: number; digest: string }
export type Value = { missing?: boolean; sha256: string; text?: string; jar?: Jar }
export type Order = {
  canSelfReview?: boolean
  recoveryId?: number; windowId?: number
  waveId?: number; id: number; target?: number; instanceId: number; instanceName: string; environment: string
  kind: 'test' | 'emergency' | 'promote' | 'rollback' | 'restart' | 'start' | 'stop'
  state: string; digest: string; createdAt: string; expiresAt: string; reason: string
  ownerId: number; reviewerId?: number; parentId?: number; commit?: string; needsSync: boolean
  failure?: string; receipt?: string; live: boolean
  files: { path: string; before: Value; after: Value }[] | null
}
export const deskRoot = '/gitops/desk/'
export function useDeskQuery<T>(key: string, enabled = true) {
  const owner = useAuthStore(s => s.claimsUserId)
  return useQuery({
    queryKey: ['release-desk', owner, key], retry: false, enabled, gcTime: 0,
    refetchOnWindowFocus: false,
    queryFn: async ({ signal }) => (await api.get<T>(deskRoot + key, { signal, timeout: 120_000 })).data,
  })
}

export function deskError(error: unknown) {
  const r = isAxiosError(error) ? error.response : undefined
  if (r?.status === 403) return 'desk.denied'
  const allowed = ['INVALID_PATH', 'INVALID_REFERENCE', 'INVALID_PLUGIN', 'PAYLOAD_TOO_LARGE', 'REVISION_CONFLICT',
    'INPUT_CHANGED', 'SOURCE_CHANGED', 'MERGE_CONFLICT', 'FIELD_MANAGED', 'INVALID_REQUEST']
  return allowed.includes(r?.data?.error) ? 'desk.errors.' + r?.data.error : 'desk.blocked'
}

export async function orderAction(endpoint: string, data: object) {
  const r = (await api.post<Order>(deskRoot + endpoint, data, { timeout: 650_000 })).data
  if (!r || !Number.isSafeInteger(r.id) || !r.digest || !r.state) throw Error('unconfirmed')
  return r
}

export async function uploadDraft(files: Uploaded[], workspaceId: number, target: number, revision: number, digest?: string, selected?: string[]) {
  const data = new FormData()
  data.append('meta', JSON.stringify({ workspaceId, target, revision, paths: files.map(f => f.path), digest, selected }))
  for (const f of files) data.append('file', f.file, f.file.name)
  const result = (await api.post<Preview>(deskRoot + 'import', data, { timeout: 300_000 })).data
  if (!result?.digest || (digest && digest !== result.digest) || (!digest && !Array.isArray(result.items))) throw Error('unconfirmed')
  return result
}

// Snapshot the handles during the drop event. Directory readers return pages,
// sometimes fewer than the browser's documented maximum.
export async function droppedFiles(dt: DataTransfer) {
  const entries = Array.from(dt.items ?? []).filter(x => x.kind === 'file').map(f => ({ handle: f.webkitGetAsEntry?.(), file: f.getAsFile() }))
  if (!entries.length) return Array.from(dt.files, file => ({ file, path: file.webkitRelativePath || file.name }))
  const out: Uploaded[] = []
  let scanned = 0
  async function visit(entry: FileSystemEntry, parent: string, depth: number): Promise<void> {
    if (depth > 12 || ++scanned > 1024) throw Error('limit')
    if (entry.isFile) {
      const file = await new Promise<File>((ok, fail) => (entry as FileSystemFileEntry).file(ok, fail))
      out.push({ file, path: parent + file.name })
    } else if (entry.isDirectory) {
      const reader = (entry as FileSystemDirectoryEntry).createReader()
      for (;;) {
        const page = await new Promise<FileSystemEntry[]>((ok, fail) => reader.readEntries(ok, fail))
        if (!page.length) break
        for (const child of page) await visit(child, parent + entry.name + '/', depth + 1)
      }
    } else throw Error('invalid entry')
  }
  for (const { handle, file } of entries) {
    if (handle) await visit(handle, '', 0)
    else if (file) out.push({ file, path: file.webkitRelativePath || file.name })
    else throw Error('invalid entry')
  }
  return out
}

export type Deployment = { role: 'development' | 'production'; trusted: boolean; secureWorker: boolean; publicKey?: string }
export type Wave = {
  id: number; ownerId: number; environment: string; kind: Order['kind']; state: string
  position: number; digest: string; size: number; parentId?: number; spread?: boolean; runAt?: string
}
export type WaveDetail = Wave & { orders: Order[]; confirmation?: string; nodes?: number[] }
export async function waveAction(path: string, body: object) {
  const row = (await api.post<WaveDetail>(deskRoot + 'waves' + path, body, { timeout: 0 })).data
  if (!row?.id || !row.orders?.length || !row.digest || !row.state) throw Error('unconfirmed')
  return row
}
