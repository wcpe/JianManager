import { Activity, useState } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import GenericConfigSegment from './GenericConfigSegment'

// 只替换依赖布局测量的文本控件，真实编辑器负责草稿、保活和版本联动。
vi.mock('@/components/explorer/editor/CodeEditor', () => ({
  default: ({ value, onChange }: { value: string; onChange: (value: string) => void }) => (
    <textarea aria-label="草稿" value={value} onChange={(event) => onChange(event.target.value)} />
  ),
}))

const main = 'server.properties'
const first = 'plugins/One/config.yml'
const second = 'plugins/Two/config.yml'
const endpoint = API('/instances/:id/configs/discover')
const discover = (paths: string[], truncated = false) => {
  server.use(http.get(endpoint, () => HttpResponse.json({
    files: paths.map((path) => ({ path, supported: path === main })), truncated,
  })))
}
const button = (name: string) => screen.getByRole('button', { name })
const editor = () => within(screen.getByTestId('config-editor-header'))

/** 模拟页签保活与插件入口，重复点击同一路径也会发出新请求。 */
function Tabs() {
  const [hidden, setHidden] = useState(false)
  const [request, setRequest] = useState<{ path: string }>()
  return (
    <>
      <button onClick={() => setHidden(!hidden)}>切换页签</button>
      <button onClick={() => { setHidden(false); setRequest({ path: second }) }}>插件跳转</button>
      <Activity mode={hidden ? 'hidden' : 'visible'}>
        <GenericConfigSegment instanceId={1} openRequest={request} />
      </Activity>
    </>
  )
}

