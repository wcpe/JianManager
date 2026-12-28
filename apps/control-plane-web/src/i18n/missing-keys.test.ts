import { createInstance } from 'i18next'
import { describe, expect, it } from 'vitest'

import { LOG_FIELD_EXPLORER_LOCALES } from '../components/logs/log-field-explorer-locale-data'
import en from './en.json'
import zh from './zh.json'

function flattenKeys(obj: Record<string, unknown>, prefix = ''): Set<string> {
  const out = new Set<string>()
  for (const [k, v] of Object.entries(obj)) {
    const path = prefix ? `${prefix}.${k}` : k
    if (v && typeof v === 'object') {
      for (const p of flattenKeys(v as Record<string, unknown>, path)) out.add(p)
    } else {
      out.add(path)
    }
  }
  return out
}

describe('i18n 语言包完整性', () => {
  it('全局与字段探索器的中英文键一一对应', () => {
    expect(flattenKeys(zh)).toEqual(flattenKeys(en))
    expect(flattenKeys(LOG_FIELD_EXPLORER_LOCALES.zh)).toEqual(
      flattenKeys(LOG_FIELD_EXPLORER_LOCALES.en),
    )
  })

  it.each([
    ['zh', '移除「alpha」', '打开「alpha」的实例详情', '还有 3 个选项'],
    ['en', 'Remove "alpha"', 'Open instance detail for alpha', '3 more options'],
  ])('使用实际翻译器渲染 %s 的按钮名称和剩余数量', async (lng, remove, open, more) => {
    const i18n = createInstance()
    await i18n.init({
      lng,
      fallbackLng: false,
      resources: { zh: { translation: zh }, en: { translation: en } },
    })
    expect(i18n.t('assistant.chipRemove', { label: 'alpha' })).toBe(remove)
    expect(i18n.t('assistant.chipOpenInstance', { label: 'alpha' })).toBe(open)
    expect(i18n.t('combobox.moreOptions', { count: 3 })).toBe(more)
  })
})

describe('i18n 占位符一致性（真机暴露过的缺陷）', () => {
  /**
   * 语言包里**存在**某个键，不代表它的占位符与调用方一致。
   *
   * 真实缺陷：`assistant.chipRemove` 的值曾是常量「移除上下文」（不含 `{{label}}`），
   * 而代码写的是 `t('assistant.chipRemove', '移除「{{label}}」', { label })`。
   * i18next 会静默忽略多余的插值参数，于是三枚芯片的移除按钮可访问名完全相同，
   * 屏幕阅读器与 `getByLabelText` 都分不清要移除哪一个。
   *
   * 缺键门禁查不出这类问题（键确实存在），所以必须单独断言占位符集合一致：
   * zh 与 en 的占位符必须**完全相同**，否则切语言会丢值或多出字面量 `{{x}}`。
   */
  const placeholderOf = (v: unknown): string[] => {
    if (typeof v !== 'string') return []
    return [...v.matchAll(/\{\{(\w+)\}\}/g)].map((m) => m[1]).sort()
  }

  const flatten = (obj: Record<string, unknown>, prefix = ''): Array<[string, unknown]> => {
    const out: Array<[string, unknown]> = []
    for (const [k, v] of Object.entries(obj)) {
      const key = prefix ? `${prefix}.${k}` : k
      if (v && typeof v === 'object' && !Array.isArray(v)) out.push(...flatten(v as Record<string, unknown>, key))
      else out.push([key, v])
    }
    return out
  }

  it('zh 与 en 同一键的占位符集合必须一致', () => {
    const zhFlat = new Map(flatten(zh as Record<string, unknown>))
    const mismatched: string[] = []
    for (const [key, enVal] of flatten(en as Record<string, unknown>)) {
      if (!zhFlat.has(key)) continue // 缺键由上面的门禁负责
      const a = placeholderOf(zhFlat.get(key))
      const b = placeholderOf(enVal)
      if (a.join(',') !== b.join(',')) {
        mismatched.push(`${key}: zh=[${a}] en=[${b}]`)
      }
    }
    expect(mismatched).toEqual([])
  })
})
