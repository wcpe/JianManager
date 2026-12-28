import { describe, expect, it } from 'vitest'

import { meetsContrast, parseColor, parseOklch, toHex, wcagContrast } from './color-contrast'

describe('颜色解析与转换', () => {
  it('解析 hex：#rgb 与 #rrggbb、大小写皆可', () => {
    expect(parseColor('#fff')).toEqual({ r: 255, g: 255, b: 255 })
    expect(parseColor('#158053')).toEqual({ r: 21, g: 128, b: 83 })
    expect(parseColor('#FFFFFF')).toEqual({ r: 255, g: 255, b: 255 })
    expect(parseColor('#12345')).toBeNull()
  })

  it('解析 oklch：L 支持小数与百分号，H 支持角度单位', () => {
    expect(parseOklch('oklch(0.704 0.123 183)')).toEqual({ l: 0.704, c: 0.123, h: 183 })
    const percent = parseOklch('oklch(70.4% 0.123 183)')
    expect(percent?.l).toBeCloseTo(0.704, 10)
    expect(percent?.c).toBeCloseTo(0.123, 10)
    expect(parseOklch('oklch(0.704 0.123 183deg)')?.h).toBeCloseTo(183, 10)
    // 百分号与小数写法必须解析出完全相同的 sRGB
    expect(parseColor('oklch(70.4% 0.123 183)')).toEqual(parseColor('oklch(0.704 0.123 183)'))
  })

  it('解析 rgb()：空格/逗号分隔与百分比分量', () => {
    expect(parseColor('rgb(20 184 166)')).toEqual({ r: 20, g: 184, b: 166 })
    expect(parseColor('rgb(20, 184, 166)')).toEqual({ r: 20, g: 184, b: 166 })
    expect(parseColor('rgb(100% 100% 100%)')).toEqual({ r: 255, g: 255, b: 255 })
    // --brand-shadow / --shadow-color 的裸分量写法
    expect(parseColor('20 184 166')).toEqual({ r: 20, g: 184, b: 166 })
  })

  it('带 alpha 的写法解析出不透明基色，alpha 被忽略（模块注释已声明该边界）', () => {
    expect(parseColor('rgba(255, 0, 0, 0.5)')).toEqual({ r: 255, g: 0, b: 0 })
    expect(parseColor('oklch(0.704 0.123 183 / 40%)')).toEqual(parseColor('oklch(0.704 0.123 183)'))
  })

  it('无法识别的写法返回 null，而不是硬猜', () => {
    expect(parseColor('color-mix(in srgb, var(--primary) 13%, var(--card))')).toBeNull()
    expect(parseColor('var(--primary)')).toBeNull()
    expect(parseColor('red')).toBeNull()
    expect(parseColor('0.375rem')).toBeNull()
    expect(parseColor('none')).toBeNull()
  })

  it('wcagContrast 命中 WCAG 2.x 参考值', () => {
    expect(wcagContrast('#000000', '#ffffff')).toBeCloseTo(21, 6)
    expect(wcagContrast('#ffffff', '#000000')).toBeCloseTo(21, 6)
    expect(wcagContrast('#7c86ff', '#7c86ff')).toBeCloseTo(1, 10)
    // 经典分界：同是中性灰，一深一浅跨在 4.5:1 两侧
    expect(wcagContrast('#767676', '#ffffff')).toBeCloseTo(4.54, 2)
    expect(wcagContrast('#777777', '#ffffff')).toBeCloseTo(4.48, 2)
  })

  it('OKLCH → sRGB 走标准转换：sRGB 原色往返一致', () => {
    // 参考 OKLCH 取自 OKLab 原始推导里的 sRGB 原色坐标（非本仓库代码生成），
    // 用它反向验证矩阵与 gamma 的正确性；8bit 量化允许 ±1 通道误差。
    const expectClose = (actual: string, expected: string) => {
      const a = parseColor(actual)
      const e = parseColor(expected)
      expect(a).not.toBeNull()
      expect(e).not.toBeNull()
      expect([a!.r - e!.r, a!.g - e!.g, a!.b - e!.b].map(Math.abs)).toEqual([0, 0, 0])
    }

    expect(toHex('oklch(1 0 0)')).toBe('#ffffff')
    expect(toHex('oklch(0 0 0)')).toBe('#000000')
    expectClose('oklch(0.627955 0.257683 29.234)', '#ff0000')
    expectClose('oklch(0.86644 0.294827 142.495)', '#00ff00')
    expectClose('oklch(0.452014 0.313214 264.052)', '#0000ff')
    // 中性灰：OKLab 的 L=0.6 对应 sRGB 中灰
    expectClose('oklch(0.6 0 0)', '#808080')
  })

  it('未解析成功的值不会被静默算成 NaN', () => {
    // 样例由 `color-mix(...)` 换成 `hsl(...)`：前者已纳入解析范围（暗色 token 的
    // weak/ink/line 大量用它，不支持则那些对比度对无法校验，见 parseColorMix 的说明）。
    // 本用例守的契约不变——**仍不在支持范围内的写法必须显式抛错，而不是算出 NaN**。
    expect(() => wcagContrast('hsl(120 50% 50%)', '#ffffff')).toThrow(/无法解析颜色值/)
  })
})

it('对比度按阈值判定，边界值达标', () => {
  expect(meetsContrast('#000', '#fff', 21)).toBe(true)
  expect(meetsContrast('#777', '#fff', 4.5)).toBe(false)
})
