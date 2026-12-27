import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { renderWithProviders } from '@/test/render'
import { loginMockUser } from '@/test/auth'
import { server } from '@jianmanager/devmock/server'
import { API } from '@jianmanager/devmock/api'
import InstanceConfigSurfacePanel from './InstanceConfigSurfacePanel'

/** 渲染实例 1 的关键配置面板（假后端种子：query.port 内联、motd 文件引用）。 */
function renderPanel() {
  loginMockUser()
  const user = userEvent.setup()
  renderWithProviders(<InstanceConfigSurfacePanel instanceId={1} />)
  return { user }
}

describe('InstanceConfigSurfacePanel（配置源明面化）', () => {
  it('明面展示受管项：内联项可编辑、文件引用项只读展示生效值', async () => {
    renderPanel()

    const inlineRow = await screen.findByTestId('config-surface-row-props.query.port')
    expect(within(inlineRow).getByLabelText('Query 监听端口')).toHaveValue(25566)

    const fileRow = screen.getByTestId('config-surface-row-props.motd')
    // file 项只读展示解析生效值，且不提供内联输入。
    expect(within(fileRow).getByText('A Mock Minecraft Server')).toBeInTheDocument()
    expect(within(fileRow).queryByLabelText('服务器描述')).toBeNull()
  })

  it('内联改值并保存：提交后刷新呈现新值', async () => {
    const { user } = renderPanel()

    const input = within(await screen.findByTestId('config-surface-row-props.query.port')).getByLabelText('Query 监听端口')
    await user.clear(input)
    await user.type(input, '25577')
    await user.click(screen.getByTestId('config-surface-save'))

    await waitFor(() =>
      expect(within(screen.getByTestId('config-surface-row-props.query.port')).getByLabelText('Query 监听端口')).toHaveValue(25577),
    )
  })

  it('把文件引用项切为内联并提交 source=inline（以文件现值为初值，不清空）', async () => {
    const { user } = renderPanel()
    let captured: unknown = null
    server.use(
      http.put(API('/instances/1/configs/surface'), async ({ request }) => {
        captured = await request.json()
        return HttpResponse.json({ items: [] })
      }),
    )

    const row = await screen.findByTestId('config-surface-row-props.motd')
    // 文件中立开关：点「内联」后该行出现可编辑输入。
    await user.click(within(row).getByRole('button', { name: '内联' }))
    const input = within(row).getByLabelText('服务器描述')
    expect(input).toBeInTheDocument()
    // file→inline 以文件当前生效值预填，避免破坏性写入空值。
    expect(input).toHaveValue('A Mock Minecraft Server')

    await user.click(screen.getByTestId('config-surface-save'))
    await waitFor(() =>
      expect(captured).toEqual({
        items: [{ itemKey: 'props.motd', source: 'inline', inlineValue: 'A Mock Minecraft Server' }],
      }),
    )
  })

  it('文件引用打开预览小窗：默认只读，可切换编辑并保存文件', async () => {
    const { user } = renderPanel()
    const row = await screen.findByTestId('config-surface-row-props.motd')
    await user.click(within(row).getByRole('button', { name: '打开文件' }))

    const dialog = await screen.findByRole('dialog')
    const content = within(dialog).getByLabelText('文件内容')
    expect(content).toHaveAttribute('readonly')
    expect(content).toHaveValue('motd=A Minecraft Server\nmax-players=20\nonline-mode=true\n')

    await user.click(within(dialog).getByRole('button', { name: '编辑文件' }))
    await user.clear(content)
    await user.type(content, 'Edited from surface')
    expect(within(dialog).getByRole('button', { name: '保存' })).toBeEnabled()
    await user.click(within(dialog).getByRole('button', { name: '保存' }))
    await waitFor(() => expect(within(dialog).getByRole('button', { name: '编辑文件' })).toBeEnabled())
  })

  it('文件保存期间继续编辑，回执仅确认已提交的内容，后续输入仍可再次保存', async () => {
    let release!: () => void
    const hold = new Promise<void>((resolve) => { release = resolve })
    const writes: string[] = []
    let saved = 'first'
    server.use(
      http.get(API('/instances/1/files/read'), () => HttpResponse.text(saved)),
      http.post(API('/instances/1/files/write'), async ({ request }) => {
        const { content } = await request.json() as { content: string }
        writes.push(content)
        await hold
        saved = content
        return HttpResponse.json({ success: true })
      }),
    )
    const { user } = renderPanel()
    const row = await screen.findByTestId('config-surface-row-props.motd')
    await user.click(within(row).getByRole('button', { name: '打开文件' }))
    const dialog = within(await screen.findByRole('dialog'))
    const content = dialog.getByLabelText('文件内容')
    await waitFor(() => expect(content).toHaveValue('first'))
    await user.click(dialog.getByRole('button', { name: '编辑文件' }))
    await user.clear(content)
    await user.type(content, 'submitted')
    await user.click(dialog.getByRole('button', { name: '保存' }))
    try {
      await waitFor(() => expect(writes).toEqual(['submitted']))
      await user.type(content, '-extra')
      expect(content).toHaveValue('submitted-extra')
    } finally {
      release()
    }
    await waitFor(() => expect(dialog.getByRole('button', { name: '保存' })).toBeEnabled())
    expect(content).not.toHaveAttribute('readonly')
    expect(content).toHaveValue('submitted-extra')
    await user.click(dialog.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(content).toHaveAttribute('readonly'))
    expect(content).toHaveValue('submitted-extra')
    expect(writes).toEqual(['submitted', 'submitted-extra'])
  })

  it('写入失败保留清空后的草稿，可以直接重试', async () => {
    const writes: string[] = []
    server.use(
      http.get(API('/instances/1/files/read'), () => HttpResponse.text(writes.length < 2 ? 'before' : '')),
      http.post(API('/instances/1/files/write'), async ({ request }) => {
        const { content } = await request.json() as { content: string }
        writes.push(content)
        return writes.length === 1
          ? HttpResponse.json({ message: '写入失败' }, { status: 500 })
          : HttpResponse.json({ success: true })
      }),
    )
    const { user } = renderPanel()
    const row = await screen.findByTestId('config-surface-row-props.motd')
    await user.click(within(row).getByRole('button', { name: '打开文件' }))
    const dialog = within(await screen.findByRole('dialog'))
    const content = await dialog.findByDisplayValue('before')
    await user.click(dialog.getByRole('button', { name: '编辑文件' }))
    await user.clear(content)
    await user.click(dialog.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(writes).toEqual(['']))
    await waitFor(() => expect(dialog.getByRole('button', { name: '保存' })).toBeEnabled())
    expect(content).toHaveValue('')
    await user.click(dialog.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(content).toHaveAttribute('readonly'))
    expect(content).toHaveValue('')
    expect(writes).toEqual(['', ''])
  })

  it('无改动时保存按钮禁用', async () => {
    renderPanel()
    await screen.findByTestId('config-surface-panel')
    expect(screen.getByTestId('config-surface-save')).toBeDisabled()
  })

  it('文件现值不可用（读取失败）时切内联并保存不发送 inlineValue（交后端迁移兜底，避免破坏性写入）', async () => {
    server.use(
      http.get(API('/instances/1/configs/surface'), () =>
        HttpResponse.json({
          items: [
            {
              itemKey: 'props.motd', source: 'file', registered: true, filePath: 'server.properties',
              fileKey: 'motd', effectiveValue: '', effectiveSource: 'file', editable: false,
              group: '展示与容量', description: '服务器描述', type: 'string', previewError: '节点离线，无法读取文件',
            },
          ],
        }),
      ),
    )
    let captured: unknown = null
    server.use(
      http.put(API('/instances/1/configs/surface'), async ({ request }) => {
        captured = await request.json()
        return HttpResponse.json({ items: [] })
      }),
    )
    const { user } = renderPanel()

    const row = await screen.findByTestId('config-surface-row-props.motd')
    await user.click(within(row).getByRole('button', { name: '内联' }))
    await user.click(screen.getByTestId('config-surface-save'))

    // 不发送 inlineValue（置 nil），后端 file→inline 迁移读取文件现值兜底。
    await waitFor(() =>
      expect(captured).toEqual({ items: [{ itemKey: 'props.motd', source: 'inline' }] }),
    )
  })
})
