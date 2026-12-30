import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { renderWithProviders } from '@/test/render'
import { CacheLimitEditor, NodeProxyEditor } from './NodeConfigEditors'

describe('节点分区和快捷编辑共用的表单', () => {
  it('无效容量不能保存，降低到当前占用以下要先确认，取消不写入', async () => {
    const user = userEvent.setup()
    const save = vi.fn(async () => true)
    renderWithProviders(<CacheLimitEditor cap={0} used={2 * 1024 ** 3} saving={false} onSave={save} />)
    const cap = screen.getByLabelText('上限(GB)')
    const submit = screen.getByRole('button', { name: '保存' })
    for (const value of ['-1', '2 GB', '1.2.3', '']) {
      fireEvent.change(cap, { target: { value } })
      expect(submit).toBeDisabled()
    }
    fireEvent.change(cap, { target: { value: '1.5' } })
    await user.click(submit)
    await user.click(within(await screen.findByRole('dialog')).getByText('取消'))
    expect(save).not.toHaveBeenCalled()
    await user.click(submit)
    await user.click(within(await screen.findByRole('dialog')).getByText('保存'))
    expect(save).toHaveBeenCalledExactlyOnceWith(1610612736)
  })

  it('修改免代理列表时保留源地址，只有用户输入新地址时才替换', async () => {
    const current = { mode: 'custom' as const, url: 'http://proxy.example.com:8080', noProxy: 'localhost', globalDefaultUrl: '' }
    const save = vi.fn(async () => true)
    renderWithProviders(<NodeProxyEditor current={current} onSave={save} saving={false} />)
    const input = screen.getByDisplayValue(current.url)
    const submit = screen.getByRole('button', { name: '保存' })
    fireEvent.change(screen.getByDisplayValue('localhost'), { target: { value: 'example.com' } })
    fireEvent.click(submit)
    await waitFor(() => expect(submit).toBeDisabled())
    expect(save).toHaveBeenCalledExactlyOnceWith({ mode: 'custom', url: current.url, noProxy: 'example.com', keepUrl: true })
    fireEvent.change(input, { target: { value: 'missing-host' } })
    expect(submit).toBeDisabled()
    fireEvent.change(input, { target: { value: 'socks5://proxy.example.com:8081' } })
    fireEvent.click(submit)
    await waitFor(() => expect(submit).toBeDisabled())
    expect(save).toHaveBeenLastCalledWith({ mode: 'custom', url: 'socks5://proxy.example.com:8081', noProxy: 'localhost', keepUrl: false })
  })
})
