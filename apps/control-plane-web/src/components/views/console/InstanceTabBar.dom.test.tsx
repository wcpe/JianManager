import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { renderWithProviders } from '@/test/render'
import { InstanceTabBar } from './InstanceTabBar'

const first = { pointerId: 11, pointerType: 'touch', button: 0 }
const other = { pointerId: 12, pointerType: 'touch', button: 0 }

function renderTabs() {
  const activate = vi.fn()
  const reorder = vi.fn()
  const view = renderWithProviders(
    <InstanceTabBar
      activeTab="overview"
      visibleTabs={['overview', 'terminal', 'resource']}
      tabOrder={['overview', 'terminal', 'resource', 'players']}
      tabPreferenceMode="follow-last"
      onActiveTabChange={activate}
      onTabOrderChange={reorder}
    />,
  )
  return { ...view, activate, reorder }
}

async function beginSettingsDrag() {
  await userEvent.setup().click(screen.getByTestId('instance-tab-settings'))
  const row = await screen.findByTestId('instance-tab-setting-row-overview')
  fireEvent.pointerDown(row, { ...first, clientY: 1 })
  fireEvent.pointerMove(window, { ...first, clientY: 80 })
  expect(screen.getByTestId('instance-tab-setting-drag-ghost')).toBeVisible()
}

describe('实例页签排序', () => {
  it('手机滑动页签不启动拖拽，更多菜单可直接定位，设置里能点按调序', async () => {
    const width = window.innerWidth
    const user = userEvent.setup()
    try {
      Object.defineProperty(window, 'innerWidth', { value: 390, configurable: true })
      const { activate, reorder } = renderTabs()
      const tab = screen.getByRole('tab', { name: '控制台' })
      fireEvent.pointerDown(tab, { ...first, clientX: 60 })
      fireEvent.pointerMove(tab, { ...first, clientX: 10 })
      fireEvent.pointerUp(tab, first)
      expect(reorder).not.toHaveBeenCalled()
      expect(screen.queryByTestId('instance-tab-drag-ghost')).toBeNull()
      await user.click(screen.getByTestId('instance-tab-more'))
      await user.click(screen.getByTestId('instance-tab-more-resource'))
      expect(activate).toHaveBeenCalledWith('resource')
      await user.click(screen.getByTestId('instance-tab-settings'))
      await user.click(screen.getByRole('button', { name: '下移概览页签' }))
      expect(reorder).toHaveBeenCalledExactlyOnceWith(['terminal', 'overview', 'resource', 'players'])
    } finally {
      Object.defineProperty(window, 'innerWidth', { value: width, configurable: true })
    }
  })

  it.each(['指针取消', '关闭弹层', '卸载'] as const)('偏好弹层%s后不保存，也不响应迟到的松开', async (reason) => {
    const { reorder, unmount } = renderTabs()
    await beginSettingsDrag()
    if (reason === '指针取消') fireEvent.pointerCancel(window, first)
    else if (reason === '关闭弹层') await userEvent.setup().keyboard('{Escape}')
    else unmount()
    fireEvent.pointerUp(window, first)
    expect(reorder).not.toHaveBeenCalled()
    expect(screen.queryByTestId('instance-tab-setting-drag-ghost')).toBeNull()
  })

  it('偏好弹层只在发起指针正常松开时保存一次，保留隐藏页签', async () => {
    const { reorder } = renderTabs()
    await beginSettingsDrag()
    fireEvent.pointerMove(window, { ...other, clientY: -10 })
    fireEvent.pointerUp(window, other)
    expect(reorder).not.toHaveBeenCalled()
    fireEvent.pointerUp(window, first)
    expect(reorder).toHaveBeenCalledExactlyOnceWith(['terminal', 'resource', 'overview', 'players'])
    expect(screen.queryByTestId('instance-tab-setting-drag-ghost')).toBeNull()
  })

  it.each(['pointercancel', 'lostpointercapture'])('横向排序收到 %s，下一次点击仍立即切换', (event) => {
    const { activate, reorder } = renderTabs()
    const tab = screen.getByRole('tab', { name: '控制台' })
    fireEvent.pointerDown(tab, { ...first, clientX: 10 })
    fireEvent.pointerMove(tab, { ...first, clientX: 80 })
    expect(screen.getByTestId('instance-tab-drag-ghost')).toBeVisible()
    if (event === 'pointercancel') fireEvent.pointerCancel(tab, first)
    else fireEvent.lostPointerCapture(tab, first)
    expect(screen.queryByTestId('instance-tab-drag-ghost')).toBeNull()
    fireEvent.click(tab)
    expect(activate).toHaveBeenCalledExactlyOnceWith('terminal')
    expect(reorder).not.toHaveBeenCalled()
  })

  it('按 Esc 取消拖动时，松开指针不会误切换页签', () => {
    const { activate, reorder } = renderTabs()
    const tab = screen.getByRole('tab', { name: '控制台' })
    fireEvent.pointerDown(tab, { ...first, clientX: 10 })
    fireEvent.pointerMove(tab, { ...first, clientX: 80 })
    fireEvent.keyDown(tab, { key: 'Escape' })
    expect(screen.queryByTestId('instance-tab-drag-ghost')).toBeNull()
    fireEvent.pointerUp(tab, first)
    fireEvent.click(tab, { detail: 1 })
    expect(activate).not.toHaveBeenCalled()
    expect(reorder).not.toHaveBeenCalled()
    fireEvent.pointerDown(tab, first)
    fireEvent.pointerUp(tab, first)
    fireEvent.click(tab, { detail: 1 })
    expect(activate).toHaveBeenCalledExactlyOnceWith('terminal')
  })

  it('页签栏里的操作按钮不会响应切换页签的方向键', () => {
    const { activate } = renderTabs()
    fireEvent.keyDown(screen.getByTestId('instance-tab-settings'), { key: 'ArrowLeft' })
    expect(activate).not.toHaveBeenCalled()
  })

  it('横向排序忽略其它指针，正常提交后仅拦截紧随拖动的点击', () => {
    const { activate, reorder } = renderTabs()
    const tab = screen.getByRole('tab', { name: '控制台' })
    fireEvent.pointerDown(tab, { ...first, clientX: 10 })
    fireEvent.pointerMove(tab, { ...first, clientX: 80 })
    fireEvent.pointerCancel(tab, other)
    fireEvent.pointerUp(tab, first)
    expect(reorder).toHaveBeenCalledExactlyOnceWith(['overview', 'resource', 'terminal', 'players'])
    fireEvent.click(tab, { detail: 1 })
    expect(activate).not.toHaveBeenCalled()
    fireEvent.click(tab)
    expect(activate).toHaveBeenCalledExactlyOnceWith('terminal')
  })
})
