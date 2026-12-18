import { HttpResponse, delay } from 'msw'
import { domainRoute } from '@jianmanager/devmock/inject'
import { requireAuth, requirePlatformAdmin } from '@jianmanager/devmock/auth-middleware'
import { db } from '@jianmanager/devmock/db'
import { mockDataScaleProfile } from '@jianmanager/devmock/runtime-control'
import { catalogReferenceCount } from './artifact-catalog'

/** 
 * 节点与运行时域 mock handler（照 spec §7 范式）。
 * 覆盖 api 模块：nodes / nodeRuntime / jdks / runtimeAssets / selfUpdate 的每个 endpoint。
 * 字段严格匹配各 `web/src/api/*.ts` 的 interface；写操作改 db 联动（如装 JDK→列表出现、删 JDK→overview 减少、
 * 升级节点→check 当前版本变更）。受保护端点首行 requireAuth。集合 nodes/node-jdks/enroll-tokens/assets
 * 各在本模块顶层带 seedFn 唯一声明。
 */

/** 假后端节点（字段同 web/src/api/nodes.ts NodeInfo；deletedAt 仅归档行有值）。 */
interface MockNode {
  id: number
  uuid: string
  name: string
  host: string
  grpcPort: number
  wsPort: number
  status: number
  maintenance: boolean
  /** 反向隧道已连：在线节点 true=隧道下发，false=直拨回退。 */
  tunnelConnected: boolean
  os: string
  arch: string
  cpuCores: number
  memoryMb: number
  diskTotalMb: number
  cpuUsage: number
  memoryUsage: number
  diskUsage: number
  networkBytesSent: number
  networkBytesRecv: number
  loadAvg1: number
  lastHeartbeat: string | null
  createdAt: string
  /** 软删下线时间；有值=归档行，主列表不可见。 */
  deletedAt?: string | null
  /** Worker 二进制当前版本（自更新对比用，非 NodeInfo 字段、不外泄到 /nodes）。 */
  workerVersion: string
  /** 升级前备份版本，空=无备份。 */
  backupVersion?: string
}

/** 假后端 JDK（字段同 web/src/api/jdks.ts NodeJDK）。 */
interface MockJDK {
  id: number
  nodeId: number
  vendor: string
  majorVersion: number
  version: string
  arch: string
  path: string
  managed: boolean
  createdAt: string
}

/** 假后端 enrollment token 元数据（字段同 web/src/api/nodes.ts EnrollTokenInfo）。 */
interface MockEnrollToken {
  id: number
  tokenPrefix: string
  nodeName: string
  expiresAt: string
  used: boolean
  usedAt: string | null
  usedByNode: string
  revoked: boolean
  createdAt: string
}

/** 假后端制品（字段同 web/src/api/runtimeAssets.ts AssetInfo）。 */
export interface MockAsset {
  id: number
  type: 'core' | 'plugin' | 'image' | 'video' | 'archive' | 'blob' | 'client-file'
  name: string
  version: string
  filename: string
  sha256: string
  md5: string
  size: number
  contentType: string
  sourceUrl: string
  metadata: string
  storageState: 'hot' | 'archived' | 'external' | 'lost'
  storageBackend: string
  storageChannelId: number
  refCount: number
  relPath: string
  createdAt: string
  lastUsedAt: string | null
}

/** 假后端 Worker 二进制缓存条目（字段同 web/src/api/selfUpdate.ts WorkerAssetCacheEntry）。 */
interface MockWorkerAsset {
  id: string
  version: string
  os: string
  arch: string
  cached: boolean
  sha256: string
  size: number
  sourceUrl: string
  cachedAt: string
  lastError: string
}

/** runtime-assets 聚合只需要实例的 JDK 绑定子集，避免跨域 mock 强耦合。 */
interface MockRuntimeInstanceRef {
  id: number
  uuid: string
  nodeId: number
  name: string
  status: string
  jdkId?: number
  javaMajorVersion?: number
}

/* 
  种子时间基准：**动态取当前时间**。
  原来是硬编码的 '2026-06-28T08:00:00Z'——随着真实时间流逝，节点心跳会变成「120 天前」，
  于是节点详情页的状态球（心跳活性）恒为 0%、列表的心跳列恒显示 119d，
  看起来像「所有节点都失联」。假数据应该随真实时间走，否则会持续误导排查方向。
*/
const NOW = new Date().toISOString()
/** 更新源 mock 最新版本。 */
const FEED_LATEST = '0.10.0'

/** 从 multipart 请求提取制品导入所需字段。 */
interface MultipartAssetFields {
  bytes?: ArrayBuffer
  type?: string
  name?: string
  version?: string
  filename?: string
  contentType?: string
  size?: number
}

/** 
 * 稳健读取 multipart/form-data 字段（导入制品）。
 * 优先走标准 request.formData()；在测试环境下 axios 编码的真实 File 会触发 undici multipart
 * 解析器断言失败（jsdom/undici 已知不兼容），此时回退按原始文本正则提取各段，保证 mock 仍可用。
 */
async function readMultipartFields(request: Request): Promise<MultipartAssetFields> {
  try {
    const form = await request.clone().formData()
    const file = form.get('file')
    const fileLike = file as { name?: unknown; size?: unknown; type?: unknown } | null
    return {
      bytes: file && typeof file !== 'string' ? await file.arrayBuffer() : undefined,
      type: strOrUndef(form.get('type')),
      name: strOrUndef(form.get('name')),
      version: strOrUndef(form.get('version')),
      filename: typeof file === 'string' ? file : typeof fileLike?.name === 'string' ? fileLike.name : undefined,
      contentType: typeof fileLike?.type === 'string' ? fileLike.type : undefined,
      size: typeof fileLike?.size === 'number' ? fileLike.size : undefined,
    }
  } catch {
    // 回退：从原始 multipart 文本按 name 抓取各段（含文件段的 filename / 正文长度）。
    const raw = await request.text()
    const field = (n: string) => {
      const m = raw.match(new RegExp(`name="${n}"\\r?\\n\\r?\\n([\\s\\S]*?)\\r?\\n--`, 'i'))
      return m ? m[1] : undefined
    }
    const fileMatch = raw.match(/name="file"; filename="([^"]*)"[\s\S]*?\r?\n\r?\n([\s\S]*?)\r?\n--/i)
    return {
      bytes: fileMatch ? new TextEncoder().encode(fileMatch[2]).buffer : undefined,
      type: field('type'),
      name: field('name'),
      version: field('version'),
      filename: fileMatch?.[1],
      size: fileMatch ? fileMatch[2].length : undefined,
    }
  }
}

/** FormDataEntryValue → 非空字符串或 undefined。 */
function strOrUndef(v: FormDataEntryValue | null): string | undefined {
  return typeof v === 'string' && v !== '' ? v : undefined
}

/** 生成从当前时间起算的接入 token 过期时间，避免 mock seed 随日期推进变成过期样例。 */
function enrollTokenExpiresAt(ttlMinutes = 60) {
  return new Date(Date.now() + ttlMinutes * 60_000).toISOString()
}

/** 当前档位下要追加的压力节点数（0 = 只有手工种子节点）。 */
function nodeSeedCount(): number {
  return mockDataScaleProfile().nodeSeedCount
}

/* 
  制品缓存上限（按节点）：假后端也要把写入**存住**。
  原先 PUT 只回显、GET 恒返回 0，导致「设成 5GB 后刷新又变不限」——看着像保存失败，
  实际是假数据没落盘。这类保真度缺口会把排查引向错误方向。
*/
const artifactCacheCaps = new Map<number, number>()

/* 
  节点代理配置（按节点）：与缓存上限同因——GET 写死 inherit、PATCH 只回显，
  会让「改成自定义代理后刷新又变回继承」，看着像保存失败。
*/
const nodeProxyConfigs = new Map<number, { mode: 'inherit' | 'custom'; url: string; noProxy: string }>()

/** 节点代理视图（GET 与 PATCH 共用，保证写入后回读一致）。 */
function proxyViewOf(id: number, online: boolean) {
  const cfg = nodeProxyConfigs.get(id) ?? { mode: 'inherit' as const, url: '', noProxy: '' }
  const custom = cfg.mode === 'custom'
  return {
    mode: cfg.mode,
    url: cfg.url,
    noProxy: cfg.noProxy,
    effectiveUrl: custom ? cfg.url : 'http://proxy.internal:7890',
    effectiveNoProxy: custom ? cfg.noProxy : 'localhost,127.0.0.1',
    globalDefaultUrl: 'http://proxy.internal:7890',
    online,
  }
}

