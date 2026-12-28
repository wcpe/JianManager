import { test, expect, type Locator } from '@playwright/test'
import { login, waitForMockReady } from './helpers'
import { colorThemeAttr, COLOR_THEMES } from '@jianmanager/ui/lib/theme'
import { wcagContrast } from '@jianmanager/ui/lib/color-contrast'
import { motionDuration } from '@jianmanager/ui/lib/motion-tokens'

interface ContrastPair {
  fg: string
  bg: string
  minRatio: number
  usage: string
}

/** 阈值取自 WCAG 2.x：正文 4.5:1（AA 常规文本），状态徽章这类大字/图形降到 3:1（AA 非文本）。 */
const CONTRAST_PAIRS: ContrastPair[] = [
  { fg: '--foreground', bg: '--background', minRatio: 4.5, usage: '正文' },
  { fg: '--card-foreground', bg: '--card', minRatio: 4.5, usage: '卡片正文' },
  { fg: '--popover-foreground', bg: '--popover', minRatio: 4.5, usage: '浮层正文' },
  { fg: '--primary-foreground', bg: '--primary', minRatio: 4.5, usage: '按钮文字（最易失守的一对）' },
  { fg: '--secondary-foreground', bg: '--secondary', minRatio: 4.5, usage: '次要按钮' },
  { fg: '--accent-foreground', bg: '--accent', minRatio: 4.5, usage: '淡色块文字' },
  { fg: '--muted-foreground', bg: '--background', minRatio: 3, usage: '次要说明文字' },
  { fg: '--status-success-foreground', bg: '--status-success', minRatio: 3, usage: '成功徽章' },
  { fg: '--status-danger-foreground', bg: '--status-danger', minRatio: 3, usage: '危险徽章' },
  { fg: '--status-warning-foreground', bg: '--status-warning', minRatio: 3, usage: '警告徽章' },
  { fg: '--status-info-foreground', bg: '--status-info', minRatio: 3, usage: '信息徽章' },
  { fg: '--success-ink', bg: '--success-weak', minRatio: 3, usage: '成功徽章（柔和底）' },
  { fg: '--danger-ink', bg: '--danger-weak', minRatio: 3, usage: '危险徽章（柔和底）' },
  { fg: '--warning-ink', bg: '--warning-weak', minRatio: 3, usage: '警告徽章（柔和底）' },
  { fg: '--info-ink', bg: '--info-weak', minRatio: 3, usage: '信息徽章（柔和底）' },
]

const STRUCTURAL_TOKENS = [
  '--background',
  '--foreground',
  '--card',
  '--card-foreground',
  '--popover',
  '--popover-foreground',
  '--secondary',
  '--secondary-foreground',
  '--muted',
  '--muted-foreground',
  '--border',
  '--input',
]

/** 品牌 7 变量：决定主操作与晕染色。主题块不再直接声明它们——由种子派生。 */
const BRAND_TOKENS = [
  '--primary',
  '--primary-foreground',
  '--accent',
  '--accent-foreground',
  '--ring',
  '--brand-shadow',
  '--chart-1',
]

const THEME_SEEDS = ['--seed-brand', '--seed-on-brand', '--seed-brand-rgb', '--seed-hue', '--seed-chroma']

