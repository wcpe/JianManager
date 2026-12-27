import { beforeAll, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { ManagedYamlEditor } from './ManagedYamlEditor'

beforeAll(() => {
  Range.prototype.getClientRects = () =>
    ({ length: 0, item: () => null, [Symbol.iterator]: function* () {} }) as unknown as DOMRectList
  Range.prototype.getBoundingClientRect = () =>
    ({ x: 0, y: 0, width: 0, height: 0, top: 0, left: 0, right: 0, bottom: 0, toJSON: () => ({}) }) as DOMRect
})

describe('ManagedYamlEditor YAML 守卫', () => {
  it('非法 YAML 显示行列并禁用重建注释', () => {
    render(
      <ManagedYamlEditor
        value={'collect: 1\ncollect: 2\n'}
        onChange={() => {}}
        onRegenerate={() => {}}
      />,
    )

    expect(screen.getByTestId('managed-yaml-status-error')).toHaveTextContent('第 2 行第 1 列')
    expect(screen.getByTestId('managed-yaml-regenerate')).toBeDisabled()
  })

  it('合法 YAML 允许重建注释', async () => {
    const user = userEvent.setup()
    const onRegenerate = vi.fn()
    render(
      <ManagedYamlEditor
        value={'# 手写注释\ncollect: 1\n'}
        onChange={() => {}}
        onRegenerate={onRegenerate}
      />,
    )

    await user.click(screen.getByTestId('managed-yaml-regenerate'))
    expect(onRegenerate).toHaveBeenCalledTimes(1)
  })

  it('外部切换配置层不进入撤销历史，当前层的手工编辑仍可撤销', async () => {
    const user = userEvent.setup()
    const onChange = vi.fn()
    const { rerender } = render(
      <ManagedYamlEditor value={'scope: one\n'} onChange={onChange} />,
    )
    const host = await screen.findByTestId('managed-yaml-host')
    await waitFor(() => expect(host.querySelector('.cm-content')).toHaveTextContent('scope: one'))

    rerender(<ManagedYamlEditor value={'scope: two\n'} onChange={onChange} />)
    await waitFor(() => expect(host.querySelector('.cm-content')).toHaveTextContent('scope: two'))
    await user.click(host)
    await user.keyboard('{Control>}z{/Control}')

    expect(host.querySelector('.cm-content')).toHaveTextContent('scope: two')
  })
})
