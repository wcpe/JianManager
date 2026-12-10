/**
 * JVM 启动命令的结构化解析与重建（纯函数，无 React 依赖）。
 *
 * 覆盖主流形态：`java [JVM 标志...] -jar <file> [程序参数...]`。
 * 设计原则**无损往返**：解析不出的形态（非 java、无 -jar、多重 java 命令链）
 * 整体返回 undefined，由 UI 回退原始文本编辑，绝不吞掉用户手写的任何 token。
 */

/** 支持的 GC 算法（值是 -XX:+UseXxx 的 Xxx 部分；空串=未显式指定）。 */
export const JVM_GC_OPTIONS = ['', 'G1GC', 'ZGC', 'ShenandoahGC', 'ParallelGC', 'SerialGC'] as const

export interface JvmCommandParts {
  /** java 可执行（首个 token，如 java / /usr/bin/java）。 */
  javaBin: string
  /** 初始堆（Xms）原始值，如 512M / 2G；空串=未指定。 */
  xms: string
  /** 最大堆（Xmx）原始值；空串=未指定。 */
  xmx: string
  /** GC 算法（-XX:+UseXxx 的 Xxx）；空串=未显式指定。 */
  gc: string
  /** 其余 JVM 标志（保序，空格连接；含 -D/-XX/-ea 等除 Xms/Xmx/GC 外全部）。 */
  extraFlags: string
  /** -jar 的目标文件。 */
  jarFile: string
  /** jar 之后的程序参数（原样连接）。 */
  programArgs: string
}

/** 内存值拆分为数字+单位（如 "2G" → { amount: "2", unit: "G" }）；无法解析时 amount 原样、unit 为空。 */
export function splitMemSpec(spec: string): { amount: string; unit: string } {
  const m = /^(\d+(?:\.\d+)?)([kKmMgG]?)[bB]?$/.exec(spec.trim())
  if (!m) return { amount: spec, unit: '' }
  return { amount: m[1] ?? spec, unit: (m[2] ?? '').toUpperCase() }
}

/** 数字+单位合成内存值；amount 为空返回空串（未指定）。 */
export function joinMemSpec(amount: string, unit: string): string {
  const a = amount.trim()
  if (!a) return ''
  return `${a}${unit}`
}

const GC_FLAG = /^-XX:\+Use(\w+GC)$/

/**
 * 解析 java 启动命令。token 化按空白切分（不处理引号——MC 服务端命令几乎不带引号，
 * 带引号的命令解析结果可能与原串不等，此时调用方应比对重建结果决定是否回退原始编辑）。
 *
 * 返回 undefined 的形态：首个 token 不是 java、没有 -jar、-jar 后无文件。
 */
export function parseJvmCommand(command: string): JvmCommandParts | undefined {
  const tokens = command.trim().split(/\s+/).filter((tk) => tk.length > 0)
  if (tokens.length < 3) return undefined
  const javaBin = tokens[0] ?? ''
  // java 可执行判定：java / java.exe / 任意路径收尾的 java（/usr/bin/java、C:\jdk\bin>java.exe）。
  if (!/(^|[/\\])java(\.exe)?$/i.test(javaBin)) return undefined
  const jarIdx = tokens.indexOf('-jar')
  if (jarIdx < 1 || jarIdx + 1 >= tokens.length) return undefined

  let xms = ''
  let xmx = ''
  let gc = ''
  const extra: string[] = []
  // -jar 之前的 token 全部是 JVM 标志位（java 语义如此）；Xms/Xmx/GC 提出单独编辑，其余保序。
  for (const tk of tokens.slice(1, jarIdx)) {
    if (tk.startsWith('-Xms')) {
      xms = tk.slice(4)
    } else if (tk.startsWith('-Xmx')) {
      xmx = tk.slice(4)
    } else {
      const gcMatch = GC_FLAG.exec(tk)
      if (gcMatch) gc = gcMatch[1] ?? ''
      else extra.push(tk)
    }
  }
  return {
    javaBin,
    xms,
    xmx,
    gc,
    extraFlags: extra.join(' '),
    jarFile: tokens[jarIdx + 1] ?? '',
    programArgs: tokens.slice(jarIdx + 2).join(' '),
  }
}

/** 由结构化字段重建命令字符串（字段缺省时对应段省略，多余空白不产出）。 */
export function buildJvmCommand(parts: JvmCommandParts): string {
  const tokens: string[] = [parts.javaBin]
  if (parts.xms) tokens.push(`-Xms${parts.xms}`)
  if (parts.xmx) tokens.push(`-Xmx${parts.xmx}`)
  if (parts.gc) tokens.push(`-XX:+Use${parts.gc}`)
  if (parts.extraFlags.trim()) tokens.push(...parts.extraFlags.trim().split(/\s+/))
  tokens.push('-jar', parts.jarFile)
  if (parts.programArgs.trim()) tokens.push(...parts.programArgs.trim().split(/\s+/))
  return tokens.join(' ')
}

/** 命令是否可被结构化编辑无损承接：解析后重建与原串逐字相等（normalize 空白）。 */
export function canLosslesslyEdit(command: string): boolean {
  const parts = parseJvmCommand(command)
  if (!parts) return false
  return buildJvmCommand(parts) === command.trim().split(/\s+/).join(' ')
}