test('主题亮暗两态的有效配色、语义令牌与动效', async ({ page }) => {
  test.setTimeout(120_000)
  await page.goto('/login')
  await waitForMockReady(page)
  await expect(page.getByLabel('用户名', { exact: true })).toBeVisible()
  const names = [...new Set(CONTRAST_PAIRS.flatMap(({ fg, bg }) => [fg, bg]))]
  const required = [...STRUCTURAL_TOKENS, ...BRAND_TOKENS, ...THEME_SEEDS, ...names]
  const themes = COLOR_THEMES.map((name) => ({ name, attr: colorThemeAttr(name) }))

  // 让浏览器做层叠、变量解析、色域转换。整个矩阵只跨一次浏览器边界。
  const samples = await page.evaluate(({ themes, names, required }) => {
    const root = document.documentElement
    const probe = document.createElement('div')
    probe.style.cssText = 'position:fixed;visibility:hidden;transition:none'
    document.body.append(probe)
    const canvas = document.createElement('canvas')
    canvas.width = canvas.height = 1
    const ctx = canvas.getContext('2d', { willReadFrequently: true })!
    return themes.flatMap(({ name, attr }) => [false, true].map((dark) => {
      if (attr) root.dataset.theme = attr
      else delete root.dataset.theme
      root.classList.toggle('dark', dark)
      const style = getComputedStyle(root)
      // 默认主题直接提供 --brand-shadow 的回退三元组，其他主题覆盖种子。
      const missing = required.filter((key) =>
        (attr || key !== '--seed-brand-rgb') && !style.getPropertyValue(key).trim(),
      )
      const colors = Object.fromEntries(names.map((key) => {
        probe.style.backgroundColor = 'var(' + key + ')'
        ctx.clearRect(0, 0, 1, 1)
        ctx.fillStyle = getComputedStyle(probe).backgroundColor
        ctx.fillRect(0, 0, 1, 1)
        const [r, g, b, a] = ctx.getImageData(0, 0, 1, 1).data
        if (r === undefined || g === undefined || b === undefined) throw new Error('无法读取颜色 ' + key)
        if (a !== 255) missing.push(key)
        return [key, { r, g, b }]
      }))
      const duration = (key: string) => {
        const value = style.getPropertyValue('--motion-duration-' + key).trim()
        return Number.parseFloat(value) / (value.endsWith('ms') ? 1000 : 1)
      }
      return {
        name, dark, colors, missing,
        times: { fast: duration('fast'), normal: duration('normal'), slow: duration('slow'), route: duration('route') },
      }
    }))
  }, { themes, names, required })

  expect(samples).toHaveLength(COLOR_THEMES.length * 2)
  for (const sample of samples) {
    const label = sample.name + (sample.dark ? ' 深色' : ' 浅色')
    expect.soft(sample.missing, label).toEqual([])
    expect.soft(sample.times, label).toEqual(motionDuration)
    for (const { fg, bg, minRatio, usage } of CONTRAST_PAIRS) {
      const foreground = sample.colors[fg]
      const background = sample.colors[bg]
      if (!foreground || !background) throw new Error(label + ' 缺少颜色对 ' + fg + ' / ' + bg)
      const ratio = wcagContrast(foreground, background)
      expect.soft(ratio, label + ' ' + usage).toBeGreaterThanOrEqual(minRatio)
    }
  }
})

// 入场动画可能在输入框的祖先节点上。等字体与有限动画完成后再读取坐标，
// 避免把页面整体尚未结束的移动算到聚焦或悬停上。
async function settledBox(target: Locator) {
  await target.evaluate(async (node) => {
    await document.fonts.ready
    const pending: Promise<Animation>[] = []
    for (let el: Element | null = node; el; el = el.parentElement) {
      for (const animation of el.getAnimations()) {
        if (animation.playState === 'running' && animation.effect?.getComputedTiming().endTime !== Infinity) {
          pending.push(animation.finished)
        }
      }
    }
    await Promise.allSettled(pending)
  })
  await target.scrollIntoViewIfNeeded()
  const box = await target.boundingBox()
  expect(box).not.toBeNull()
  return box
}

test('输入焦点环和实例卡悬停反馈不改变布局', async ({ page }) => {
  test.setTimeout(120_000)
  await page.goto('/login')
  await waitForMockReady(page)
  const input = page.getByLabel('用户名', { exact: true })
  await expect(input).toBeVisible()
  await expect(page.locator('body')).toHaveCSS('scrollbar-width', 'thin')
  await expect(page.locator('body')).not.toHaveCSS('scrollbar-color', 'auto')
  await input.evaluate((node) => node.blur())
  const before = await settledBox(input)
  const unfocused = await input.evaluate((node) => getComputedStyle(node).boxShadow)
  await input.focus()
  await expect(input).toBeFocused()
  await expect(input).not.toHaveCSS('box-shadow', unfocused)
  expect(await settledBox(input)).toEqual(before)

  await login(page)
  await page.goto('/instances?view=card&q=creative-1')
  const card = page.getByTestId('instance-worktable-card').first()
  await expect(card).toBeVisible()
  await card.scrollIntoViewIfNeeded()
  await page.mouse.move(0, 0)
  const shadow = await card.evaluate((node) => getComputedStyle(node).boxShadow)
  const initial = await settledBox(card)
  await card.hover()
  await expect(card).not.toHaveCSS('box-shadow', shadow)
  expect(await settledBox(card)).toEqual(initial)
})
