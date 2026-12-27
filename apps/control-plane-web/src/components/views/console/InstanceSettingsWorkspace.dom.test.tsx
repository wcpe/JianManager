import { Activity, useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { LaunchParamsPanel } from '@/components/views/instances/BinarySegment'
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { renderWithProviders } from '@/test/render'
import type { InstanceInfo } from '@/lib/instances/instance-types'
import { readInstanceSettingsSection, type InstanceSettingsSectionKey } from '@/lib/instances/instance-settings-sections'
import { InstanceSettingsWorkspace } from './InstanceSettingsWorkspace'

/**
 * 设置工作台外壳：左侧分区导航一次只显示一个分区，避免旧实现 7 个 Panel 纵向堆叠、
 * 主标题在各层重复出现。测试聚焦导航/分区/URL 契约，不重复覆盖各子面板的内部逻辑。
 */
const instance = {
  id: 3,
  uuid: 'u-3',
  nodeId: 1,
  name: 'lobby-1',
  type: 'minecraft_java',
  role: 'backend',
  kind: 'plugin',
  processType: 'daemon',
  status: 'RUNNING',
  startCommand: 'java -Xms1G -Xmx2G -jar folia.jar nogui',
  workDir: '/tmp/jianmanager-test/lobby-1',
  serverPort: 21000,
  autoStart: false,
  autoRestart: false,
  tags: null,
  createdAt: '2026-01-01T00:00:00Z',
} as InstanceInfo

function renderWorkspace(activeSection: InstanceSettingsSectionKey = 'launch') {
  const onSectionChange = vi.fn()
  renderWithProviders(
    <InstanceSettingsWorkspace
      instance={instance}
      canWrite
      activeSection={activeSection}
      onSectionChange={onSectionChange}
      overview={<div data-testid="pane-overview">概览内容</div>}
      launch={<div data-testid="pane-launch">启动参数内容</div>}
      env={<div data-testid="pane-env">环境变量内容</div>}
      config={<div data-testid="pane-config">关键配置内容</div>}
      quota={<div data-testid="pane-quota">配额内容</div>}
      version={<div data-testid="pane-version">版本内容</div>}
      probe={<div data-testid="pane-probe">探针内容</div>}
    />,
  )
  return { onSectionChange }
}

describe('InstanceSettingsWorkspace', () => {
  it('左侧分组导航包含七个分区，只渲染当前分区内容', () => {
    renderWorkspace('launch')
    const nav = screen.getByTestId('instance-settings-nav')
    for (const section of ['overview', 'launch', 'env', 'config', 'quota', 'version', 'probe']) {
      expect(within(nav).getByTestId(`instance-settings-nav-${section}`)).toBeInTheDocument()
    }
    expect(screen.getByTestId('pane-launch')).toBeInTheDocument()
    expect(screen.queryByTestId('pane-overview')).toBeNull()
    expect(screen.queryByTestId('pane-env')).toBeNull()
    expect(screen.queryByTestId('pane-probe')).toBeNull()
  })

  it('点击分区导航上报分区变更，当前项标记 aria-current', async () => {
    const user = userEvent.setup()
    const { onSectionChange } = renderWorkspace('launch')

    const launch = screen.getByTestId('instance-settings-nav-launch')
    expect(launch).toHaveAttribute('aria-current', 'page')
    expect(screen.getByTestId('instance-settings-nav-quota')).not.toHaveAttribute('aria-current')

    await user.click(screen.getByTestId('instance-settings-nav-quota'))
    expect(onSectionChange).toHaveBeenCalledWith('quota')
    // 重复点击当前分区不重复上报。
    onSectionChange.mockClear()
    await user.click(launch)
    expect(onSectionChange).not.toHaveBeenCalled()
  })

  it('缺少有效分区时解析回退概览，非字符串输入同样安全回落', () => {
    expect(readInstanceSettingsSection('launch')).toBe('launch')
    expect(readInstanceSettingsSection('unknown')).toBe('overview')
    expect(readInstanceSettingsSection(null)).toBe('overview')
    expect(readInstanceSettingsSection(undefined)).toBe('overview')
    expect(readInstanceSettingsSection(123)).toBe('overview')
  })

  it('只读设置的启动参数无法修改或触发保存', async () => {
    const user = userEvent.setup()
    const onSave = vi.fn().mockResolvedValue(true)
    renderWithProviders(
      <InstanceSettingsWorkspace
        instance={instance}
        canWrite={false}
        activeSection="launch"
        onSectionChange={vi.fn()}
        overview={null}
        launch={<LaunchParamsPanel startCommand="./original" onSave={onSave} />}
        env={null}
        config={null}
        quota={null}
        version={null}
        probe={null}
      />,
    )
    const command = screen.getByRole('textbox')
    await user.type(command, '-changed')
    await user.click(screen.getByTestId('launch-save'))
    expect(onSave).not.toHaveBeenCalled()
    expect(command).toHaveValue('./original')
    expect(screen.getByTestId('launch-save')).toBeDisabled()
  })

  it('关键配置按实例按需保留，切换分区保留输入，切换实例重置', async () => {
    const user = userEvent.setup()
    const workspace = (id: number, activeSection: InstanceSettingsSectionKey) => (
      <InstanceSettingsWorkspace
        instance={{ ...instance, id }}
        activeSection={activeSection}
        canWrite
        onSectionChange={vi.fn()}
        overview={null}
        launch={null}
        env={null}
        config={<input aria-label="未保存的配置项" defaultValue="" />}
        quota={null}
        version={null}
        probe={null}
      />
    )
    const view = renderWithProviders(workspace(1, 'overview'))
    expect(screen.queryByLabelText('未保存的配置项')).toBeNull()
    view.rerender(workspace(1, 'config'))
    await user.type(screen.getByLabelText('未保存的配置项'), 'draft')
    view.rerender(workspace(1, 'overview'))
    expect(screen.queryByRole('textbox')).toBeNull()
    view.rerender(workspace(1, 'config'))
    expect(screen.getByLabelText('未保存的配置项')).toHaveValue('draft')
    view.rerender(workspace(2, 'config'))
    expect(screen.getByLabelText('未保存的配置项')).toHaveValue('')
  })

  it('非 Minecraft Java 实例在导航中隐藏 ServerProbe 分区', () => {
    renderWithProviders(
      <InstanceSettingsWorkspace
        instance={{ ...instance, type: 'generic' } as InstanceInfo}
        canWrite={false}
        activeSection="overview"
        onSectionChange={vi.fn()}
        overview={<div>概览</div>}
        launch={<div>启动</div>}
        env={<div>环境</div>}
        config={<div>配置</div>}
        quota={<div>配额</div>}
        version={<div>版本</div>}
        probe={<div>探针</div>}
      />,
    )
    const nav = screen.getByTestId('instance-settings-nav')
    expect(within(nav).queryByTestId('instance-settings-nav-probe')).toBeNull()
    // 上下文卡展示只读权限与工作目录。
    expect(screen.getByText('只读')).toBeInTheDocument()
    expect(screen.getAllByText('/tmp/jianmanager-test/lobby-1').length).toBeGreaterThan(0)
  })
})

describe('启动参数草稿生命周期', () => {
  it.each(['设置分区', '页签'] as const)('切换%s保留未保存草稿，切换实例丢弃旧草稿', async (scenario) => {
    function Editor() {
      const [other, setOther] = useState(false)
      const [away, setAway] = useState(false)
      const [saved, setSaved] = useState('./original')
      const [active, setActive] = useState<InstanceSettingsSectionKey>('launch')
      return (
        <>
          <button onClick={() => setOther(true)}>切换实例</button>
          <button onClick={() => setAway(!away)}>切换页签</button>
          <button onClick={() => setSaved('./refetched')}>模拟刷新</button>
          <Activity mode={away ? 'hidden' : 'visible'}>
            <InstanceSettingsWorkspace
              instance={{ ...instance, id: other ? 4 : 3 }}
              canWrite
              activeSection={active}
              onSectionChange={setActive}
              overview={null}
              launch={<LaunchParamsPanel startCommand={saved} onSave={async (command) => {
                setSaved(command)
                return true
              }} />}
              env={<input aria-label="环境草稿" defaultValue="" />}
              config={null}
              quota={null}
              version={null}
              probe={null}
            />
          </Activity>
        </>
      )
    }
    renderWithProviders(<Editor />)
    const user = userEvent.setup()
    const input = () => screen.getByRole('textbox')
    await user.clear(input())
    await user.type(input(), './local')
    if (scenario === '设置分区') {
      await user.click(screen.getByTestId('instance-settings-nav-env'))
      expect(screen.queryByRole('textbox', { name: '启动命令' })).toBeNull()
      await user.type(screen.getByLabelText('环境草稿'), 'draft-value')
      await user.click(screen.getByTestId('instance-settings-nav-launch'))
    } else {
      await user.click(screen.getByText('切换页签'))
      expect(screen.queryByRole('textbox')).toBeNull()
      await user.click(screen.getByText('切换页签'))
    }
    expect(input()).toHaveValue('./local')
    await user.click(screen.getByText('模拟刷新'))
    expect(input()).toHaveValue('./local')
    expect(screen.getByTestId('launch-save')).toBeEnabled()
    if (scenario === '设置分区') {
      await user.click(screen.getByTestId('instance-settings-nav-env'))
      expect(screen.getByLabelText('环境草稿')).toHaveValue('draft-value')
      await user.click(screen.getByTestId('instance-settings-nav-launch'))
    }
    await user.click(screen.getByText('切换实例'))
    expect(input()).toHaveValue('./refetched')
    expect(screen.getByTestId('launch-save')).toBeDisabled()
    await user.type(input(), '-new')
    await user.click(screen.getByTestId('launch-save'))
    expect(input()).toHaveValue('./refetched-new')
    expect(screen.getByTestId('launch-save')).toBeDisabled()
    await user.click(screen.getByTestId('instance-settings-nav-env'))
    expect(screen.getByLabelText('环境草稿')).toHaveValue('')
    await user.click(screen.getByTestId('instance-settings-nav-launch'))
    await user.click(screen.getByText('模拟刷新'))
    expect(input()).toHaveValue('./refetched')
  })
})
