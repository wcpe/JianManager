import { describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18n from 'i18next'
import { initReactI18next, I18nextProvider } from 'react-i18next'
import type { ReactNode } from 'react'
import InstanceBatchBar from '@/components/views/instances/InstanceBatchBar'

/**
 * 业务批量命令入口的接线测试。
 *
 * 断言的是**装配语义**而非面板内部：面板本身有独立测试，这里只确认
 * 「插槽给了才有入口、没给就没有入口」与「打开后渲染的是注入的内容」。
 * 这条约束很重要——没有装配业务桥的部署不该看到点不动的按钮。
 */
const testI18n = i18n.createInstance()
void testI18n.use(initReactI18next).init({
  lng: 'zh-CN',
  fallbackLng: 'zh-CN',
  interpolation: { escapeValue: false },
  resources: {
    'zh-CN': {
      translation: {
        instanceBatch: {
          selected: '已选 {{count}} 个',
          clear: '清空',
          command: '下发命令',
          commandPlaceholder: '下发命令',
          start: '批量启动',
          stop: '批量停止',
          restart: '批量重启',
          kill: '批量强制关服',
          selectFirst: '请先选择实例',
          commandEmpty: '请先输入命令',
        },
        rolling: { open: '滚动编排' },
        businessBatch: { open: '业务批量命令', title: '业务批量命令', subtitle: '批量下发' },
      },
    },
  },
})

function Wrapper({ children }: { children: ReactNode }) {
  return <I18nextProvider i18n={testI18n}>{children}</I18nextProvider>
}

describe('InstanceBatchBar（业务批量命令入口）', () => {
  const selected = [{ id: 1, name: 's1', status: 'RUNNING' }]

  it('未注入插槽时不渲染业务批量入口', async () => {
    const user = userEvent.setup()
    render(
      <InstanceBatchBar
        selected={selected}
        onClear={vi.fn()}
        onRetainFailed={vi.fn()}
        onRun={vi.fn()}
        notify={vi.fn()}
      />,
      { wrapper: Wrapper },
    )
    await user.click(screen.getByRole('button', { name: '更多批量操作' }))
    expect(screen.getByRole('menuitem', { name: '滚动编排' })).toBeVisible()
    expect(screen.queryByTestId('instance-batch-business')).toBeNull()
  })

  it('注入插槽后出现入口，点击后渲染注入内容', async () => {
    const user = userEvent.setup()
    render(
      <InstanceBatchBar
        selected={selected}
        onClear={vi.fn()}
        onRetainFailed={vi.fn()}
        onRun={vi.fn()}
        notify={vi.fn()}
        businessBatchDialog={() => <div>批量命令面板占位</div>}
      />,
      { wrapper: Wrapper },
    )

    await user.click(screen.getByRole('button', { name: '更多批量操作' }))
    await user.click(screen.getByRole('menuitem', { name: '业务批量命令' }))

    expect(await screen.findByText('批量命令面板占位')).toBeInTheDocument()
  })

  it('未选实例时业务批量入口禁用', () => {
    render(
      <InstanceBatchBar
        selected={[]}
        onClear={vi.fn()}
        onRetainFailed={vi.fn()}
        onRun={vi.fn()}
        notify={vi.fn()}
        businessBatchDialog={() => <div>批量命令面板占位</div>}
      />,
      { wrapper: Wrapper },
    )
    expect(screen.getByRole('button', { name: '更多批量操作' })).toBeDisabled()
    expect(screen.queryByTestId('instance-batch-business')).toBeNull()
  })
})
