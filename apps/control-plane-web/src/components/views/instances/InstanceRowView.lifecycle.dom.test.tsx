import { describe, expect, it, vi } from 'vitest'
import { screen } from '@testing-library/react'
import { renderWithProviders } from '@/test/render'
import type { InstanceInfo } from '@/lib/instances/instance-types'
import { InstanceRowView } from './InstanceRowView'

const instance: InstanceInfo = {
  id: 42, uuid: 'row-lifecycle', nodeId: 1, name: 'survival-row',
  type: 'minecraft_java', role: 'backend', processType: 'daemon', status: 'STOPPED',
  startCommand: 'java -jar server.jar', workDir: '/srv/survival-row', serverPort: 25565,
  autoStart: false, autoRestart: false, tags: null, createdAt: '2026-01-01T00:00:00Z',
}

function renderRow(overrides: Partial<Parameters<typeof InstanceRowView>[0]> = {}) {
  return renderWithProviders(
    <table><tbody><InstanceRowView
      inst={instance} nodeName="host-a" selected={false} menu={null}
      onToggleSelect={vi.fn()} onStart={vi.fn()} onStop={vi.fn()} onKill={vi.fn()}
      {...overrides}
    /></tbody></table>,
  )
}

describe('InstanceRowView 生命周期状态', () => {
  it('与卡片一样在 HTTP 提交中解释进行中，并禁重复启动', () => {
    renderRow({ starting: true })
    expect(screen.getByText('启动请求提交中')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '启动' })).toBeDisabled()
  })

  it('显示 STOPPING 的节点确认阶段与完整待确认原因，不标成失败', () => {
    const statusReason = '操作结果待确认，状态查询/心跳收敛: rpc canceled'
    renderRow({ inst: { ...instance, status: 'STOPPING', statusReason } })
    expect(screen.getByText('操作结果待确认')).toBeInTheDocument()
    expect(screen.getByTestId('instance-lifecycle-detail')).toHaveClass('text-status-warning')
    expect(screen.getByTestId('instance-lifecycle-status')).toHaveAttribute('title', expect.stringContaining(statusReason))
    expect(screen.getByTestId('instance-lifecycle-detail')).toHaveClass('truncate')
  })

  it('停机行显示启动配置摘要', () => {
    renderRow({ inst: {
      ...instance, javaMajorVersion: 17,
      startCommand: 'java -Xms256M -Xmx2G -jar hidden/lobby.jar',
    } })
    const config = screen.getByTestId('instance-row-config')
    expect(config).toHaveTextContent('daemon')
    expect(config).toHaveTextContent('Java 17')
    expect(config).toHaveTextContent('-Xms256M')
    expect(config).toHaveTextContent('-Xmx2G')
    expect(config).toHaveTextContent('lobby.jar')
  })

  it('运行行显示 PID、端口和实时资源摘要', () => {
    renderRow({
      inst: { ...instance, status: 'RUNNING', pid: 4321 },
      metrics: {
        tps: 19.8, cpuPct: 12, memUsedBytes: 1024 * 1024 * 1024,
        players: 3, playersMax: 20, heartbeat: [],
      },
    })
    const runtime = screen.getByTestId('instance-row-runtime')
    expect(runtime).toHaveTextContent('PID 4321')
    expect(runtime).toHaveTextContent('端口 25565')
    expect(runtime).toHaveTextContent('CPU 12%')
    expect(runtime).toHaveTextContent('内存')
  })

  it('紧凑表格在同一行显示完整 PID，缺测和有效零值分别显示', () => {
    renderRow({
      compact: true,
      inst: { ...instance, status: 'RUNNING', pid: 2147483647, serverPort: 65535 },
      metrics: { tps: null, cpuPct: 0, memUsedBytes: null, players: null, playersMax: null, heartbeat: [] },
    })
    const summary = screen.getByRole('group', { name: '运行配置' })
    expect(summary).toHaveTextContent('PID 2147483647')
    expect(summary).toHaveTextContent('端口 65535')
    expect(summary).toHaveTextContent('CPU 0%')
    expect(summary).toHaveTextContent('内存 —')
    expect(summary.closest('tr')).toContainElement(screen.getByRole('checkbox'))
    expect(summary.closest('tr')).toContainElement(screen.getByTestId('instance-lifecycle-status'))
    expect(screen.queryByTestId('instance-row-config')).toBeNull()
  })

  it('未确认的 PID 和未登记端口不显示为零，低 CPU 读数保留小数', () => {
    renderRow({
      inst: { ...instance, status: 'RUNNING', pid: 0, serverPort: 0 },
      metrics: { tps: null, cpuPct: 0.32, memUsedBytes: 0, players: null, playersMax: null, heartbeat: [] },
    })
    const summary = screen.getByTestId('instance-row-runtime')
    expect(summary).toHaveTextContent('PID —')
    expect(summary).toHaveTextContent('端口 —')
    expect(summary).toHaveTextContent('CPU 0.3%')
    expect(summary).toHaveTextContent('内存 0')
  })

  it('确定失败提供红色原因；状态列裁剪不丢完整原文', () => {
    const statusReason = '启动失败：上一代进程未在预算内退出'
    renderRow({ inst: { ...instance, status: 'CRASHED', statusReason } })
    expect(screen.getByText('启动失败')).toBeInTheDocument()
    expect(screen.getByTestId('instance-lifecycle-detail')).toHaveClass('text-status-danger')
    expect(screen.getByTestId('instance-lifecycle-status')).toHaveAttribute('title', expect.stringContaining(statusReason))
  })
})
