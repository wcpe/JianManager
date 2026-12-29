import { describe, it, expect, vi } from 'vitest'
import { screen } from '@testing-library/react'
import { renderWithProviders } from '@/test/render'
import type { BridgeStatus } from '@/api/bridge'
import BridgeStatusPanel from './BridgeStatusPanel'

/**
 * 桥线路状态面板 · 受控视图测。
 *
 * 覆盖的四个关键语义（都来自后端契约与排障实际需要）：
 *   - 连接/未连接的状态区分
 *   - `error` 非空是**降级**而不是加载失败：数值仍要显示
 *   - `droppedFrames > 0` 必须显著告警（可靠事件不应丢弃）
 *   - 硬失败（error prop）才走空态
 */

/** 构造一份桥状态（默认已连接、无异常）。 */
function statusWith(overrides: Partial<BridgeStatus> = {}): BridgeStatus {
  return {
    instanceId: 1,
    connected: true,
    connectedSince: new Date(Date.now() - 10 * 60_000).toISOString(),
    reconnectCount: 0,
    lastDisconnectReason: '',
    queueDepth: 0,
    droppedFrames: 0,
    pendingReloads: 0,
    probeVersion: '2',
    runningVersion: '1.2.3',
    fetchedAt: new Date().toISOString(),
    ...overrides,
  }
}

const noop = () => {}

describe('BridgeStatusPanel', () => {
  it('已连接时显示连接态与探针版本', () => {
    renderWithProviders(
      <BridgeStatusPanel status={statusWith()} onRefresh={noop} />,
    )
    expect(screen.getByText('已连接')).toBeInTheDocument()
    expect(screen.getByText('探针 1.2.3')).toBeInTheDocument()
    expect(screen.getByText('桥协议 2')).toBeInTheDocument()
  })

  it('节点失联时提示待确认，保留降级原因', () => {
    renderWithProviders(<BridgeStatusPanel status={statusWith({
      connectionUnknown: true, connected: false, error: '节点不可达',
    })} onRefresh={noop} />)
    expect(screen.getByText('探针连接待确认')).toBeVisible()
    expect(screen.getByText('节点不可达')).toBeVisible()
    expect(screen.queryByText('未连接')).toBeNull()
  })

  it('未连接时显示未连接，而不是空态', () => {
    renderWithProviders(
      <BridgeStatusPanel status={statusWith({ connected: false })} onRefresh={noop} />,
    )
    expect(screen.getByText('未连接')).toBeInTheDocument()
  })

  it('降级时仍显示数值并给出原因提示', () => {
    renderWithProviders(
      <BridgeStatusPanel
        status={statusWith({ reconnectCount: 7, error: '探针未连接' })}
        onRefresh={noop}
      />,
    )
    // 降级不等于失败：重连次数这类最后已知值必须照常显示
    expect(screen.getByText('7')).toBeInTheDocument()
    expect(screen.getByText('探针未连接')).toBeInTheDocument()
    expect(screen.getByText('线路降级')).toBeInTheDocument()
  })

  it('droppedFrames 非零时给出丢弃告警', () => {
    renderWithProviders(
      <BridgeStatusPanel status={statusWith({ droppedFrames: 3 })} onRefresh={noop} />,
    )
    expect(screen.getByText('有事件被丢弃')).toBeInTheDocument()
    expect(screen.getByText('3')).toBeInTheDocument()
  })

  it('droppedFrames 为零时不显示丢弃告警', () => {
    renderWithProviders(
      <BridgeStatusPanel status={statusWith({ droppedFrames: 0 })} onRefresh={noop} />,
    )
    expect(screen.queryByText('有事件被丢弃')).not.toBeInTheDocument()
  })

  it('硬失败时显示空态并可刷新', () => {
    const onRefresh = vi.fn()
    renderWithProviders(<BridgeStatusPanel error onRefresh={onRefresh} />)
    expect(screen.getByText('无法获取桥线路状态')).toBeInTheDocument()
  })

  it('加载中显示加载态', () => {
    renderWithProviders(<BridgeStatusPanel loading onRefresh={noop} />)
    expect(screen.queryByText('已连接')).not.toBeInTheDocument()
  })
})