const nodes = db<MockNode>('nodes', () => [
  {
    id: 1,
    uuid: 'node-alpha',
    name: 'alpha',
    host: '10.0.0.11',
    grpcPort: 9100,
    wsPort: 9200,
    status: 1,
    maintenance: false,
    tunnelConnected: true,
    os: 'linux',
    arch: 'amd64',
    cpuCores: 8,
    memoryMb: 32768,
    diskTotalMb: 512000,
    cpuUsage: 0.32,
    memoryUsage: 0.55,
    diskUsage: 0.4,
    networkBytesSent: 1048576,
    networkBytesRecv: 2097152,
    loadAvg1: 1.6,
    lastHeartbeat: NOW,
    createdAt: NOW,
    workerVersion: '0.9.0',
    backupVersion: '0.8.0',
  },
  {
    id: 2,
    uuid: 'node-beta',
    name: 'beta',
    host: '10.0.0.12',
    grpcPort: 9100,
    wsPort: 9200,
    status: 0,
    maintenance: false,
    tunnelConnected: false,
    os: 'windows',
    arch: 'amd64',
    cpuCores: 4,
    memoryMb: 16384,
    diskTotalMb: 256000,
    cpuUsage: 0,
    memoryUsage: 0,
    diskUsage: 0,
    networkBytesSent: 0,
    networkBytesRecv: 0,
    loadAvg1: 0,
    lastHeartbeat: null,
    createdAt: NOW,
    workerVersion: '0.10.0',
  },
  // 已下线归档样例：主列表不可见，归档分段可见。
  {
    id: 3,
    uuid: 'node-gamma',
    name: 'gamma-archived',
    host: '10.0.0.13',
    grpcPort: 9100,
    wsPort: 9200,
    status: 0,
    maintenance: false,
    tunnelConnected: false,
    os: 'linux',
    arch: 'amd64',
    cpuCores: 2,
    memoryMb: 8192,
    diskTotalMb: 128000,
    cpuUsage: 0,
    memoryUsage: 0,
    diskUsage: 0,
    networkBytesSent: 0,
    networkBytesRecv: 0,
    loadAvg1: 0,
    lastHeartbeat: null,
    createdAt: '2026-06-01T08:00:00Z',
    deletedAt: '2026-07-20T12:00:00Z',
    workerVersion: '0.9.0',
  },

/* 
    【压力验证用种子】按数据量档位追加机器（large 档 34 台，合计 36 台），
    覆盖多种状态组合，用于验证节点页在 30+ 规模下的分页、异常优先排序与峰值指标。
    命名 node-01..node-34，与既有 alpha/beta 区分，便于在列表里辨认。

    **必须受档位控制**：此前这 34 台是无条件追加的，于是默认数据集从 2 台可见
    变成 36 台，打破依赖「只有 alpha/beta」的用例（`ConsoleHeader.statPopovers`
    就因此变红：36 台超过浮窗上限 8，底部渲染成「还有 N 个，查看全部」而不是
    「查看全部节点」）。更根本的问题是它绕过了本仓库既有的规模机制——
    其它四类数据都能调档，唯独节点数不受控，等于另起一套不受控的膨胀。
  */
  ...Array.from({ length: nodeSeedCount() }, (_, i) => {
    const n = i + 1
    // 每 7 台一台离线、每 11 台一台维护中：让「异常优先」有明确的排序目标。
    const offline = n % 7 === 0
    const maintenance = !offline && n % 11 === 0
    const cpu = offline ? 0 : Math.min(0.98, 0.12 + (n % 10) * 0.085)
    const mem = offline ? 0 : Math.min(0.95, 0.25 + (n % 8) * 0.07)
    const disk = offline ? 0 : Math.min(0.9, 0.3 + (n % 6) * 0.1)
    return {
      id: 100 + n,
      uuid: `node-${String(n).padStart(2, '0')}`,
      name: `node-${String(n).padStart(2, '0')}`,
      host: `10.0.1.${n}`,
      grpcPort: 9100,
      wsPort: 9200,
      status: offline ? 0 : 1,
      maintenance,
      tunnelConnected: !offline && n % 3 === 0,
      os: 'linux',
      arch: n % 5 === 0 ? 'arm64' : 'amd64',
      cpuCores: [4, 8, 16, 32][n % 4]!,
      memoryMb: [8192, 16384, 32768, 65536][n % 4]!,
      diskTotalMb: [256000, 512000, 1024000][n % 3]!,
      cpuUsage: cpu,
      memoryUsage: mem,
      diskUsage: disk,
      networkBytesSent: 1024 * n,
      networkBytesRecv: 2048 * n,
      loadAvg1: offline ? 0 : Number((0.4 + (n % 9) * 0.3).toFixed(2)),
      lastHeartbeat: NOW,
      createdAt: NOW,
      workerVersion: '0.9.0',
      backupVersion: '0.8.0',
    } as MockNode
  }),
])

const jdks = db<MockJDK>('node-jdks', () => [
  {
    id: 1,
    nodeId: 1,
    vendor: 'temurin',
    majorVersion: 21,
    version: '21.0.3+9',
    arch: 'amd64',
    path: '/opt/jdks/temurin-21',
    managed: true,
    createdAt: NOW,
  },
  {
    id: 2,
    nodeId: 1,
    vendor: 'temurin',
    majorVersion: 17,
    version: '17.0.11+9',
    arch: 'amd64',
    path: '/opt/jdks/temurin-17',
    managed: true,
    createdAt: NOW,
  },
])

/** 假后端非 JDK 运行时（字段同 web/src/api/runtimes.ts NodeRuntimeItem 去 type=jdk）。 */
interface MockNodeRuntime {
  id: number
  nodeId: number
  type: string
  name: string
  majorVersion: number
  version: string
  arch: string
  path: string
  managed: boolean
  createdAt: string
}

const nodeRuntimes = db<MockNodeRuntime>('node-runtimes', () => [])

/** 全局包内存清单：装/卸联动；mineflayer 种子标可更新（升级入口可见）。 */
interface MockGlobalPackage {
  id: number
  name: string
  version: string
  latest?: string
}

const globalPkgs = db<MockGlobalPackage>('node-global-packages', () => [
  { id: 1, name: 'mineflayer', version: '4.20.0', latest: '4.21.0' },
  { id: 2, name: 'typescript', version: '5.6.0' },
])

/** 每节点上次库存同步时间；syncedAt=null 表示从未同步。刷新端点只前移在线节点。 */
interface MockRuntimeSync {
  id: number
  nodeId: number
  syncedAt: string | null
}

const runtimeSyncs = db<MockRuntimeSync>('runtime-syncs', () => [
  { id: 1, nodeId: 1, syncedAt: NOW },
  { id: 2, nodeId: 2, syncedAt: null },
])

const enrollTokens = db<MockEnrollToken>('enroll-tokens', () => [
  {
    id: 1,
    tokenPrefix: 'jmet_AbCd',
    nodeName: 'gamma',
    expiresAt: enrollTokenExpiresAt(),
    used: false,
    usedAt: null,
    usedByNode: '',
    revoked: false,
    createdAt: NOW,
  },
])

const assets = db<MockAsset>('assets', () => [
  {
    id: 1,
    type: 'core',
    name: 'paper-1.20.4',
    version: '1.20.4-496',
    filename: 'paper-1.20.4-496.jar',
    sha256: 'a'.repeat(64),
    md5: 'b'.repeat(32),
    size: 48234123,
    contentType: 'application/java-archive',
    sourceUrl: 'https://papermc.io/downloads',
    metadata: '{}',
    storageState: 'hot',
    storageBackend: 'local',
    storageChannelId: 0,
    refCount: 1,
    relPath: 'core/paper-1.20.4-496.jar',
    createdAt: NOW,
    lastUsedAt: NOW,
  },
  {
    id: 2,
    type: 'plugin',
    name: 'ViaVersion',
    version: '5.0.1',
    filename: 'ViaVersion-5.0.1.jar',
    sha256: 'c'.repeat(64),
    md5: 'd'.repeat(32),
    size: 3211264,
    contentType: 'application/java-archive',
    sourceUrl: '',
    metadata: '{}',
    storageState: 'hot',
    storageBackend: 'local',
    storageChannelId: 0,
    refCount: 0,
    relPath: 'plugin/ViaVersion-5.0.1.jar',
    createdAt: NOW,
    lastUsedAt: null,
  },
  {
    id: 3,
    type: 'client-file',
    name: 'lobby-client-config',
    version: '2026.06.28',
    filename: 'servers.json.zst',
    sha256: 'e'.repeat(64),
    md5: 'f'.repeat(32),
    size: 2048,
    contentType: 'application/octet-stream',
    sourceUrl: '',
    metadata: '{"path":"config/servers.json","codec":"zstd"}',
    storageState: 'hot',
    storageBackend: 'local',
    storageChannelId: 0,
    refCount: 1,
    relPath: 'client-file/servers.json.zst',
    createdAt: NOW,
    lastUsedAt: NOW,
  },
  {
    id: 4,
    type: 'client-file',
    name: 'lost-client-pack',
    version: '2026.07.18',
    filename: 'lost-pack.zip',
    sha256: '9'.repeat(64),
    md5: '8'.repeat(32),
    size: 4096,
    contentType: 'application/zip',
    sourceUrl: '',
    metadata: '{"path":"mods/lost-pack.zip","codec":"none"}',
    storageState: 'lost',
    storageBackend: 's3',
    storageChannelId: 2,
    refCount: 0,
    relPath: `var/artifacts/client-file/99/${'9'.repeat(64)}.zip`,
    createdAt: NOW,
    lastUsedAt: null,
  },
])

