import { beforeEach, describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import { mockInject } from '@jianmanager/devmock/inject'
import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import ProbeSettingsSegment from './ProbeSettingsSegment'

describe('探针版本设置', () => {
  beforeEach(() => {
    loginMockUser()
  })

  it('桥状态查询等待或失败时不误报实例不适用', async () => {
    mockInject('get', '/instances/:id/probe/update', {
      kind: 'status',
      status: 500,
      body: { message: '查询探针状态失败' },
    })
    renderWithProviders(<ProbeSettingsSegment instanceId={1} />)
    expect(screen.queryByTestId('probe-settings-unavailable')).not.toBeInTheDocument()
    expect(await screen.findByText('读取探针状态失败')).toBeInTheDocument()
    expect(screen.queryByTestId('probe-settings-unavailable')).not.toBeInTheDocument()
  })

  it('桥查询无法确认时保留目标版本，不显示离线或安装建议', async () => {
    mockInject('get', '/instances/:id/probe/update', {
      kind: 'status', status: 200,
      body: { instanceId: 1, probeConnected: false, connectionUnknown: true, versionId: 1, version: '0.9.5' },
    })
    renderWithProviders(<ProbeSettingsSegment instanceId={1} />)
    expect(await screen.findByText('探针连接待确认')).toBeVisible()
    expect(screen.getByText('目标版本').nextElementSibling).toHaveTextContent('0.9.5')
    expect(screen.queryByText(/探针未连接/)).toBeNull()
  })

  it('代理实例只展示桥连接和运行版本，不提供下发入口', async () => {
    mockInject('get', '/instances/:id/probe/update', {
      kind: 'status',
      status: 200,
      body: { instanceId: 10, probeConnected: true, runningVersion: '1.2.3', version: '0.9.5' },
    })
    renderWithProviders(<ProbeSettingsSegment instanceId={10} />)
    expect(await screen.findByText('探针已连接')).toBeInTheDocument()
    expect(screen.getByText('运行版本').nextElementSibling).toHaveTextContent('1.2.3')
    expect(screen.queryByText('0.9.5')).not.toBeInTheDocument()
    expect(screen.queryByRole('combobox')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /更新/ })).not.toBeInTheDocument()
  })

  it.each([
    { runningVersion: '1.2.3', expected: '1.2.3' },
    { runningVersion: undefined, expected: '未知' },
  ])('运行版本为 $runningVersion 时，区分运行中的插件和待下发目标', async ({ runningVersion, expected }) => {
    mockInject('get', '/instances/:id/probe/update', {
      kind: 'status',
      status: 200,
      body: {
        instanceId: 1,
        instanceUuid: 'inst-1',
        probeConnected: true,
        runningVersion,
        versionId: 1,
        version: '0.9.5',
        versionOrigin: 'global',
        lastPushedAt: null,
      },
    })
    renderWithProviders(<ProbeSettingsSegment instanceId={1} />)
    expect(await screen.findByText('探针已连接')).toBeInTheDocument()
    expect(screen.getByText('运行版本').nextElementSibling).toHaveTextContent(expected)
    expect(screen.getByText('目标版本').nextElementSibling).toHaveTextContent('0.9.5')
    expect(screen.queryByText('当前版本')).not.toBeInTheDocument()
  })
})
