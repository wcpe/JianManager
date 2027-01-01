/** 
 * 实例标签的协议常量与纯编辑逻辑。
 *
 * 环境维度复用 Tags 字段、以 `env:` 前缀写入——该前缀与后端 `model.EnvTagPrefix` 一致，
 * 是**跨端协议**而非展示细节；`region:` / `zone:` 同理与后端 beacon 同步约定一致。
 * 保留前缀由本模块统一声明，`instance-grouping.ts` 再导出，保持单一真源。
 */

/** 环境标签前缀（`env:prod`）。 */
export const ENV_TAG_PREFIX = 'env:'
/** 大区标签前缀（`region:r1`），与后端 model/beacon_sync.go 一致。 */
export const REGION_TAG_PREFIX = 'region:'
/** 小区标签前缀（`zone:z1`），与后端 model/beacon_sync.go 一致。 */
export const ZONE_TAG_PREFIX = 'zone:'

/** 自由标签编辑时需原样保留的维度前缀（环境由弹窗的独立选择器接管）。 */
export const LOCKED_TAG_PREFIXES = [
  REGION_TAG_PREFIX, ZONE_TAG_PREFIX, 'environment:', 'namespace:', 'platform:', 'role:', 'deployment:', 'purpose:',
] as const

/** 全部保留维度前缀：编辑标签时不允许被自由标签编辑抹掉。 */
export const RESERVED_TAG_PREFIXES = [ENV_TAG_PREFIX, ...LOCKED_TAG_PREFIXES] as const

function prefixOf(tag: string) {
  return tag.trim().toLowerCase().replace(/\s+:/, ':')
}

export function hasRouteBinding(tags: readonly string[]): boolean {
  return tags.some((tag) => /^(environment|namespace):/.test(prefixOf(tag)))
}

/** 受控标签不能交给自由标签编辑器。 */
export function isLockedTag(tag: string): boolean {
  return LOCKED_TAG_PREFIXES.some((prefix) => prefixOf(tag).startsWith(prefix))
}

/** 是否为保留维度标签（env:/region:/zone:）。 */
export function isReservedTag(tag: string): boolean {
  return RESERVED_TAG_PREFIXES.some((prefix) => prefixOf(tag).startsWith(prefix))
}

/** 标签分区结果：环境值、保留维度标签、自由标签。 */
export interface PartitionedInstanceTags {
  /** 环境值（已去掉 `env:` 前缀）；无则为空串。 */
  env: string
  /** `region:` / `zone:` 等保留维度标签（原样保留，不进入自由编辑）。 */
  locked: string[]
  /** 可自由编辑的标签（已剔除 env:/region:/zone:）。 */
  free: string[]
}

/**
 * 把原始标签集合拆成三部分（纯函数）。
 * 输入保持数组顺序，重复项只保留首次出现；非字符串与空白项被忽略。
 */
export function partitionInstanceTags(tags: readonly string[]): PartitionedInstanceTags {
  let env = ''
  const locked: string[] = []
  const free: string[] = []
  const seen = new Set<string>()
  for (const raw of tags) {
    const tag = typeof raw === 'string' ? raw.trim() : ''
    if (!tag) continue
    if (tag.startsWith(ENV_TAG_PREFIX)) {
      if (!env) env = tag.slice(ENV_TAG_PREFIX.length).trim()
      continue
    }
    if (isLockedTag(tag)) {
      if (!seen.has(tag)) {
        seen.add(tag)
        locked.push(tag)
      }
      continue
    }
    if (!seen.has(tag)) {
      seen.add(tag)
      free.push(tag)
    }
  }
  return { env, locked, free }
}

/**
 * 把三部分重新拼成标签数组（纯函数）：环境在前、保留标签其次、自由标签随后，去重。
 */
export function composeInstanceTags(parts: {
  env?: string
  locked?: readonly string[]
  free: readonly string[]
}): string[] {
  const out: string[] = []
  const seen = new Set<string>()
  const add = (raw: string) => {
    const tag = typeof raw === 'string' ? raw.trim() : ''
    if (!tag || seen.has(tag)) return
    seen.add(tag)
    out.push(tag)
  }
  const env = parts.env?.trim()
  if (env) add(`${ENV_TAG_PREFIX}${env}`)
  for (const tag of parts.locked ?? []) add(tag)
  for (const tag of parts.free) add(tag)
  return out
}

/** 交给标签编辑器的输入：保留 `env:` 与自由标签，剔除 `region:`/`zone:`（避免被误删）。 */
export function editableTagsOf(tags: readonly string[]): string[] {
  const { env, free } = partitionInstanceTags(tags)
  return composeInstanceTags({ env, free })
}

/** 保留维度标签（region:/zone:），供标签弹窗只读展示。 */
export function lockedTagsOf(tags: readonly string[]): string[] {
  return partitionInstanceTags(tags).locked
}

/**
 * 把编辑器回传的标签合并回原标签（纯函数）。
 * 原标签中的 `region:` / `zone:` 始终原样保留；环境与自由标签以编辑结果为准。
 */
export function mergeEditedTags(originalTags: readonly string[], editedTags: readonly string[]): string[] {
  const original = partitionInstanceTags(originalTags)
  const edited = partitionInstanceTags(editedTags)
  if (hasRouteBinding(original.locked)) {
    return [...originalTags.filter(isReservedTag), ...edited.free]
  }
  return composeInstanceTags({ env: edited.env, locked: original.locked, free: edited.free })
}
