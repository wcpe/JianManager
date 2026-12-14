/**
 * BungeeCord IP 转发（ip_forward）握手注入。
 *
 * ## 为什么需要它
 * 代理开启 `ip_forward: true` 后，后端服只接受「握手时携带转发数据」的连接：
 * 转发数据放在 set_protocol 包的 serverHost 末尾，形如
 * `原始host\0真实IP\0玩家UUID\0properties JSON`。
 * 缺少它时后端服立刻断开并回
 * `If you wish to use IP forwarding, please enable it in your BungeeCord config as well!`。
 *
 * mineflayer / node-minecraft-protocol 默认不构造这段数据，于是 Bot 连上代理后
 * 会被静默踢掉——现场表现是 status=connected 紧接 disconnected，两端日志都不留原因。
 *
 * ## 为什么这样注入而不是改依赖
 * nmp 的 `src/client/setProtocol.js` 里已经预留了 `client.tagHost`：
 * `let taggedHost = options.host; if (client.tagHost) taggedHost += client.tagHost`。
 * 这是上游为此场景留下的官方接缝，改它不需要 fork 依赖，也不会在下次升级依赖时丢失。
 *
 * ## 时序为什么必须用 wait_connect
 * `client.tagHost` 必须在 set_protocol 包写出**之前**赋值。若先 createClient 再赋值，
 * 握手可能已经发出。nmp 自带 `wait_connect` 开关：置 true 时 setProtocol 会等到
 * `connect_allowed` 事件才继续，于是顺序变成「建 client → 设 tagHost → 触发 connect_allowed」，
 * 赋值一定早于握手。
 */
import { createHash } from 'node:crypto'
import type { BungeeForwardConfig } from './types.js'

/** 代理端对 serverHost 长度的硬上限（BC 自身按 255 截断），超长会被直接断开。 */
const MAX_HOST_LENGTH = 255

/**
 * 按 Minecraft 离线模式规则派生玩家 UUID：`md5("OfflinePlayer:" + name)`，
 * 并把第 7 字节改成 version 3、第 9 字节改成 RFC4122 variant。
 *
 * 必须与服务端算法逐位一致，否则 BC 透传给后端服的身份与登录名对不上，
 * 表现为「连上但被踢」或玩家数据落到另一个 UUID 名下。
 */
export function offlineUuidOf(username: string): string {
  const digest = createHash('md5').update(`OfflinePlayer:${username}`, 'utf8').digest()
  const bytes = Uint8Array.from(digest)
  bytes[6] = (bytes[6] & 0x0f) | 0x30
  bytes[8] = (bytes[8] & 0x3f) | 0x80
  const hex = Buffer.from(bytes).toString('hex')
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`
}

/**
 * 构造要拼到 serverHost 后面的转发串（含前导 \0）。
 *
 * 格式严格按 BungeeCord 的 `InitialHandler` 解析顺序：
 * `<真实IP>\0<UUID>\0<properties JSON>`，其中 **UUID 必须是不带横线的 32 位十六进制**
 * （BC 侧 `UUID.fromString` 之前会先做去横线处理，但握手阶段是按长度切分字段的，
 * 带横线的 36 字符会让 properties 字段错位，表现为连上即 `socketClosed`）。
 *
 * @param cfg 代理转发配置
 * @param username 玩家名；BC 用它作为 UUID 的兜底来源
 * @param uuid 玩家 UUID（可带横线，本函数负责去掉）
 * @param properties 皮肤等属性 JSON；离线 Bot 传空数组即可
 */
export function buildBungeeTagHost(
  cfg: BungeeForwardConfig,
  username: string,
  uuid: string,
  properties = '[]'
): string {
  const address = cfg.address && cfg.address.trim() !== '' ? cfg.address.trim() : '127.0.0.1'
  // BC 只认无横线的 32 位形式，见上。
  const compactUuid = uuid.replace(/-/g, '')
  const tag = '\0' + address + '\0' + compactUuid + '\0' + properties
  // BC 会按 255 截断整个 host 串；超长会导致转发数据被切断而不是报错，故这里提前判失败，
  // 让问题在「创建 Bot」时以明确原因暴露，而不是变成连上又被踢的无声故障。
  const total = cfg.server.length + tag.length
  if (total > MAX_HOST_LENGTH) {
    throw new Error(
      `BungeeCord 转发串超长（${total} > ${MAX_HOST_LENGTH}）：server=${cfg.server} 玩家=${username}。` +
        '请缩短服务器名或改用不带 properties 的转发形式。'
    )
  }
  return tag
}

/**
 * 把一个已创建但尚未握手的 nmp client 绑定到 BungeeCord 转发目标。
 *
 * 调用方必须保证 client 以 `wait_connect: true` 创建，否则握手可能已发出。
 *
 * @returns 触发握手的回调；调用方应在 mineflayer 挂好监听后调用它
 */
export function applyBungeeForward(
  client: { tagHost?: string; wait_connect?: boolean; emit: (event: string) => void },
  cfg: BungeeForwardConfig,
  username: string,
  uuid: string,
  properties = '[]'
): () => void {
  client.tagHost = buildBungeeTagHost(cfg, username, uuid, properties)
  return () => {
    // 与 nmp autoVersion 的收尾口径一致：先放行再清开关，
    // 否则 setProtocol 会重复等待一个已经过去的事件。
    client.emit('connect_allowed')
    client.wait_connect = false
  }
}