const workerAssets = db<MockWorkerAsset>('worker-assets', () => [
  {
    id: 'linux/amd64',
    version: '0.9.0',
    os: 'linux',
    arch: 'amd64',
    cached: true,
    sha256: '0123456789abcdef'.repeat(4),
    size: 1024 * 1024,
    sourceUrl: 'https://github.com/wcpe/JianManager/releases/download/v0.10.0/worker-linux-amd64',
    cachedAt: '2026-07-06T05:00:00Z',
    lastError: '',
  },
  {
    id: 'windows/amd64',
    version: '0.9.0',
    os: 'windows',
    arch: 'amd64',
    cached: false,
    sha256: '',
    size: 0,
    sourceUrl: 'https://github.com/wcpe/JianManager/releases/download/v0.10.0/worker-windows-amd64.exe',
    cachedAt: '',
    lastError: 'sha256 校验失败',
  },
])

/** 是否已软删归档。 */
function isArchived(n: MockNode): boolean {
  return !!n.deletedAt
}

/** 一个 NodeInfo 视图（剔除 mock 内部字段；活跃列表不带 deletedAt）。 */
function toNodeInfo(n: MockNode) {
  const { workerVersion: _w, backupVersion: _b, deletedAt: _d, ...info } = n
  void _w
  void _b
  void _d
  return info
}

/** 归档节点视图：公开字段 + deletedAt。 */
function toArchivedNode(n: MockNode) {
  const { workerVersion: _w, backupVersion: _b, ...info } = n
  void _w
  void _b
  return { ...info, deletedAt: n.deletedAt ?? '' }
}

function workerAssetId(os: string, arch: string) {
  return `${os}/${arch}`
}

function toWorkerAssetInfo(a: MockWorkerAsset) {
  const { id: _id, ...info } = a
  void _id
  return info
}

function cacheWorkerAsset(os: string, arch: string) {
  const id = workerAssetId(os, arch)
  const patch = {
    version: cp.currentVersion,
    os,
    arch,
    cached: true,
    sha256: 'fedcba9876543210'.repeat(4),
    size: 2 * 1024 * 1024,
    sourceUrl: `https://github.com/wcpe/JianManager/releases/download/v0.10.0/worker-${os}-${arch}`,
    cachedAt: '2026-07-06T06:00:00Z',
    lastError: '',
  }
  return workerAssets.update(id, patch) ?? workerAssets.insert({ id, ...patch })
}

/** CP（Control Plane）自身 mock 版本状态，升级/回滚后变更，check 即反映。 */
const cp = { currentVersion: '0.9.0', backupVersion: '0.8.0' as string | undefined }

/** 全网升级编排进度快照（金丝雀分批），upgrade-all 触发后填充。 */
interface MockRollout {
  rolloutId: string
  targetVersion: string
  state: string
  startedAt: string
  finishedAt: string | null
  total: number
  succeeded: number
  failed: number
  pending: number
  nodes: { nodeId: number; name: string; state: string; fromVersion: string; toVersion: string; error: string; attempts: number }[]
  phase: string
  canarySize: number
  batchSize: number
  currentBatch: number
}
let rollout: MockRollout = {
  rolloutId: '',
  targetVersion: '',
  state: 'idle',
  startedAt: '',
  finishedAt: null,
  total: 0,
  succeeded: 0,
  failed: 0,
  pending: 0,
  nodes: [],
  phase: '',
  canarySize: 0,
  batchSize: 0,
  currentBatch: 0,
}

/** 升级一个版本号的小工具：currentVersion→FEED_LATEST 时算可升级。 */
function componentStatusForNode(n: MockNode) {
  const updateAvailable = n.workerVersion.replace(/^v/, '') !== FEED_LATEST.replace(/^v/, '')
  return {
    nodeId: n.id,
    nodeUuid: n.uuid,
    name: n.name,
    online: n.status === 1,
    currentVersion: n.workerVersion,
    os: n.os,
    arch: n.arch,
    updateAvailable: updateAvailable && n.status === 1,
    artifactAvailable: true,
    backupVersion: n.backupVersion,
  }
}

/** 
 * 按节点 UUID 取数字 id；找不到返回 undefined。
 *
 * 导出给其它域用（如 observ 的进程清单要按节点过滤实例）：`db('nodes')` 只能在**一处**
 * 带 seedFn 注册，其它地方直接 `db('nodes', ...)` 会抢注空集合、让这里的种子失效
 * （实测：进程清单因此把别节点的实例挂到了本节点上）。
 */
export function nodeUuidById(id: number): string | undefined {
  return nodes.list((n) => n.id === id)[0]?.uuid
}

export function nodeIdByUuid(uuid: string): number | undefined {
  return nodes.list((n) => n.uuid === uuid)[0]?.id
}

