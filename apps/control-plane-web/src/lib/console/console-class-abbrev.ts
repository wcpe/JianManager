import { ansiPlainText } from './console-ansi'

/** 
 * 日志正文中的长 Java 类名智能缩写。
 *
 * 只改**显示文本**：原始 `raw` 与复制/导出仍保留完整日志，避免影响排障与日志检索。
 * 识别对象是方括号包裹的 FQCN（如 `[top.wcpe...waypoint.BukkitWaypointTransport]`）：
 * 保留简单类名、丢弃冗长包路径；简单类名过长时再做中段省略，完整类名经悬停提示与
 * 无障碍 title 暴露。
 */

/** 缩写在显示正文纯文本中的字符区间（供渲染层包悬停提示）。 */
export interface ClassAbbreviation {
  /** 显示正文纯文本中的起始下标（含左方括号）。 */
  start: number
  /** 显示正文纯文本中的结束下标（不含，含右方括号之后）。 */
  end: number
  /** 完整类名（不含方括号）。 */
  full: string
}

/** 缩写后的正文（保留 ANSI 转义序列，可直接继续交给 parseAnsi）。 */
export interface AbbreviatedBody {
  text: string
  abbreviations: readonly ClassAbbreviation[]
}

/** 达到该长度才缩写；低于此长度的 `[com.foo.Bar]` 保持原样，避免过度缩写。 */
const MIN_FQCN_LENGTH = 24
/** 简单类名可显示的最大长度，超出时保留首尾做中段省略。 */
const MAX_SIMPLE_LENGTH = 28

/** 方括号包裹、由点分隔的 Java 标识符链（至少两段）。 */
const BRACKET_FQCN = /\[([A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)+)\]/g

/** 从原串中提取所有转义序列（只保留 ESC 序列，用于替换区间后维持 SGR 状态）。 */
function extractEscapes(raw: string): string {
  let out = ''
  let i = 0
  while (i < raw.length) {
    if (raw.charCodeAt(i) !== 0x1b) {
      i++
      continue
    }
    const next = raw[i + 1]
    if (next === undefined) break
    if (next === '[') {
      let j = i + 2
      while (j < raw.length) {
        const code = raw.charCodeAt(j)
        if ((code >= 0x30 && code <= 0x3f) || (code >= 0x20 && code <= 0x2f)) {
          j++
          continue
        }
        break
      }
      if (j < raw.length) j++
      out += raw.slice(i, j)
      i = j
      continue
    }
    if (next === ']' || next === 'P' || next === 'X' || next === '^' || next === '_') {
      let j = i + 2
      while (j < raw.length) {
        if (raw.charCodeAt(j) === 0x07) {
          j++
          break
        }
        if (raw.charCodeAt(j) === 0x1b && raw[j + 1] === '\\') {
          j += 2
          break
        }
        j++
      }
      out += raw.slice(i, j)
      i = j
      continue
    }
    const nextCode = next.charCodeAt(0)
    if (nextCode >= 0x20 && nextCode <= 0x2f) {
      let j = i + 1
      while (j < raw.length && raw.charCodeAt(j) >= 0x20 && raw.charCodeAt(j) <= 0x2f) j++
      if (j < raw.length) j++
      out += raw.slice(i, j)
      i = j
      continue
    }
    out += raw.slice(i, Math.min(raw.length, i + 2))
    i += 2
  }
  return out
}

/** 简单类名过长时保留首尾、隐藏中段；仍保留足够辨识的前后缀。 */
function shortenSimpleName(simple: string): string {
  if (simple.length <= MAX_SIMPLE_LENGTH) return simple
  const head = simple.slice(0, 14)
  const tail = simple.slice(-10)
  return `${head}…${tail}`
}

/** 
 * 判断一个完整类名并返回缩写后的简单类名；不满足条件返回 null（调用方保持原样）。
 *
 * 保守规则：必须是合法 FQCN 且长度达到阈值；末段须以大写字母开头（Java 类约定），
 * 这样 `[some.package.path]` 之类的包路径/普通标签不会被误缩写。
 */
export function shortenFqcn(inner: string): string | null {
  if (inner.length < MIN_FQCN_LENGTH) return null
  const parts = inner.split('.')
  if (parts.length < 2) return null
  const simple = parts.at(-1)
  if (!simple) return null
  if (!/^[A-Z][\w$]*$/.test(simple)) return null
  const short = shortenSimpleName(simple)
  // 至少节省 8 个字符才有意义，短类名不动。
  if (inner.length + 2 - (short.length + 2) < 8) return null
  return short
}

/** 
 * 扫描正文并缩写所有长 FQCN 方括号标签，同时保持 ANSI 转义序列与样式状态。
 *
 * 返回 null 表示没有可缩写项，调用方无需保存 displayBody/abbreviations。
 */
export function abbreviateConsoleBody(raw: string): AbbreviatedBody | null {
  // 快路径：长类名标签必然同时含 `[` 与 `.`，避免对绝大多数普通行做逐字符扫描。
  if (!raw.includes('[') || !raw.includes('.')) return null
  const { plain, map } = ansiPlainText(raw)

  const edits: Array<{ start: number; end: number; replacement: string; full: string }> = []
  BRACKET_FQCN.lastIndex = 0
  let match: RegExpExecArray | null
  while ((match = BRACKET_FQCN.exec(plain)) !== null) {
    const inner = match[1]
    if (inner === undefined) continue
    const short = shortenFqcn(inner)
    if (!short) continue
    edits.push({
      start: match.index,
      end: match.index + match[0].length,
      replacement: `[${short}]`,
      full: inner,
    })
  }
  if (edits.length === 0) return null

  let out = ''
  let rawCursor = 0
  let plainCursor = 0
  let displayPlainLength = 0
  const abbreviations: ClassAbbreviation[] = []

  for (const edit of edits) {
    const rawStart = map[edit.start] ?? raw.length
    const rawEnd = edit.end < map.length ? (map[edit.end] ?? raw.length) : raw.length
    // 编辑前的原串：不仅含普通文本，也含紧贴在标签前的转义序列。
    const before = raw.slice(rawCursor, rawStart)
    out += before
    displayPlainLength += edit.start - plainCursor
    plainCursor = edit.start

    out += edit.replacement
    abbreviations.push({
      start: displayPlainLength,
      end: displayPlainLength + edit.replacement.length,
      full: edit.full,
    })
    displayPlainLength += edit.replacement.length

    // 被替换区间里的转义序列保留在缩写之后，避免颜色重置丢失导致后续整行染色。
    out += extractEscapes(raw.slice(rawStart, rawEnd))
    rawCursor = rawEnd
    plainCursor = edit.end
  }
  out += raw.slice(rawCursor)

  return { text: out, abbreviations }
}