describe('实例配置工作区', () => {
  beforeEach(() => {
    loginMockUser()
    discover([first, 'config/paper.yml', second, main])
    server.use(http.get(API('/instances/:id/configs/read'), ({ request }) => HttpResponse.json({
      path: new URL(request.url).searchParams.get('path'), content: '', fields: [], schemaJson: '',
      validation: { valid: true, issues: [] },
    })))
  })

  it('优先主要配置，按路径过滤同名插件文件，过滤及取消切换都保留草稿', async () => {
    const user = userEvent.setup()
    renderWithProviders(<GenericConfigSegment instanceId={1} />)
    await user.type(await screen.findByLabelText('草稿'), '修改')
    expect(editor().getByTitle(main)).toBeInTheDocument()
    expect(screen.getByText('服务端')).toBeInTheDocument()
    expect(screen.getByText('插件配置')).toBeInTheDocument()
    expect(button(first)).toHaveTextContent('One')
    expect(button(second)).toHaveTextContent('Two')
    const search = screen.getByRole('searchbox', { name: '搜索配置文件' })
    fireEvent.change(search, { target: { value: 'xxx' } })
    expect(screen.getByText('没有匹配的文件')).toBeInTheDocument()
    fireEvent.change(search, { target: { value: 'TWO/config' } })
    expect(screen.queryByRole('button', { name: first })).toBeNull()
    await user.click(button(second))
    await user.click(button('取消'))
    expect(screen.getByDisplayValue('修改')).toBeInTheDocument()
    await user.click(button(second))
    await user.click(button('放弃修改并切换'))
    expect(editor().getByTitle(second)).toBeInTheDocument()
    expect(await screen.findByLabelText('草稿')).toHaveValue('')
  })

  it('关闭须确认，关闭后不自动选回首项，手机弹层仍可搜索并打开文件', async () => {
    const user = userEvent.setup()
    renderWithProviders(<GenericConfigSegment instanceId={1} openRequest={{ path: second }} />)
    await user.type(await screen.findByLabelText('草稿'), '修改')
    expect(editor().getByTitle(second)).toBeInTheDocument()
    expect(editor().getByRole('button', { name: '切换配置文件' })).toBeInTheDocument()
    await user.click(editor().getByRole('button', { name: /关闭/ }))
    await user.click(button('取消'))
    expect(screen.getByDisplayValue('修改')).toBeInTheDocument()
    await user.click(editor().getByRole('button', { name: /关闭/ }))
    await user.click(button('放弃修改并关闭'))
    expect(screen.queryByTestId('config-editor-header')).toBeNull()
    await user.click(button('选择配置文件'))
    const picker = within(screen.getByRole('dialog', { name: '选择配置文件' }))
    await user.type(picker.getByRole('searchbox'), 'One')
    await user.click(picker.getByRole('button', { name: first }))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(editor().getByTitle(first)).toBeInTheDocument()
  })

  it('保活恢复后外部请求也走守卫，取消后不重放，同路径新请求可继续切换', async () => {
    const user = userEvent.setup()
    renderWithProviders(<Tabs />)
    await user.type(await screen.findByLabelText('草稿'), '保留')
    await user.click(button('切换页签'))
    await user.click(button('插件跳转'))
    await user.click(await screen.findByRole('button', { name: '取消' }))
    await user.click(button('切换页签'))
    await user.click(button('切换页签'))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.getByDisplayValue('保留')).toBeInTheDocument()
    await user.click(button('插件跳转'))
    await user.click(button('放弃修改并切换'))
    expect(editor().getByTitle(second)).toBeInTheDocument()
    await user.click(button(first))
    expect(editor().getByTitle(first)).toBeInTheDocument()
  })

  it('外部完整路径不存在时明确提示，不选同名文件也不回落到默认配置', async () => {
    const path = 'plugins/Missing/config.yml'
    renderWithProviders(<GenericConfigSegment instanceId={1} openRequest={{ path }} />)
    expect(await screen.findByRole('alert')).toHaveTextContent(path)
    expect(screen.queryByTestId('config-editor-header')).toBeNull()
    fireEvent.click(button(first))
    expect(editor().getByTitle(first)).toBeInTheDocument()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('显示加载、发现错误和重试后空态', async () => {
    server.use(http.get(endpoint, () => HttpResponse.json({ message: '离线' }, { status: 422 })))
    renderWithProviders(<GenericConfigSegment instanceId={1} />)
    expect(screen.getByText(/加载中/)).toBeInTheDocument()
    expect(await screen.findByRole('alert')).toHaveTextContent('加载配置文件列表失败')
    discover([])
    fireEvent.click(button('重试'))
    expect(await screen.findByText('未发现可管理的配置文件')).toBeInTheDocument()
    expect(screen.queryByTestId('config-editor-header')).toBeNull()
  })

  it('提示截断并分批渲染，搜索范围仍包含尚未渲染的文件', async () => {
    const paths = Array.from({ length: 320 }, (_, i) => `plugins/Test/${i}.yml`)
    discover(paths, true)
    renderWithProviders(<GenericConfigSegment instanceId={1} />)
    expect(await screen.findByText('仅显示部分配置文件')).toBeInTheDocument()
    const count = screen.getAllByRole('button', { name: /^plugins\// }).length
    expect(count).toBeLessThan(320)
    fireEvent.click(button('显示更多'))
    expect(screen.getAllByRole('button', { name: /^plugins\// }).length).toBeGreaterThan(count)
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: '319.yml' } })
    expect(button('plugins/Test/319.yml')).toBeInTheDocument()
  })

  it('有草稿时仍可查看历史和对比，但回滚被禁用；改回原值后恢复回滚入口', async () => {
    const user = userEvent.setup()
    renderWithProviders(<GenericConfigSegment instanceId={1} />)
    await user.type(await screen.findByLabelText('草稿'), '保留')
    await user.click(button('历史版本'))
    await screen.findByText('#1')
    expect(screen.getByText('请先保存或撤销当前修改，再回滚版本。')).toBeInTheDocument()
    for (const action of screen.getAllByRole('button', { name: '回滚' })) expect(action).toBeDisabled()
    expect(screen.getAllByRole('button', { name: '从' })[0]).toBeEnabled()
    await user.keyboard('{Escape}')
    await user.clear(screen.getByDisplayValue('保留'))
    await user.click(button('历史版本'))
    await screen.findByText('#1')
    expect(screen.getAllByRole('button', { name: '回滚' })[0]).toBeEnabled()
  })
})