export const handlers = [
  /* ===================== 进程日志尾部（平台诊断） ===================== */
  // `/diagnostics/log` 是日志中心「平台日志」视图的**唯一**数据源（2026-10-29 起：
  // CP 的 `logs` 表已下线，平台视图改读进程日志文件尾部。见 LogsPage 中
  //「平台视图（view=platform）的权威来源已改为进程日志文件尾部诊断」一段）。
  //
  // 为什么 mock 必须提供它：缺了这个端点时，平台视图永远拿不到数据 ⇒
  // `logs-virtual` 的 `data-total-count` 恒为 0 ⇒ navigation-benchmark 的
  //「虚拟化需要 1000+ 条」断言必然超时——那是**mock 缺件**，不是产品缺陷。
  //
  // 形状对齐 `web/src/api/nodeDiagnostics.ts` 的 ProcessLogTail：
  //   content（尾部原文，旧→新）/ truncated / fileBytes / path / note?
  domainRoute('get', '/diagnostics/log', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const reqLines = Number(new URL(info.request.url).searchParams.get('lines') ?? 500)
    const lines = Math.max(1, Math.min(5000, Number.isFinite(reqLines) ? reqLines : 500))
    // 造 1200 行：超过 navigation-benchmark 要求的 1000+ 下限，且能真实触发虚拟化。
    // 用 slog text 形态（`time=... level=... msg=...`）——前端 inferLineLevel 按行内
    // `level=` 推级别、inferLineTime 按时间字段排序，两者都靠这个行格式。
    const total = 1200
    const start = Math.max(0, total - lines)
    const rows: string[] = []
    const base = Date.now() - total * 1500
    for (let i = start; i < total; i++) {
      const level = i % 17 === 0 ? 'ERROR' : i % 5 === 0 ? 'WARN' : 'INFO'
      const ts = new Date(base + i * 1500).toISOString()
      rows.push(`time=${ts} level=${level} msg="mock platform log line ${i}" source=control_plane`)
    }
    return HttpResponse.json({
      content: rows.join('\n'),
      truncated: start > 0,
      fileBytes: total * 96,
      path: '/var/log/jianmanager/control-plane.log',
      note: '',
    })
  }),

  /* ===================== 连通性测试 ===================== */
  domainRoute('post', '/diagnostics/http-test', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const { url } = (await info.request.json()) as { url?: string }
    if (!url || !/^https?:\/\/[^/]/.test(url)) {
      return HttpResponse.json({ error: 'INVALID_URL', message: '仅支持 http/https URL' }, { status: 400 })
    }
    // mock 不真正联网：恒返可达 200，演示按钮成功态。
    return HttpResponse.json({ ok: true, status: 200, latencyMs: 42 })
  }),

  domainRoute('post', '/nodes/:id/ping', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number((info.params as { id: string }).id)
    const n = nodes.get(id)
    if (!n) return HttpResponse.json({ error: 'NOT_FOUND', message: '节点不存在' }, { status: 404 })
    // mock：按 db 节点 status（1=在线）返存活/离线，联动节点状态。
    return n.status === 1
      ? HttpResponse.json({ alive: true, latencyMs: 12, version: '0.12.0', os: 'linux', arch: 'amd64' })
      : HttpResponse.json({ alive: false, latencyMs: 0, error: '节点未连接' })
  }),

  domainRoute('post', '/nodes/:id/docker/check', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number((info.params as { id: string }).id)
    const n = nodes.get(id)
    if (!n) return HttpResponse.json({ error: 'NOT_FOUND', message: '节点不存在' }, { status: 404 })
    return n.status === 1
      ? HttpResponse.json({ available: true, version: '29.4.1' })
      : HttpResponse.json({ error: 'NODE_OFFLINE', message: '节点未连接' }, { status: 503 })
  }),

  /* ===================== nodes ===================== */
  // 归档路由必须先于 /nodes/:id，避免 "archived" 被解析为 id。
  domainRoute('get', '/nodes/archived', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const list = nodes
      .list()
      .filter(isArchived)
      .sort((a, b) => String(b.deletedAt).localeCompare(String(a.deletedAt)))
    return HttpResponse.json(list.map(toArchivedNode))
  }),

  domainRoute('get', '/nodes/archived/:id', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number((info.params as { id: string }).id)
    const n = nodes.get(id)
    if (!n || !isArchived(n)) {
      return HttpResponse.json({ error: 'NOT_FOUND', message: '归档节点不存在' }, { status: 404 })
    }
    return HttpResponse.json(toArchivedNode(n))
  }),

  domainRoute('delete', '/nodes/archived/:id', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number((info.params as { id: string }).id)
    const n = nodes.get(id)
    if (!n) return HttpResponse.json({ error: 'NOT_FOUND', message: '归档节点不存在' }, { status: 404 })
    // 活跃节点误调清理 → 422，请先下线。
    if (!isArchived(n)) {
      return HttpResponse.json(
        { error: 'BUSINESS_ERROR', message: '请先下线再清理' },
        { status: 422 },
      )
    }
    const force = new URL(info.request.url).searchParams.get('force') === 'true'
    const instances = db<{ id: number; nodeId: number; name: string; status: string }>('instances')
    const owned = instances.list().filter((i) => i.nodeId === id)
    if (owned.length > 0 && !force) {
      return HttpResponse.json(
        {
          error: 'NODE_HAS_INSTANCES',
          message: `节点名下仍有 ${owned.length} 个实例记录，请先确认后强制清理`,
          instances: owned.map((i) => ({ id: i.id, name: i.name, status: i.status })),
        },
        { status: 409 },
      )
    }
    for (const i of owned) instances.remove(i.id)
    nodes.remove(id)
    return HttpResponse.json({ message: '已清理', instancesPurged: owned.length })
  }),

  domainRoute('get', '/nodes', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    // 主列表仅活跃（未软删）节点，对齐 GORM 默认。
    return HttpResponse.json(nodes.list().filter((n) => !isArchived(n)).map(toNodeInfo))
  }),

  domainRoute('get', '/nodes/:id', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number((info.params as { id: string }).id)
    const n = nodes.get(id)
    if (!n || isArchived(n)) {
      return HttpResponse.json({ error: 'NOT_FOUND', message: '节点不存在' }, { status: 404 })
    }
    return HttpResponse.json(toNodeInfo(n))
  }),

  domainRoute('post', '/nodes/:id/maintenance', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number((info.params as { id: string }).id)
    const { enabled } = (await info.request.json()) as { enabled: boolean }
    const cur = nodes.get(id)
    if (!cur || isArchived(cur)) {
      return HttpResponse.json({ error: 'NOT_FOUND', message: '节点不存在' }, { status: 404 })
    }
    const n = nodes.update(id, { maintenance: enabled })
    if (!n) return HttpResponse.json({ error: 'NOT_FOUND', message: '节点不存在' }, { status: 404 })
    return HttpResponse.json(toNodeInfo(n))
  }),

  domainRoute('post', '/nodes/:id/drain', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number((info.params as { id: string }).id)
    const n = nodes.get(id)
    if (!n || isArchived(n)) {
      return HttpResponse.json({ error: 'NOT_FOUND', message: '节点不存在' }, { status: 404 })
    }
    return HttpResponse.json({ stoppedCount: 0, stopped: [], failed: [] })
  }),

  domainRoute('delete', '/nodes/:id', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number((info.params as { id: string }).id)
    const n = nodes.get(id)
    // 已归档或不存在：按活跃下线语义 404。
    if (!n || isArchived(n)) {
      return HttpResponse.json({ error: 'NOT_FOUND', message: '节点不存在' }, { status: 404 })
    }
    // 实例守卫（对齐真后端）：在线一律拒；名下有实例且未 force → 409 携清单；
    // 离线 + force=true → 级联删除实例记录；节点软删进归档。
    if (n.status === 1) {
      return HttpResponse.json({ error: 'BUSINESS_ERROR', message: '不能删除在线节点' }, { status: 422 })
    }
    const force = new URL(info.request.url).searchParams.get('force') === 'true'
    const instances = db<{ id: number; nodeId: number; name: string; status: string }>('instances')
    const owned = instances.list().filter((i) => i.nodeId === id)
    if (owned.length > 0 && !force) {
      return HttpResponse.json(
        {
          error: 'NODE_HAS_INSTANCES',
          message: `节点名下仍有 ${owned.length} 个实例，请先删除或迁移实例后再下线`,
          instances: owned.map((i) => ({ id: i.id, name: i.name, status: i.status })),
        },
        { status: 409 },
      )
    }
    for (const i of owned) instances.remove(i.id)
    nodes.update(id, { deletedAt: new Date().toISOString(), status: 0 })
    return HttpResponse.json({ message: '已下线', instancesPurged: owned.length })
  }),

  domainRoute('post', '/nodes/enroll-token', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const body = (await info.request.json().catch(() => ({}))) as { nodeName?: string; ttlMinutes?: number }
    const name = body.nodeName || 'new-node'
    const ttlMinutes = body.ttlMinutes ?? 60
    const created = enrollTokens.insert({
      tokenPrefix: `jmet_${Math.random().toString(36).slice(2, 6)}`,
      nodeName: name,
      expiresAt: enrollTokenExpiresAt(ttlMinutes),
      used: false,
      usedAt: null,
      usedByNode: '',
      revoked: false,
      createdAt: NOW,
    })
    const token = `${created.tokenPrefix}_secret`
    const workerDownload = `https://cp.example.com/worker-assets/${FEED_LATEST}/{os}/{arch}/worker?token=mock-worker-install`
    return HttpResponse.json({
      token,
      tokenId: created.id,
      tokenPrefix: created.tokenPrefix,
      expiresAt: created.expiresAt,
      nodeName: name,
      controlPlaneGrpc: 'cp.example.com:9100',
      scriptBaseUrl: 'https://cp.example.com',
      installCommandLinux: `curl -fsSL https://cp.example.com/install-worker.sh | sh -s -- --control-plane cp.example.com:9100 --token ${token}${name ? ` --name ${name}` : ''} --download-url '${workerDownload}'`,
      installCommandWindows: `iex (iwr https://cp.example.com/install-worker.ps1 -UseBasicParsing).Content; Install-JianManagerWorker -ControlPlane cp.example.com:9100 -Token ${token}${name ? ` -Name ${name}` : ''} -DownloadUrl '${workerDownload}'`,
    })
  }),

  domainRoute('get', '/nodes/enroll-tokens', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    return HttpResponse.json(enrollTokens.list())
  }),

  domainRoute('delete', '/nodes/enroll-tokens/:id', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number((info.params as { id: string }).id)
    enrollTokens.update(id, { revoked: true })
    return new HttpResponse(null, { status: 204 })
  }),

  /* ===================== node proxy ===================== */
  domainRoute('get', '/nodes/:id/proxy', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number((info.params as { id: string }).id)
    const n = nodes.get(id)
    if (!n) return HttpResponse.json({ error: 'NOT_FOUND', message: '节点不存在' }, { status: 404 })
    return HttpResponse.json(proxyViewOf(id, n.status === 1))
  }),

  domainRoute('patch', '/nodes/:id/proxy', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number((info.params as { id: string }).id)
    const n = nodes.get(id)
    if (!n) return HttpResponse.json({ error: 'NOT_FOUND', message: '节点不存在' }, { status: 404 })
    const body = (await info.request.json()) as { mode: 'inherit' | 'custom'; url?: string; noProxy?: string }
    const custom = body.mode === 'custom'
    nodeProxyConfigs.set(id, {
      mode: body.mode,
      url: custom ? body.url ?? '' : '',
      noProxy: custom ? body.noProxy ?? '' : '',
    })
    return HttpResponse.json(proxyViewOf(id, n.status === 1))
  }),

  /* ===================== JDK 托管 ===================== */
  domainRoute('get', '/nodes/:id/jdks', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const nodeId = Number((info.params as { id: string }).id)
    const rows = jdks.list((j) => j.nodeId === nodeId)
    if (new URL(info.request.url).searchParams.get('withRefs') === '1') {
      const nodeInstances = db<MockRuntimeInstanceRef>('instances').list().filter((i) => i.nodeId === nodeId)
      return HttpResponse.json(
        rows.map((j) => {
          const refs = nodeInstances
            .filter((i) => i.jdkId === j.id)
            .map((i) => ({ id: i.id, uuid: `inst-${i.id}`, name: i.name, status: 'running', binding: 'direct' as const }))
          return {
            ...j,
            instances: refs,
            refCount: refs.length,
            deleteBlocked: refs.length > 0,
            deleteBlockedReason: refs.length > 0 ? 'direct' : '',
          }
        }),
      )
    }
    return HttpResponse.json(rows)
  }),

  domainRoute('post', '/nodes/:id/jdks', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const nodeId = Number((info.params as { id: string }).id)
    const body = (await info.request.json()) as Omit<MockJDK, 'id' | 'nodeId' | 'createdAt'>
    const created = jdks.insert({ ...body, nodeId, createdAt: NOW })
    return HttpResponse.json(created, { status: 201 })
  }),

  domainRoute('put', '/nodes/:id/jdks/:jid', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const jid = Number((info.params as { jid: string }).jid)
    const body = (await info.request.json()) as Partial<MockJDK>
    const updated = jdks.update(jid, body)
    if (!updated) return HttpResponse.json({ error: 'NOT_FOUND', message: 'JDK 不存在' }, { status: 404 })
    return HttpResponse.json(updated)
  }),

  domainRoute('delete', '/nodes/:id/jdks/:jid', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const jid = Number((info.params as { jid: string }).jid)
    if (!jdks.get(jid)) return HttpResponse.json({ error: 'NOT_FOUND', message: 'JDK 不存在' }, { status: 404 })
    // 对齐真后端 JDKService.Delete 的引用守卫：被实例绑定的 JDK 返 409（含占用实例清单），而非无条件 204。
    const used = db<MockRuntimeInstanceRef>('instances').list().filter((i) => i.jdkId === jid)
    if (used.length > 0) {
      return HttpResponse.json(
        { error: 'JDK_IN_USE', message: 'JDK 正被实例占用，无法删除', instances: used.map((i) => ({ id: i.id, name: i.name })) },
        { status: 409 },
      )
    }
    jdks.remove(jid)
    return new HttpResponse(null, { status: 204 })
  }),

  // 一键装 JDK（异步化）：先判重再写入，首次返回 202，重复提交返回 200 + reused:true。
  domainRoute('post', '/nodes/:id/jdks/install', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const nodeId = Number((info.params as { id: string }).id)
    const body = (await info.request.json()) as { vendor: string; majorVersion: number; arch: string; version?: string }
    const taskId = `task-jdk-${body.vendor}-${body.majorVersion}`
    const dup = jdks.list(
      (j) =>
        j.nodeId === nodeId &&
        j.vendor.toLowerCase() === body.vendor.toLowerCase() &&
        j.majorVersion === body.majorVersion &&
        j.managed,
    )[0]
    if (dup) {
      return HttpResponse.json({ taskId, reused: true, task: { taskId, kind: 'jdk_install', state: 'running' } })
    }
    jdks.insert({
      nodeId,
      vendor: body.vendor,
      majorVersion: body.majorVersion,
      version: body.version || `${body.majorVersion}.0.0`,
      arch: body.arch,
      path: `/opt/jdks/${body.vendor}-${body.majorVersion}`,
      managed: true,
      createdAt: NOW,
    })
    return HttpResponse.json({ taskId }, { status: 202 })
  }),

  // JDK 探测：mock 据路径返厂商/版本/架构；含 "invalid" 或不含 jdk/java 关键字 → valid=false 演示错误态。
  domainRoute('post', '/nodes/:id/jdks/probe', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const { path } = (await info.request.json()) as { path?: string }
    const p = (path ?? '').toLowerCase()
    const looksLikeJdk = p.includes('jdk') || p.includes('java') || p.includes('temurin') || p.includes('corretto') || p.includes('zulu')
    if (!p || p.includes('invalid') || !looksLikeJdk) {
      return HttpResponse.json({ valid: false, vendor: '', majorVersion: 0, version: '', arch: '', javaHome: path ?? '', error: '未找到 bin/java 或无法读取版本' })
    }
    return HttpResponse.json({ valid: true, vendor: 'Temurin', majorVersion: 21, version: '21.0.4+9', arch: 'x64', javaHome: path })
  }),

  domainRoute('get', '/nodes/:id/jdk/catalog', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    return HttpResponse.json([
      { distribution: 'temurin', majorVersion: 21, javaVersion: '21.0.3+9', archiveType: 'tar.gz', latest: true },
      { distribution: 'temurin', majorVersion: 21, javaVersion: '21.0.2+13', archiveType: 'tar.gz', latest: false },
    ])
  }),

  domainRoute('get', '/nodes/:id/browse', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const url = new URL(info.request.url)
    const path = url.searchParams.get('path') ?? ''
    return HttpResponse.json({
      path,
      parent: path ? '/opt' : '',
      dirs: [
        {
          name: 'jdks',
          path: '/opt/jdks',
          modeOctal: '0755',
          modeString: 'rwxr-xr-x',
          readable: true,
          writable: true,
          owner: 'mock',
          group: 'mock',
        },
        {
          name: 'instances',
          path: '/opt/instances',
          modeOctal: '0755',
          modeString: 'rwxr-xr-x',
          readable: true,
          writable: true,
          owner: 'mock',
          group: 'mock',
        },
      ],
    })
  }),

  // 节点路径权限探测 / chmod（平台管理员）
  domainRoute('post', '/nodes/:id/fs/check-access', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const admin = requirePlatformAdmin(info)
    if (admin) return admin
    const body = (await info.request.json().catch(() => ({}))) as { path?: string }
    if (!body.path) {
      return HttpResponse.json({ error: 'INVALID_REQUEST', message: '缺少 path' }, { status: 400 })
    }
    return HttpResponse.json({
      exists: true,
      isDir: true,
      readable: true,
      writable: true,
      modeOctal: '0755',
      modeString: 'rwxr-xr-x',
      owner: 'mock',
      group: 'mock',
    })
  }),

  domainRoute('post', '/nodes/:id/fs/chmod', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const admin = requirePlatformAdmin(info)
    if (admin) return admin
    const body = (await info.request.json().catch(() => ({}))) as { path?: string; mode?: string }
    if (!body.path) {
      return HttpResponse.json({ error: 'INVALID_REQUEST', message: '缺少 path' }, { status: 400 })
    }
    const modeOctal = (body.mode?.replace(/^0o/, '') || '0755').padStart(4, '0')
    return HttpResponse.json({ message: '已修改权限', modeOctal })
  }),

  /* ===================== 节点运行时库 ===================== */
  // 统一 Runtime 视图：node-jdks(type=jdk) + node-runtimes 读侧拼装。
  domainRoute('get', '/nodes/:id/runtimes', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const nodeId = Number((info.params as { id: string }).id)
    const jdkRows = jdks.list((j) => j.nodeId === nodeId).map((j) => ({
      id: j.id,
      nodeId: j.nodeId,
      type: 'jdk',
      name: j.vendor,
      majorVersion: j.majorVersion,
      version: j.version,
      arch: j.arch,
      path: j.path,
      managed: j.managed,
      createdAt: j.createdAt,
    }))
    return HttpResponse.json([...jdkRows, ...nodeRuntimes.list((r) => r.nodeId === nodeId)])
  }),

  // 扫描发现：固定两条候选（jdk 同 seed 路径→已在库；nodejs 未登记时可勾选入库，入库后重扫标已在库）。
  domainRoute('post', '/nodes/:id/runtimes/scan', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const nodeId = Number((info.params as { id: string }).id)
    await delay(50)
    const jdkPath = '/opt/jdks/temurin-21'
    const nodePath = '/usr/local/bin/node'
    return HttpResponse.json({
      candidates: [
        {
          type: 'jdk', vendor: 'Temurin', version: '21.0.3+9', majorVersion: 21, arch: 'x64', path: jdkPath,
          alreadyRegistered: jdks.list((j) => j.nodeId === nodeId && j.path === jdkPath).length > 0,
        },
        {
          type: 'nodejs', vendor: 'Node.js', version: '22.17.0', majorVersion: 22, arch: 'x64', path: nodePath,
          alreadyRegistered: nodeRuntimes.list((r) => r.nodeId === nodeId && r.path === nodePath).length > 0,
        },
      ],
    })
  }),

  // 泛化登记：type=jdk 落 node-jdks 走现链路语义；其它落 node-runtimes（同 node+type+path 重复 422）。
  domainRoute('post', '/nodes/:id/runtimes', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const nodeId = Number((info.params as { id: string }).id)
    const body = (await info.request.json()) as {
      type: string; name?: string; vendor?: string; majorVersion: number; version: string; arch?: string; path: string; managed?: boolean
    }
    if (!['jdk', 'nodejs', 'python'].includes(body.type)) {
      return HttpResponse.json({ error: 'BUSINESS_ERROR', message: `不支持的运行时类型: ${body.type}` }, { status: 422 })
    }
    if (body.type === 'jdk') {
      const created = jdks.insert({
        nodeId,
        vendor: body.vendor || body.name || 'Unknown',
        majorVersion: body.majorVersion,
        version: body.version,
        arch: body.arch ?? '',
        path: body.path,
        managed: body.managed ?? false,
        createdAt: NOW,
      })
      return HttpResponse.json({
        id: created.id, nodeId, type: 'jdk', name: created.vendor, majorVersion: created.majorVersion,
        version: created.version, arch: created.arch, path: created.path, managed: created.managed, createdAt: NOW,
      }, { status: 201 })
    }
    if (nodeRuntimes.list((r) => r.nodeId === nodeId && r.type === body.type && r.path === body.path).length > 0) {
      return HttpResponse.json({ error: 'BUSINESS_ERROR', message: '该路径已登记同类型运行时' }, { status: 422 })
    }
    const created = nodeRuntimes.insert({
      nodeId,
      type: body.type,
      name: body.name || `${body.type === 'nodejs' ? 'Node.js' : 'Python'} ${body.majorVersion}`,
      majorVersion: body.majorVersion,
      version: body.version,
      arch: body.arch ?? '',
      path: body.path,
      managed: body.managed ?? false,
      createdAt: NOW,
    })
    return HttpResponse.json(created, { status: 201 })
  }),

  // 一键安装 Node.js：202+taskId 受理；mock 同步落一条托管运行时行，模拟任务终态落库。
  domainRoute('post', '/nodes/:id/runtimes/install', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const nodeId = Number((info.params as { id: string }).id)
    const body = (await info.request.json()) as { type: string; major: number; arch?: string }
    if (body.type !== 'nodejs') {
      return HttpResponse.json({ error: 'BUSINESS_ERROR', message: `不支持的运行时类型: ${body.type}` }, { status: 422 })
    }
    if (!Number.isInteger(body.major) || body.major <= 0) {
      return HttpResponse.json({ error: 'INVALID_REQUEST', message: '请求参数错误' }, { status: 400 })
    }
    const version = `${body.major}.0.0`
    const path = `/data/opt/runtimes/nodejs-${body.major}/node-v${version}-linux-x64/bin/node`
    const taskId = `task-runtime-install-${body.major}`
    // 幂等复用演示（同大版本已存在 → 200 + reused），先判重再落库，对齐真后端语义。
    const already = nodeRuntimes.list((r) => r.nodeId === nodeId && r.type === 'nodejs' && r.majorVersion === body.major)[0]
    const payload = { taskId, task: { taskId, kind: 'runtime_install', state: 'running' } }
    if (already) return HttpResponse.json({ ...payload, reused: true })
    nodeRuntimes.insert({
      nodeId,
      type: 'nodejs',
      name: `Node.js ${body.major}`,
      majorVersion: body.major,
      version,
      arch: body.arch || 'x64',
      path,
      managed: true,
      createdAt: NOW,
    })
    return HttpResponse.json(payload, { status: 202 })
  }),

  // 探测指定路径上的运行时（jdk / nodejs），对齐真后端 POST /nodes/:id/runtimes/probe。
  domainRoute('post', '/nodes/:id/runtimes/probe', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const nodeId = Number((info.params as { id: string }).id)
    const body = (await info.request.json()) as { type?: string; path?: string }
    const typ = (body.type ?? '').trim().toLowerCase()
    const rawPath = (body.path ?? '').trim()
    if (!typ || !rawPath) {
      return HttpResponse.json({ error: 'INVALID_REQUEST', message: '请求参数错误：type 与 path 不能为空' }, { status: 400 })
    }
    if (typ !== 'jdk' && typ !== 'nodejs') {
      return HttpResponse.json({ error: 'BUSINESS_ERROR', message: `不支持的运行时类型: ${typ}` }, { status: 422 })
    }
    const lower = rawPath.toLowerCase()
    if (lower.includes('invalid') || (typ === 'nodejs' && !lower.includes('node')) || (typ === 'jdk' && !lower.includes('jdk') && !lower.includes('java'))) {
      return HttpResponse.json({ valid: false, error: `该路径不是有效的 ${typ === 'jdk' ? 'JDK' : 'Node.js'}` })
    }
    if (typ === 'nodejs') {
      const m = rawPath.match(/(\d{2})/)
      const major = m ? Number(m[1]) : 22
      const alreadyRegistered = nodeRuntimes.list((r) => r.nodeId === nodeId && r.type === 'nodejs' && r.path === rawPath).length > 0
      return HttpResponse.json({
        valid: true,
        candidate: {
          type: 'nodejs',
          vendor: 'Node.js',
          version: `${major}.14.0`,
          majorVersion: major,
          arch: 'x64',
          path: rawPath,
          alreadyRegistered,
        },
      })
    }
    const alreadyRegistered = jdks.list((j) => j.nodeId === nodeId && j.path === rawPath).length > 0
    return HttpResponse.json({
      valid: true,
      candidate: {
        type: 'jdk',
        vendor: 'Temurin',
        version: '21.0.4+9',
        majorVersion: 21,
        arch: 'x64',
        path: rawPath,
        alreadyRegistered,
      },
    })
  }),

  // 删除：type 定位承载表（jdk → node-jdks，其它 → node-runtimes；托管 nodejs 语义=连文件，mock 仅删记录）。
  domainRoute('delete', '/nodes/:id/runtimes/:rid', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const rid = Number((info.params as { rid: string }).rid)
    const type = new URL(info.request.url).searchParams.get('type')
    if (!type) return HttpResponse.json({ error: 'INVALID_REQUEST', message: '缺少 type 查询参数' }, { status: 400 })
    if (type === 'jdk') {
      if (!jdks.get(rid)) return HttpResponse.json({ error: 'NOT_FOUND', message: '运行时不存在' }, { status: 404 })
      jdks.remove(rid)
    } else {
      if (!nodeRuntimes.get(rid)) return HttpResponse.json({ error: 'NOT_FOUND', message: '运行时不存在' }, { status: 404 })
      nodeRuntimes.remove(rid)
    }
    return HttpResponse.json({ message: '已删除' })
  }),

  /* ===================== 节点包管理器配置 ===================== */
  domainRoute('get', '/nodes/:id/pm-config', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    return HttpResponse.json({
      pm: 'npm',
      corepackAvailable: true,
      pmVersion: '10.8.2',
      nodeBin: '/data/opt/runtimes/nodejs-22/node-v22.17.0-linux-x64/bin/node',
      registries: [{ url: 'https://registry.npmmirror.com', scope: '' }],
    })
  }),
  domainRoute('put', '/nodes/:id/pm-config', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const body = (await info.request.json()) as { pm?: string; registries?: { url: string; scope?: string; token?: string }[] }
    return HttpResponse.json({
      pm: body.pm || 'npm',
      corepackAvailable: true,
      pmVersion: body.pm === 'pnpm' ? '9.1.0' : '10.8.2',
      nodeBin: '/data/opt/runtimes/nodejs-22/node-v22.17.0-linux-x64/bin/node',
      registries: (body.registries ?? []).map((r) => ({
        url: r.url,
        scope: r.scope ?? '',
        token: r.token ? '********' : '',
        tokenMasked: !!r.token,
      })),
    })
  }),

  /* ===================== 节点全局包管理 ===================== */
  // 有状态内存清单：装/卸联动列表；mineflayer 种子标可更新（升级入口可见）。
  domainRoute('get', '/nodes/:id/packages', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    return HttpResponse.json({ pm: 'npm', packages: globalPkgs.list().map((row) => ({ name: row.name, version: row.version, latest: row.latest })) })
  }),
  domainRoute('post', '/nodes/:id/packages', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const body = (await info.request.json()) as { name?: string; version?: string }
    if (!body.name) return HttpResponse.json({ error: 'INVALID_REQUEST', message: '缺少 name' }, { status: 400 })
    const existing = globalPkgs.list((p) => p.name === body.name)[0]
    const ver = body.version || '9.9.9'
    const taskId = `t-pkg-${body.name}`
    // 先判重再写入：同包同版本已在列表里 → 200 + reused；升级版本或新包 → 202。
    if (existing && existing.version === ver) {
      return HttpResponse.json({ taskId, reused: true })
    }
    if (existing) {
      globalPkgs.update(existing.id, { version: ver, latest: undefined })
    } else {
      globalPkgs.insert({ name: body.name, version: ver } as Omit<MockGlobalPackage, 'id'>)
    }
    return HttpResponse.json({ taskId }, { status: 202 })
  }),
  domainRoute('delete', '/nodes/:id/packages', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const name = new URL(info.request.url).searchParams.get('name')
    const hit = globalPkgs.list((p) => p.name === name)[0]
    if (!hit) return HttpResponse.json({ error: 'BUSINESS_ERROR', message: '包不存在' }, { status: 422 })
    globalPkgs.remove(hit.id)
    return HttpResponse.json({ message: '已卸载' })
  }),

  /* ===================== 节点制品缓存 ===================== */
  domainRoute('get', '/nodes/:id/artifact-cache', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    return HttpResponse.json({
      items: [
        {
          sha256: 'a'.repeat(64),
          name: 'paper-1.20.4',
          type: 'core',
          version: '1.20.4-496',
          size: 48234123,
          cachedAt: 1719561600,
          lastUsedAt: 1719565200,
        },
      ],
      totalBytes: 48234123,
      capBytes: artifactCacheCaps.get(Number(info.params.id)) ?? 0,
    })
  }),

  domainRoute('delete', '/nodes/:id/artifact-cache/:sha256', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    return new HttpResponse(null, { status: 204 })
  }),

  domainRoute('post', '/nodes/:id/artifact-cache/clear', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    return new HttpResponse(null, { status: 204 })
  }),

  domainRoute('put', '/nodes/:id/artifact-cache/cap', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const { capBytes } = (await info.request.json()) as { capBytes: number }
    const id = Number(info.params.id)
    artifactCacheCaps.set(id, capBytes)
    return HttpResponse.json({ items: [], totalBytes: 48234123, capBytes })
  }),

  /* ===================== 运行时与制品全局聚合 ===================== */
  domainRoute('get', '/runtime-assets/overview', (info) => {
    const denied = requirePlatformAdmin(info)
    if (denied) return denied
    const nodeRows = nodes.list()
    const jdkRows = jdks.list()
    const instanceRows = db<MockRuntimeInstanceRef>('instances').list()
    const jdkMatrix = jdkRows.map((j) => {
      const node = nodeRows.find((n) => n.id === j.nodeId)
      return {
        id: j.id,
        nodeId: j.nodeId,
        nodeName: node?.name ?? `#${j.nodeId}`,
        nodeOnline: node?.status === 1,
        vendor: j.vendor,
        majorVersion: j.majorVersion,
        version: j.version,
        arch: j.arch,
        path: j.path,
        managed: j.managed,
        instances: [] as { id: number; uuid: string; name: string; status: string; binding: 'direct' | 'major' }[],
        refCount: 0,
      }
    })
    const jdkById = new Map(jdkMatrix.map((j) => [j.id, j]))
    const jdkByNodeMajor = new Map(jdkMatrix.map((j) => [`${j.nodeId}:${j.majorVersion}`, j]))
    for (const inst of instanceRows) {
      const direct = inst.jdkId ? jdkById.get(inst.jdkId) : undefined
      const resolved = direct ?? jdkByNodeMajor.get(`${inst.nodeId}:${inst.javaMajorVersion ?? 0}`)
      if (!resolved) continue
      resolved.instances.push({
        id: inst.id,
        uuid: inst.uuid,
        name: inst.name,
        status: inst.status,
        binding: direct ? 'direct' : 'major',
      })
      resolved.refCount += 1
    }
    const assetRows = assets.list()
    const types: MockAsset['type'][] = ['core', 'plugin', 'image', 'video', 'archive', 'blob', 'client-file']
    const assetGroups = types
      .map((type) => {
        const items = assetRows.filter((a) => a.type === type)
        return {
          type,
          items,
          count: items.length,
          totalSize: items.reduce((s, a) => s + a.size, 0),
          referencedCount: items.filter((a) => a.refCount > 0).length,
          hotCount: items.filter((a) => a.storageState === 'hot').length,
          archivedCount: items.filter((a) => a.storageState === 'archived').length,
          externalCount: items.filter((a) => a.storageState === 'external').length,
          lostCount: items.filter((a) => a.storageState === 'lost').length,
        }
      })
      .filter((g) => g.count > 0)
    // 加性扩展：多运行时矩阵（jdk 行沿 jdkMatrix 映射 + node-runtimes 行引用恒空）。
    const runtimeMatrix = [
      ...jdkMatrix.map((j) => ({
        id: j.id,
        nodeId: j.nodeId,
        nodeName: j.nodeName,
        nodeOnline: j.nodeOnline,
        type: 'jdk',
        name: j.vendor,
        majorVersion: j.majorVersion,
        version: j.version,
        arch: j.arch,
        path: j.path,
        managed: j.managed,
        instances: j.instances,
        refCount: j.refCount,
      })),
      ...nodeRuntimes.list().map((r) => {
        const node = nodeRows.find((n) => n.id === r.nodeId)
        return {
          id: r.id,
          nodeId: r.nodeId,
          nodeName: node?.name ?? `#${r.nodeId}`,
          nodeOnline: node?.status === 1,
          type: r.type,
          name: r.name,
          majorVersion: r.majorVersion,
          version: r.version,
          arch: r.arch,
          path: r.path,
          managed: r.managed,
          instances: [],
          refCount: 0,
        }
      }),
    ]
    const syncRows = nodeRows.map((n) => ({
      nodeId: n.id,
      nodeName: n.name,
      online: n.status === 1,
      syncedAt: runtimeSyncs.list((s) => s.nodeId === n.id)[0]?.syncedAt ?? null,
    }))
    const syncTimes = syncRows.map((s) => s.syncedAt).filter((v): v is string => v !== null).sort()
    return HttpResponse.json({
      jdks: jdkMatrix,
      jdkSummary: {
        nodeCount: new Set(jdkRows.map((j) => j.nodeId)).size,
        jdkCount: jdkRows.length,
        referencedJdk: jdkMatrix.filter((j) => j.refCount > 0).length,
        instanceRefs: jdkMatrix.reduce((sum, j) => sum + j.refCount, 0),
      },
      assets: assetGroups,
      assetSummary: {
        assetCount: assetRows.length,
        totalSize: assetRows.reduce((s, a) => s + a.size, 0),
        referencedCount: assetRows.filter((a) => a.refCount > 0).length,
        hotCount: assetRows.filter((a) => a.storageState === 'hot').length,
        archivedCount: assetRows.filter((a) => a.storageState === 'archived').length,
        externalCount: assetRows.filter((a) => a.storageState === 'external').length,
        lostCount: assetRows.filter((a) => a.storageState === 'lost').length,
      },
      artifactChannels: [
        { id: 1, name: '本机存储', type: 'local' },
        { id: 2, name: 'rustfs-主渠道', type: 's3' },
      ],
      runtimes: runtimeMatrix,
      runtimeSyncs: syncRows,
      syncedAt: syncTimes.length > 0 ? syncTimes[syncTimes.length - 1] : null,
    })
  }),

  // 强制全节点库存同步：在线节点 syncedAt 前移，离线节点 ok=false 保留旧值（失败容忍显旧）。
  domainRoute('post', '/runtime-assets/refresh', (info) => {
    const denied = requirePlatformAdmin(info)
    if (denied) return denied
    const now = new Date().toISOString()
    const results = nodes.list().map((n) => {
      const rec = runtimeSyncs.list((s) => s.nodeId === n.id)[0]
      if (n.status === 1) {
        if (rec) runtimeSyncs.update(rec.id, { syncedAt: now })
        else runtimeSyncs.insert({ nodeId: n.id, syncedAt: now })
        return { nodeId: n.id, nodeName: n.name, ok: true, syncedAt: now }
      }
      return { nodeId: n.id, nodeName: n.name, ok: false, error: '节点未连接', syncedAt: rec?.syncedAt ?? null }
    })
    const okTimes = results.filter((r) => r.ok)
    return HttpResponse.json({ results, syncedAt: okTimes.length > 0 ? now : null })
  }),

  // 导入制品（：制品导入下载进度）——镜像后端 multipart 入库（POST /assets）。
  // 读上传文件 → 按类型插入一条制品，令 overview 联动出现（进度由前端 axios onUploadProgress 驱动）。
  domainRoute('post', '/assets', async (info) => {
    const denied = requirePlatformAdmin(info)
    if (denied) return denied
    const fields = await readMultipartFields(info.request)
    const type = String(fields.type || '') as MockAsset['type']
    const validTypes: MockAsset['type'][] = ['core', 'plugin', 'image', 'video', 'archive', 'blob', 'client-file']
    if (!validTypes.includes(type)) {
      return HttpResponse.json({ error: 'INVALID_TYPE', message: '非法的资产类型' }, { status: 400 })
    }
    if (!fields.filename) {
      return HttpResponse.json({ error: 'INVALID_REQUEST', message: '需提供上传文件' }, { status: 400 })
    }
    // 轻微延迟：模拟上传耗时，让前端进度反馈有可观测窗口（导入进度是本 endpoint 的核心体验）。
    await delay(30)
    const filename = fields.filename
    // 目录按摘要裁决同版冲突。不同文件必须得到各自的摘要，同内容重复上传则复用原资产。
    const digest = await crypto.subtle.digest('SHA-256', fields.bytes ?? new ArrayBuffer(0))
    const sha256 = Array.from(new Uint8Array(digest), (b) => b.toString(16).padStart(2, '0')).join('')
    const existing = assets.find((asset) => asset.type === type && asset.sha256 === sha256)
    if (existing) {
      assets.update(existing.id, { lastUsedAt: new Date().toISOString() })
      return HttpResponse.json(assets.get(existing.id) ?? existing, { status: 201 })
    }
    const created = assets.insert({
      type,
      name: fields.name || filename.replace(/\.[^.]+$/, ''),
      version: fields.version || '',
      filename,
      sha256,
      md5: 'imported'.padEnd(32, '0'),
      size: fields.size || 1024,
      contentType: fields.contentType || 'application/octet-stream',
      sourceUrl: '',
      metadata: '{}',
      storageState: 'hot',
      storageBackend: 'local',
      storageChannelId: 0,
      refCount: 0,
      relPath: `${type}/${filename}`,
      createdAt: NOW,
      lastUsedAt: NOW,
    })
    return HttpResponse.json(created, { status: 201 })
  }),

  domainRoute('delete', '/assets/:id', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number((info.params as { id: string }).id)
    const a = assets.get(id)
    if (!a) return HttpResponse.json({ error: 'NOT_FOUND', message: '制品不存在' }, { status: 404 })
    if (a.refCount > 0) {
      // 与真实后端同形状：占用统一报 ASSET_IN_USE 并用英文 reason 键区分保护来源。
      return HttpResponse.json({ error: 'ASSET_IN_USE', message: '制品被引用，无法删除', reason: 'REF_COUNT', count: a.refCount }, { status: 409 })
    }
    const count = catalogReferenceCount(id)
    if (count) return HttpResponse.json({ error: 'ASSET_IN_USE', reason: 'CATALOG_VERSION', count }, { status: 409 })
    assets.remove(id)
    return new HttpResponse(null, { status: 204 })
  }),

  /* ===================== 面板自更新 ===================== */
  domainRoute('get', '/self-update/check', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    return HttpResponse.json(buildCheckResult(true))
  }),

  domainRoute('post', '/self-update/check/refresh', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    return HttpResponse.json(buildCheckResult(false))
  }),

  domainRoute('get', '/self-update/worker-assets', (info) => {
    const denied = requirePlatformAdmin(info)
    if (denied) return denied
    return HttpResponse.json(workerAssets.list().map(toWorkerAssetInfo))
  }),

  domainRoute('post', '/self-update/worker-assets/cache', async (info) => {
    const denied = requirePlatformAdmin(info)
    if (denied) return denied
    const body = (await info.request.json()) as { os?: string; arch?: string }
    if (!body.os || !body.arch) {
      return HttpResponse.json({ error: 'INVALID_ARGUMENT', message: '平台参数不完整' }, { status: 400 })
    }
    return HttpResponse.json(toWorkerAssetInfo(cacheWorkerAsset(body.os, body.arch)))
  }),

  domainRoute('post', '/self-update/control-plane/upgrade', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const body = (await info.request.json().catch(() => ({}))) as { version?: string }
    const from = cp.currentVersion
    const to = body.version || FEED_LATEST
    cp.backupVersion = from
    cp.currentVersion = to
    return HttpResponse.json({ status: 'accepted', fromVersion: from, toVersion: to }, { status: 202 })
  }),

  domainRoute('post', '/self-update/control-plane/rollback', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const from = cp.currentVersion
    const to = cp.backupVersion || from
    cp.currentVersion = to
    return HttpResponse.json({ status: 'accepted', fromVersion: from, toVersion: to }, { status: 202 })
  }),

  domainRoute('post', '/self-update/nodes/:id/upgrade', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number((info.params as { id: string }).id)
    const n = nodes.get(id)
    if (!n) return HttpResponse.json({ error: 'NOT_FOUND', message: '节点不存在' }, { status: 404 })
    const body = (await info.request.json().catch(() => ({}))) as { version?: string }
    const from = n.workerVersion
    const to = body.version || FEED_LATEST
    nodes.update(id, { workerVersion: to, backupVersion: from })
    return HttpResponse.json({ status: 'accepted', nodeId: id, fromVersion: from, toVersion: to }, { status: 202 })
  }),

  domainRoute('post', '/self-update/nodes/:id/rollback', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number((info.params as { id: string }).id)
    const n = nodes.get(id)
    if (!n) return HttpResponse.json({ error: 'NOT_FOUND', message: '节点不存在' }, { status: 404 })
    const from = n.workerVersion
    const to = n.backupVersion || from
    nodes.update(id, { workerVersion: to })
    return HttpResponse.json({ status: 'accepted', nodeId: id, fromVersion: from, toVersion: to }, { status: 202 })
  }),

  domainRoute('post', '/self-update/nodes/upgrade-all', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const body = (await info.request.json().catch(() => ({}))) as {
      nodeIds?: number[]
      version?: string
      canarySize?: number
      batchSize?: number
      abortOnCanaryFailure?: boolean
    }
    const to = body.version || FEED_LATEST
    const targets = nodes
      .list((n) => n.status === 1)
      .filter((n) => !body.nodeIds || body.nodeIds.includes(n.id))
    // 金丝雀=第 1 批；剩余按 batchSize 分批（<=0=剩余一批）。mock 恒成功，故末态 phase=completed。
    const canarySize = Math.min(Math.max(0, body.canarySize ?? 0), targets.length)
    const batchSize = body.batchSize && body.batchSize > 0 ? body.batchSize : Math.max(1, targets.length - canarySize)
    const remaining = targets.length - canarySize
    const remainingBatches = remaining > 0 ? Math.ceil(remaining / batchSize) : 0
    const currentBatch = canarySize > 0 ? 1 + remainingBatches : Math.max(1, remainingBatches)
    rollout = {
      rolloutId: `rollout-${Date.now()}`,
      targetVersion: to,
      state: 'completed',
      startedAt: NOW,
      finishedAt: NOW,
      total: targets.length,
      succeeded: targets.length,
      failed: 0,
      pending: 0,
      nodes: targets.map((n) => {
        const from = n.workerVersion
        nodes.update(n.id, { workerVersion: to, backupVersion: from })
        return { nodeId: n.id, name: n.name, state: 'succeeded', fromVersion: from, toVersion: to, error: '', attempts: 1 }
      }),
      phase: 'completed',
      canarySize,
      batchSize: body.batchSize ?? 0,
      currentBatch,
    }
    return HttpResponse.json(rollout, { status: 202 })
  }),

  domainRoute('get', '/self-update/rollout', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    return HttpResponse.json(rollout)
  }),
]

/** 构建 check / refresh 响应。cached 区分缓存读取与 live 刷新。 */
function buildCheckResult(cached: boolean) {
  return {
    configured: true,
    latestVersion: FEED_LATEST,
    notes: '## 0.10.0\n- mock 更新说明',
    source: 'github:wcpe/JianManager@stable',
    controlPlane: {
      online: true,
      currentVersion: cp.currentVersion,
      os: 'linux',
      arch: 'amd64',
      updateAvailable: cp.currentVersion.replace(/^v/, '') !== FEED_LATEST.replace(/^v/, ''),
      artifactAvailable: true,
      backupVersion: cp.backupVersion,
    },
    nodes: nodes.list().map(componentStatusForNode),
    cached,
    checkedAt: NOW,
  }
}
