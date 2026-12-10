/**
 * @file packages/ui 进包边界守门测试（FR-585 / ADR-103）。
 *
 * ADR-103 红线：packages/ui 只装无业务语义的展示原语，禁止 import 应用层
 * （@/api、@/lib、@/components）与业务耦合运行时（react-router、@tanstack/react-query、sonner）。
 * 历史教训：曾把 299 个业务视图+231 个业务 lib 迁进包又全部退回——边界必须测试实证，不靠人审。
 *
 * 形态：静态扫描 src 下全部源码（.ts/.tsx，不含测试自身），逐文件断言 import 来源合法。
 */
import { describe, expect, it } from 'vitest'
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'

const SRC_ROOT = fileURLToPath(new URL('..', import.meta.url))

/** 业务耦合运行时：出现即违规（无论 import 路径形态）。 */
const BANNED_RUNTIME_PATTERNS: ReadonlyArray<[RegExp, string]> = [
  [/from\s+['"]react-router(-dom)?['"]/, 'react-router 属应用路由层'],
  [/from\s+['"]@tanstack\/react-query['"]/, 'react-query 属应用数据层'],
  [/from\s+['"]sonner['"]/, 'sonner 属应用通知层'],
  [/from\s+['"]@\/api(\/|['"])/, '@/api 属应用层别名'],
  [/from\s+['"]@\/lib(\/|['"])/, '@/lib 属应用层别名'],
  [/from\s+['"]@\/components(\/|['"])/, '@/components 属应用层别名'],
]

/** 跨出包根的相对 import（../../.. 逃逸出 src 即违规），app 源码以相对路径混入同样禁止。 */
const ESCAPE_PATTERN = /from\s+['"](\.{2}\/){3,}/

/** 扫描前剥掉注释：文档示例里的色值（如 `#36d58a 82%`）是说明文字不是用色；字符串内容保留。 */
function stripComments(text: string): string {
  return text.replace(/\/\*[\s\S]*?\*\//g, '').replace(/\/\/[^\n]*/g, '')
}

function collectSources(dir: string): string[] {
  const entries = readdirSync(dir)
  const files: string[] = []
  for (const entry of entries) {
    const full = join(dir, entry)
    if (statSync(full).isDirectory()) {
      files.push(...collectSources(full))
    } else if (/\.(ts|tsx)$/.test(entry) && !entry.endsWith('.test.ts') && !entry.endsWith('.test.tsx')) {
      files.push(full)
    }
  }
  return files
}

describe('packages/ui 进包边界守门（ADR-103）', () => {
  const sources = collectSources(SRC_ROOT)

  it('扫描面非空（防守卫本身失效）', () => {
    expect(sources.length).toBeGreaterThan(50)
  })

  it('源码无业务耦合 import', () => {
    const violations: string[] = []
    for (const file of sources) {
      const text = readFileSync(file, 'utf-8')
      for (const [pattern, reason] of BANNED_RUNTIME_PATTERNS) {
        if (pattern.test(text)) {
          violations.push(`${relative(SRC_ROOT, file)}: ${reason}`)
        }
      }
      if (ESCAPE_PATTERN.test(text)) {
        violations.push(`${relative(SRC_ROOT, file)}: 相对路径逃逸出包`)
      }
    }
    expect(violations, violations.join('\n')).toEqual([])
  })

  it('源码无硬编码色值（token 统一守门）', () => {
    const violations: string[] = []
    const hexPattern = /#[0-9a-fA-F]{6}\b|#[0-9a-fA-F]{3}\b/
    for (const file of sources) {
      // SVG/图表测试夹具除外：charts 内颜色必须走 CSS 变量/token
      const text = stripComments(readFileSync(file, 'utf-8'))
      if (hexPattern.test(text)) {
        violations.push(relative(SRC_ROOT, file))
      }
    }
    expect(violations, violations.join('\n')).toEqual([])
  })

  it('源码无原生调色板类（red-500/blue-600 等，须走语义 token）', () => {
    const violations: string[] = []
    const palettePattern = /\b(bg|text|border|ring|fill|stroke)-(red|blue|green|yellow|gray|slate|zinc|orange|purple|pink|indigo|amber|cyan|emerald|rose|violet|fuchsia|lime|teal|sky|stone|neutral)-[0-9]{2,3}\b/
    for (const file of sources) {
      const text = stripComments(readFileSync(file, 'utf-8'))
      if (palettePattern.test(text)) {
        violations.push(relative(SRC_ROOT, file))
      }
    }
    expect(violations, violations.join('\n')).toEqual([])
  })
})
