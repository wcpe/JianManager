import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ReactNode } from 'react'
import i18n from '@/i18n'
import { ObservedRegionPanel } from './ObservedRegionPanel'

// 保留共享图表对序列、缺测和十字线的实际处理，只替换依赖浏览器布局的绘图区。
vi.mock('recharts', () => ({
  LineChart: ({ children, data, onMouseMove }: {
    children: ReactNode
    data: { ts: string }[]
    onMouseMove: (state: { activeLabel: string }) => void
  }) => (
    <div data-testid="samples" data-points={JSON.stringify(data)} onMouseMove={() => onMouseMove({ activeLabel: data[0]!.ts })}>
      {children}
    </div>
  ),
  ReferenceLine: ({ x, y }: { x?: string; y?: number }) => <span data-testid="crosshair" data-x={x} data-y={y} />,
  // 默认悬浮载荷不含空值；模拟只返回均值的那一拍。
  Tooltip: ({ content }: { content: (args: object) => ReactNode }) => (
    <div data-testid="observed-tooltip">
      {content({ active: true, label: new Date(region.lastSeenMs + 10_000).toISOString(),
        payload: [{ dataKey: 'tpsAvg', name: '均值', value: 19.8 }] })}
    </div>
  ),
  CartesianGrid: () => null,
  XAxis: () => null,
  YAxis: () => null,
  Line: () => null,
  Legend: () => null,
}))

const stats = {
  worldName: 'overworld', playerCount: 0, entityCount: 23, chunkCount: 49, sampleCount: 120,
  tpsAvg: 19.8, tpsP95: 18.4, tpsP99: 17.9, msptAvg: 12.5, msptP95: 18, msptP99: 22,
}
const region = {
  ...stats, observed: true as const, foliaRegionId: '9007199254740993', regionSequence: '9007199254741001',
  lastSeenMs: 1766188800000,
}
const fresh = {
  observedRegionsAvailable: true, observedRegionsFreshness: 'fresh' as const,
  observedRegions: [region], observedRegionWorlds: [{ ...stats, activeRegions: 2, tpsAvg: 17.2 }],
  observedRegionsTruncated: false, observedRegionsCollectedAtMs: region.lastSeenMs + 200,
}

beforeEach(() => {
  vi.stubGlobal('ResizeObserver', class {
    callback: ResizeObserverCallback
    constructor(callback: ResizeObserverCallback) { this.callback = callback }
    observe() { this.callback([{ contentRect: { width: 300 } }] as ResizeObserverEntry[], this) }
    unobserve() {}
    disconnect() {}
  })
})
afterEach(async () => {
  vi.unstubAllGlobals()
  await act(() => i18n.changeLanguage('zh').then(() => undefined))
})

