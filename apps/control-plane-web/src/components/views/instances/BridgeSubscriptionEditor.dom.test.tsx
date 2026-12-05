import { describe, it, expect, vi } from 'vitest'
import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { renderWithProviders } from '@/test/render'
import BridgeSubscriptionEditor from './BridgeSubscriptionEditor'

/**
 * 事件订阅编辑器 · 受控视图测。
 *
 * 重点锁住三条最容易搞反的语义（都来自 OpenAPI 契约）：
 *   - 空数组 = 订阅全部（不是「全部屏蔽」）
 *   - 非业务事件不受过滤影响（须在界面上说明）
 *   - 无变更时不允许提交（避免点一下就发一次 PUT）
 */

const noop = () => {}

describe('BridgeSubscriptionEditor', () => {
  it('空订阅时明确说明是「订阅全部」而不是屏蔽全部', () => {
    renderWithProviders(
      <BridgeSubscriptionEditor appliedTopics={[]} appliedDomains={[]} onSubmit={noop} />,
    )
    // 这一条是契约里最容易误解的地方，必须显式出现在界面上
    expect(
      screen.getByText(/提交后将订阅全部事件/),
    ).toBeInTheDocument()
  })

  it('说明非业务事件不受过滤影响', () => {
    renderWithProviders(
      <BridgeSubscriptionEditor appliedTopics={[]} appliedDomains={[]} onSubmit={noop} />,
    )
    expect(screen.getByText(/非业务事件不受过滤影响/)).toBeInTheDocument()
  })

  it('无变更时提交按钮禁用', () => {
    renderWithProviders(
      <BridgeSubscriptionEditor
        appliedTopics={['activity']}
        appliedDomains={[]}
        onSubmit={noop}
      />,
    )
    expect(screen.getByRole('button', { name: '应用订阅' })).toBeDisabled()
  })

  it('添加主题后可提交，并回传输入值', async () => {
    const onSubmit = vi.fn()
    const user = userEvent.setup()
    renderWithProviders(
      <BridgeSubscriptionEditor appliedTopics={[]} appliedDomains={[]} onSubmit={onSubmit} />,
    )

    const inputs = screen.getAllByRole('textbox')
    await user.type(inputs[0], 'activity{Enter}')

    const apply = screen.getByRole('button', { name: '应用订阅' })
    expect(apply).toBeEnabled()
    await user.click(apply)

    expect(onSubmit).toHaveBeenCalledWith({ topics: ['activity'], domains: [] })
  })

  it('添加域名后可提交，并回传输入值', async () => {
    const onSubmit = vi.fn()
    const user = userEvent.setup()
    renderWithProviders(
      <BridgeSubscriptionEditor appliedTopics={[]} appliedDomains={[]} onSubmit={onSubmit} />,
    )

    const inputs = screen.getAllByRole('textbox')
    await user.type(inputs[1], 'serverops{Enter}')
    await user.click(screen.getByRole('button', { name: '应用订阅' }))

    expect(onSubmit).toHaveBeenCalledWith({ topics: [], domains: ['serverops'] })
  })

  it('已添加的条目可以移除', async () => {
    const user = userEvent.setup()
    renderWithProviders(
      <BridgeSubscriptionEditor
        appliedTopics={['activity']}
        appliedDomains={[]}
        onSubmit={noop}
      />,
    )
    await user.click(screen.getByRole('button', { name: 'remove activity' }))
    expect(screen.queryByText('activity')).not.toBeInTheDocument()
  })

  it('提交中禁用编辑', () => {
    renderWithProviders(
      <BridgeSubscriptionEditor
        appliedTopics={[]}
        appliedDomains={[]}
        submitting
        onSubmit={noop}
      />,
    )
    const inputs = screen.getAllByRole('textbox')
    for (const input of inputs) {
      expect(input).toBeDisabled()
    }
    expect(screen.getByRole('button', { name: '应用订阅' })).toBeDisabled()
  })

  it('已生效值未知时明确说明无法查询，避免被当成权威状态', () => {
    renderWithProviders(
      <BridgeSubscriptionEditor
        appliedTopics={[]}
        appliedDomains={[]}
        appliedUnknown
        onSubmit={noop}
      />,
    )
    // 协议只有 PUT 没有查询：必须告诉用户下面列表不是探针当前的真实订阅
    expect(screen.getByText(/无法查询/)).toBeInTheDocument()
  })

  it('已生效值已知时不显示未知提示', () => {
    renderWithProviders(
      <BridgeSubscriptionEditor
        appliedTopics={['activity']}
        appliedDomains={[]}
        appliedUnknown={false}
        onSubmit={noop}
      />,
    )
    expect(screen.queryByText(/无法查询/)).not.toBeInTheDocument()
  })
})
