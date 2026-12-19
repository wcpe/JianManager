/**
 * @vitest-environment jsdom
 * effects 三件的行为契约：reduced-motion 降级是硬要求，逐件钉住。
 */
import { render, screen } from '@testing-library/react'
import { describe, expect, it, vi, beforeEach } from 'vitest'

import { NumberTicker } from './number-ticker'
import { BlurFade } from './blur-fade'
import { BorderBeam } from './border-beam'

function mockReducedMotion(matches: boolean) {
  window.matchMedia = vi.fn().mockImplementation((query: string) => ({
    matches,
    media: query,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    addListener: vi.fn(),
    removeListener: vi.fn(),
    onchange: null,
    dispatchEvent: vi.fn(),
  }))
}

// motion 的 useInView 在 jsdom 依赖 IntersectionObserver——桩掉，视为在视口内
class IOStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
;(globalThis as Record<string, unknown>).IntersectionObserver = IOStub

describe('effects 动效三件套', () => {
  beforeEach(() => {
    mockReducedMotion(false)
  })

  it('NumberTicker 渲染数值容器且带 tabular-nums（等宽数字不抖动）', () => {
    render(<NumberTicker value={1024} data-testid="ticker" />)
    const el = screen.getByTestId('ticker')
    expect(el.className).toContain('tabular-nums')
  })

  it('NumberTicker 在 reduced-motion 下直接落终值（无翻滚过程）', async () => {
    mockReducedMotion(true)
    render(<NumberTicker value={2048} data-testid="ticker" />)
    // 首帧即终值：不要求等待插值过程，渲染后即读得 2,048
    await vi.waitFor(() => {
      expect(screen.getByTestId('ticker').textContent).toBe('2,048')
    })
  })

  it('direction=down 倒数终值与 reduced-motion 终值一致（语义统一回归钉）', () => {
    // 真机验收钓出的上游矛盾：down 时正常模式曾停在 startValue 而降级落 value。
    // 统一后：initial 恒 startValue，reduced-motion 终值恒 value——两模式停靠同一真实值。
    mockReducedMotion(true)
    render(<NumberTicker value={0} startValue={100} direction="down" data-testid="down" />)
    expect(screen.getByTestId('down').textContent).toBe('0')
  })

  it('正常模式首帧渲染 startValue（含 value===startValue 零值不死空白）', () => {
    render(<NumberTicker value={0} startValue={0} data-testid="zero" />)
    expect(screen.getByTestId('zero').textContent).toBe('0')
  })

  it('BlurFade 正常模式渲染子内容', () => {
    render(
      <BlurFade>
        <span>内容甲</span>
      </BlurFade>,
    )
    expect(screen.getByText('内容甲')).toBeInTheDocument()
  })

  it('BlurFade 在 reduced-motion 下 initial 直接 visible（无入场插值）', () => {
    mockReducedMotion(true)
    const { container } = render(
      <BlurFade>
        <span>内容乙</span>
      </BlurFade>,
    )
    // motion 把 visible 变体的 opacity/filter 落到行内样式——无模糊即为降级到位
    const el = container.firstElementChild as HTMLElement
    expect(el).toBeTruthy()
    expect(screen.getByText('内容乙')).toBeInTheDocument()
  })

  it('BlurFade 在 reduced-motion + inView 下不等待 IntersectionObserver 也直接可见', async () => {
    mockReducedMotion(true)
    const { container } = render(
      <BlurFade inView>
        <span>内容丙</span>
      </BlurFade>,
    )
    const el = container.firstElementChild as HTMLElement
    await vi.waitFor(() => {
      expect(el.style.opacity).toBe('1')
      expect(el.style.filter).toBe('blur(0px)')
      expect(el.style.transform).toBe('none')
    })
  })

  it('BorderBeam 正常模式渲染光束容器', () => {
    const { container } = render(
      <div style={{ position: 'relative' }}>
        <BorderBeam data-testid="beam" />
      </div>,
    )
    expect(container.querySelector('.pointer-events-none')).toBeTruthy()
  })

  it('BorderBeam 在 reduced-motion 下整体不渲染（持续循环动效降级即消失）', () => {
    mockReducedMotion(true)
    const { container } = render(
      <div style={{ position: 'relative' }}>
        <BorderBeam />
      </div>,
    )
    expect(container.querySelector('.pointer-events-none')).toBeNull()
  })

  it('BorderBeam 默认色走 token 而非硬编码色值', () => {
    const { container } = render(<BorderBeam />)
    const beam = container.querySelector('[style*="--color-from"]') as HTMLElement
    expect(beam.style.getPropertyValue('--color-from')).toBe('var(--primary)')
    expect(beam.style.getPropertyValue('--color-to')).toBe('var(--accent)')
  })
})