describe('已观测区域面板', () => {
  it('分开呈现区域与探针返回的世界统计，标注截断、近似与缺测；详情保留双标识精度且不透传原始字段', () => {
    const row = { ...region, entityCount: null, centerChunkX: 98765432, playerNames: ['private-player'] }
    render(<ObservedRegionPanel instanceId={1} data={{ ...fresh, observedRegions: [row], observedRegionsTruncated: true }} />)
    const panel = screen.getByTestId('observed-region-panel')
    expect(panel).toHaveTextContent('不代表全服')
    expect(panel).toHaveTextContent('近似')
    expect(panel).toHaveTextContent('截断')
    const world = screen.getByTestId('observed-region-world')
    expect(world).toHaveTextContent('17.2')
    expect(world).toHaveTextContent('120')
    expect(world).not.toHaveTextContent(region.foliaRegionId)
    const item = screen.getByTestId('observed-region-row')
    expect(item).toHaveTextContent('overworld')
    expect(item).toHaveTextContent('19.8')
    expect(item).toHaveTextContent('缺测')
    expect(within(item).getByText('0')).toBeInTheDocument()
    fireEvent.click(within(item).getByRole('button', { name: /详情/ }))
    const dialog = screen.getByRole('dialog')
    for (const value of [region.foliaRegionId, region.regionSequence, '120', '18.4', '17.9', '12.5', '18.0', '22.0']) {
      expect(dialog).toHaveTextContent(value)
    }
    expect(dialog.querySelector('time')).toHaveAttribute('datetime', new Date(region.lastSeenMs).toISOString())
    expect(document.body).not.toHaveTextContent(/98765432|private-player|UUID|token|password/i)
  })

  it('老后端、身份未知、首请求失败与明确非 Folia 没有任何区域 UI', () => {
    const { container, rerender } = render(<ObservedRegionPanel instanceId={1} />)
    expect(container).toBeEmptyDOMElement()
    rerender(<ObservedRegionPanel instanceId={1} data={{}} />)
    expect(container).toBeEmptyDOMElement()
    rerender(<ObservedRegionPanel instanceId={1} isError />)
    expect(container).toBeEmptyDOMElement()
    rerender(<ObservedRegionPanel instanceId={1} data={{ observedRegionsFreshness: 'unavailable' }} />)
    expect(container).toBeEmptyDOMElement()
    rerender(<ObservedRegionPanel instanceId={1} knownFolia data={{ ...fresh, observedRegionsFreshness: 'not_folia' }} />)
    expect(container).toBeEmptyDOMElement()
  })

  it('已知 Folia 区分新鲜空集、过期与断连；失败时不可继续呈现缓存行', () => {
    const { rerender } = render(<ObservedRegionPanel instanceId={1} data={{ ...fresh, observedRegions: [], observedRegionWorlds: [] }} />)
    expect(screen.getByTestId('observed-region-empty')).toHaveTextContent('没有')
    rerender(<ObservedRegionPanel instanceId={1} data={{ ...fresh, observedRegionsFreshness: 'stale', observedRegionsAvailable: false }} />)
    expect(screen.getByTestId('observed-region-stale')).toHaveTextContent('过期')
    expect(screen.queryByText('overworld')).toBeNull()
    rerender(<ObservedRegionPanel instanceId={1} knownFolia data={{ ...fresh, observedRegionsFreshness: 'unavailable', observedRegionsAvailable: false }} />)
    expect(screen.getByTestId('observed-region-unavailable')).toHaveTextContent('不可用')
    rerender(<ObservedRegionPanel instanceId={1} knownFolia isError data={fresh} />)
    expect(screen.getByTestId('observed-region-unavailable')).toBeInTheDocument()
    expect(screen.queryByText('overworld')).toBeNull()
  })

  it('窄容器长世界名可换行，英文亮暗主题复用同一语义样式', async () => {
    await i18n.changeLanguage('en')
    const worldName = 'a'.repeat(112)
    const content = <ObservedRegionPanel instanceId={1} data={{ ...fresh, observedRegions: [{ ...region, worldName }] }} />
    const { rerender } = render(<div className="w-80">{content}</div>)
    expect(screen.getByTestId('observed-region-panel')).toHaveTextContent('Observed Folia regions')
    expect(screen.getByText(worldName)).toHaveClass('break-all')
    rerender(<div className="dark w-80">{content}</div>)
    expect(screen.getByRole('button', { name: /details/i })).toBeEnabled()
    expect(screen.getByTestId('observed-region-panel')).not.toHaveTextContent(/[\u4e00-\u9fff]/)
  })

  it('无观测时间不补点，连续刷新最多保留最近 60 个有效时刻', () => {
    const view = (at: number | null) => (
      <ObservedRegionPanel instanceId={1} data={{ ...fresh, observedRegions: [{ ...region, lastSeenMs: at }] }} />
    )
    const { rerender } = render(view(null))
    fireEvent.click(screen.getByRole('button', { name: /详情/ }))
    rerender(view(region.lastSeenMs))
    expect(screen.queryByRole('img')).toBeNull()
    for (let i = 1; i <= 60; i++) rerender(view(region.lastSeenMs + i * 10000))
    const surface = within(screen.getByRole('img', { name: /TPS/ })).getByTestId('samples')
    const points = JSON.parse(surface.dataset.points!)
    expect(points).toHaveLength(60)
    expect(points[0].ts).toBe(new Date(region.lastSeenMs + 10000).toISOString())
    expect(points.at(-1).ts).toBe(new Date(region.lastSeenMs + 600000).toISOString())
  })

  it('详情只积累选中后的真实观测：同一时刻去重，缺测保留断点，切换世界、代次或实例清掉详情', () => {
    const original = { ...region, tpsAvg: null, tpsP95: null, tpsP99: null }
    const { rerender } = render(<ObservedRegionPanel instanceId={1} data={{ ...fresh, observedRegions: [original] }} />)
    const open = () => fireEvent.click(screen.getByRole('button', { name: /详情/ }))
    open()
    rerender(<ObservedRegionPanel instanceId={1} data={{ ...fresh, observedRegionsCollectedAtMs: fresh.observedRegionsCollectedAtMs + 500, observedRegions: [original] }} />)
    expect(screen.queryByRole('img')).toBeNull()
    const next = { ...region, lastSeenMs: region.lastSeenMs + 10_000, tpsP95: null, tpsP99: null }
    rerender(<ObservedRegionPanel instanceId={1} data={{ ...fresh, observedRegions: [next] }} />)
    const tps = screen.getByRole('img', { name: /TPS/ })
    const surface = within(tps).getByTestId('samples')
    expect(JSON.parse(surface.dataset.points!)).toEqual([
      expect.objectContaining({ ts: new Date(region.lastSeenMs).toISOString(), tpsAvg: null }),
      expect.objectContaining({ ts: new Date(next.lastSeenMs).toISOString(), tpsAvg: next.tpsAvg }),
    ])
    const tooltip = within(tps).getByTestId('observed-tooltip')
    expect(tooltip).toHaveTextContent('19.8')
    expect(tooltip).toHaveTextContent(/P95.*P99.*缺测/)
    fireEvent.mouseMove(surface)
    expect(within(tps).getByTestId('crosshair')).toHaveAttribute('data-x', new Date(region.lastSeenMs).toISOString())
    expect(within(tps).getByTestId('crosshair')).not.toHaveAttribute('data-y')
    expect(screen.getByRole('dialog')).toHaveTextContent('缺测')
    for (const [instanceId, row] of [[1, { ...next, worldName: 'nether' }], [1, { ...next, worldName: 'nether', regionSequence: '2' }], [2, { ...next, worldName: 'nether', regionSequence: '2' }]] as const) {
      rerender(<ObservedRegionPanel instanceId={instanceId} data={{ ...fresh, observedRegions: [row] }} />)
      expect(screen.queryByRole('dialog')).toBeNull()
      open()
      expect(screen.queryByRole('img')).toBeNull()
    }
  })
})
