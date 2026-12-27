import { describe, it, expect, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { Activity } from 'react'
import i18n from 'i18next'
import { initReactI18next, I18nextProvider } from 'react-i18next'
import type { ComponentProps, ReactNode } from 'react'
import { ConfigFileEditor } from '@/components/views/config-explorer/ConfigFileEditor'

/** 
 * 配置编辑器 · 受控视图测。
 *
 * 补的是**注入面契约**：读取态（加载/失败/有数据）、文本模式的编辑器由外壳注入、
 * dirty 上报与关闭/版本入口。取数与写入由应用侧接线层承担，
 * 端到端（含 schema 表单与搜索跳转）由应用侧 `ConfigFileEditor.dom.test.tsx` 覆盖。
 */
const testI18n = i18n.createInstance()
void testI18n.use(initReactI18next).init({
  lng: 'zh-CN',
  fallbackLng: 'zh-CN',
  resources: {
    'zh-CN': {
      translation: {
        common: { loading: '加载中…', save: '保存', cancel: '取消', close: '关闭' },
        configExplorer: {
          reverted: '已还原',
          revert: '撤销',
          invalidInt: '请输入整数',
          crossCheck: '跨文件校验',
          textMode: '原文',
          formMode: '表单',
          modeText: '原文',
          modeForm: '表单',
          versions: '版本',
          commitMsg: '提交说明',
        },
      },
    },
  },
  interpolation: { escapeValue: false },
})

function renderEditor(props: Partial<ComponentProps<typeof ConfigFileEditor>> = {}) {
  const onDirtyChange = vi.fn()
  const onWrite = vi.fn()
  const renderCodeEditor = vi.fn(({ value, onChange }: { value: string; onChange: (v: string) => void }) => (
    <textarea data-testid="injected-editor" value={value} onChange={(e) => onChange(e.target.value)} />
  ))
  const merged = {
    path: 'server.properties',
    name: 'server.properties',
    onClose: vi.fn(),
    onAfterSave: vi.fn(),
    onOpenVersions: vi.fn(),
    onDirtyChange,
    readData: {
      path: 'server.properties',
      content: 'motd=hello',
      format: 'properties',
      fields: [],
      schemaJson: '',
      validation: { valid: true, issues: [] },
    },
    onWrite,
    onWriteFields: vi.fn(),
    onCrossCheck: vi.fn(async () => []),
    renderCodeEditor,
    ...props,
  }
  const editor = (update: Partial<ComponentProps<typeof ConfigFileEditor>> = {}, hidden = false) => (
    <I18nextProvider i18n={testI18n}>
      <Activity mode={hidden ? 'hidden' : 'visible'}>
        <ConfigFileEditor {...merged} {...update} />
      </Activity>
    </I18nextProvider> as ReactNode
  )
  const view = render(editor())
  return {
    ...merged, ...view, onDirtyChange, onWrite, renderCodeEditor,
    update: (...args: Parameters<typeof editor>) => view.rerender(editor(...args)),
  }
}

describe('ConfigFileEditor（单文件配置编辑器受控视图）', () => {
  it('读取中显示加载文案，不渲染编辑器。', () => {
    renderEditor({ readData: undefined, isReadLoading: true })
    expect(screen.getByText('加载中…')).toBeInTheDocument()
    expect(screen.queryByTestId('injected-editor')).toBeNull()
  })

  it('读取失败时显式展示原因，不静默。', () => {
    renderEditor({ readData: undefined, readError: '文件不存在' })
    expect(screen.getByText('文件不存在')).toBeInTheDocument()
  })

  it('文本模式：编辑器由注入的 renderCodeEditor 提供，初值为读取内容。', () => {
    const { renderCodeEditor } = renderEditor()
    expect(renderCodeEditor).toHaveBeenCalled()
    expect(screen.getByTestId('injected-editor')).toHaveValue('motd=hello')
  })

  it('校验有效时展示 valid 徽章。', () => {
    renderEditor()
    expect(screen.getByText('valid')).toBeInTheDocument()
  })

  it('校验失败时展示 invalid 徽章。', () => {
    renderEditor({
      readData: {
        path: 'server.properties',
        content: 'x',
        format: 'properties',
        fields: [],
        schemaJson: '',
        validation: { valid: false, issues: [{ key: 'motd', message: 'bad' } as never] },
      },
    })
    expect(screen.getByText('invalid')).toBeInTheDocument()
  })

  it('响应式布局保留桌面三列，并让手机端头尾与表单字段可换行。', async () => {
    const { container } = renderEditor({
      readData: {
        path: 'server.yml',
        content: 'motd: hello',
        format: 'yaml',
        fields: [{ key: 'motd', value: 'hello', type: 'string' }],
        schemaJson: JSON.stringify({
          name: 'server',
          description: '',
          format: 'yaml',
          fields: {
            motd: { key: 'motd', type: 'string', default: '', description: '' },
          },
        }),
        validation: { valid: true, issues: [] },
      },
    })

    fireEvent.click(screen.getByRole('button', { name: '表单' }))
    await waitFor(() => expect(screen.getByTestId('config-field-row-motd')).toBeInTheDocument())

    expect(screen.getByTestId('config-editor-header')).toHaveClass('flex-wrap')
    expect(screen.getByTestId('config-editor-footer')).toHaveClass('flex-wrap')
    expect(screen.getByTestId('config-field-row-motd')).toHaveClass('sm:grid-cols-3')
    expect(screen.getByPlaceholderText('提交说明')).toHaveClass('basis-full', 'sm:basis-0')
    expect(container.querySelector('#config-field-motd')).toHaveClass('w-full')
  })
})

const server = {
  path: 'server.properties',
  content: 'max-players=20\nonline-mode=true',
  format: 'properties',
  fields: [
    { key: 'max-players', type: 'int', value: '20' },
    { key: 'online-mode', type: 'bool', value: 'true' },
  ],
  schemaJson: JSON.stringify({
    fields: {
      'max-players': { type: 'int', description: '最大在线人数' },
      'online-mode': { type: 'bool', description: '正版验证' },
    },
  }),
  validation: { valid: true, issues: [] },
}
const click = (name: string) => fireEvent.click(screen.getByRole('button', { name }))
const setCapacity = (value: string) => fireEvent.change(screen.getByRole('textbox', { name: /最大在线人数/ }), { target: { value } })

describe('单实例配置编辑器', () => {
  it('加载、失败都保留选文件和版本入口；有字段定义时首次读取直接进入表单', () => {
    const { update, onOpenVersions } = renderEditor({
      workspace: true, filePicker: <button>切换配置文件</button>, readData: undefined, isReadLoading: true,
    })
    expect(screen.getByText('切换配置文件')).toBeInTheDocument()
    expect(screen.getByText('实例根目录')).toBeInTheDocument()
    expect(screen.queryByText('已保存')).toBeNull()
    update({ isReadLoading: false, readError: '读取失败' })
    expect(screen.getByText('切换配置文件')).toBeInTheDocument()
    expect(screen.getByText('读取失败')).toBeInTheDocument()
    click('版本')
    expect(onOpenVersions).toHaveBeenCalledOnce()
    update({ isReadLoading: false, readData: server })
    expect(screen.getByText('max-players')).toBeInTheDocument()
    expect(screen.getByRole('switch', { name: /正版验证/ })).toBeChecked()
    expect(screen.getByText('已保存')).toBeInTheDocument()
    expect(screen.queryByTestId('injected-editor')).toBeNull()
    expect(screen.getByRole('button', { name: '保存配置' })).toBeDisabled()
  })

  it('无字段定义时仅提供原文，按插件路径校验和写入当前草稿', async () => {
    const path = 'plugins/example/config.yml'
    const { onCrossCheck, onWrite } = renderEditor({
      workspace: true, path, name: 'config.yml', readData: { ...server, path, content: 'x: 1', schemaJson: '' },
    })
    expect(screen.getByText('plugins/example')).toBeInTheDocument()
    expect(screen.getByText('该文件仅支持原文编辑')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '表单' })).toBeNull()
    fireEvent.change(screen.getByTestId('injected-editor'), { target: { value: 'x: 2' } })
    await act(async () => { click('跨文件校验') })
    expect(onCrossCheck).toHaveBeenCalledWith({ path, content: 'x: 2' })
    click('保存配置')
    expect(onWrite).toHaveBeenCalledWith({ path, content: 'x: 2', message: '' }, expect.anything())
  })

  it('切模式和撤销前都要求确认，取消时保留脏态和版本说明', () => {
    const { onDirtyChange } = renderEditor({ workspace: true, readData: server })
    setCapacity('abc')
    expect(screen.getByText('请输入整数')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '保存配置' })).toBeDisabled()
    fireEvent.change(screen.getByPlaceholderText('版本说明（选填）'), { target: { value: '扩容' } })
    click('原文')
    expect(screen.getByRole('dialog')).toBeInTheDocument()
    click('取消')
    expect(screen.getByDisplayValue('abc')).toBeInTheDocument()
    expect(screen.getByDisplayValue('扩容')).toBeInTheDocument()
    expect(onDirtyChange).toHaveBeenLastCalledWith(true)
    click('原文')
    click('放弃修改')
    expect(screen.getByTestId('injected-editor')).toHaveValue(server.content)
    expect(onDirtyChange).toHaveBeenLastCalledWith(false)
    fireEvent.change(screen.getByTestId('injected-editor'), { target: { value: 'a=1' } })
    click('撤销')
    expect(screen.getByTestId('injected-editor')).toHaveValue('a=1')
    click('放弃修改')
    expect(screen.getByTestId('injected-editor')).toHaveValue(server.content)
    expect(screen.queryByPlaceholderText('版本说明（选填）')).toBeNull()
  })

  it('后台重读与隐藏恢复都不重置草稿或向切换守卫上报干净', () => {
    const { update, onDirtyChange } = renderEditor({ workspace: true, readData: server })
    setCapacity('30')
    onDirtyChange.mockClear()
    update({}, true)
    update({ readData: { ...server, content: '# new\n' + server.content, schemaJson: '' } })
    expect(screen.getByDisplayValue('30')).toBeInTheDocument()
    expect(screen.getByText('有未保存修改')).toBeInTheDocument()
    expect(onDirtyChange).not.toHaveBeenCalledWith(false)
    update({ path: 'other.yml', readData: { ...server, path: 'other.yml', content: 'x: 1', schemaJson: '' } })
    expect(screen.getByTestId('injected-editor')).toHaveValue('x: 1')
    expect(onDirtyChange).toHaveBeenLastCalledWith(false)
  })

  it('重读失败保留原文和未保存状态，清理已过期的校验反馈', async () => {
    const onCrossCheck = vi.fn(async () => [{ level: 'warning', message: '端口重复' }])
    const { update } = renderEditor({ workspace: true, readData: server, onCrossCheck })
    click('原文')
    const editor = screen.getByTestId('injected-editor')
    fireEvent.change(editor, { target: { value: 'x=1' } })
    await act(async () => { click('跨文件校验') })
    expect(screen.getByText(/端口重复/)).toBeInTheDocument()
    fireEvent.change(editor, { target: { value: 'x=2' } })
    expect(screen.queryByText(/端口重复/)).toBeNull()
    update({ readError: '后台读取失败' })
    expect(screen.getByText('后台读取失败')).toBeInTheDocument()
    expect(screen.getByText('有未保存修改')).toBeInTheDocument()
    expect(screen.getByTestId('injected-editor')).toHaveValue('x=2')
    update({ readData: { ...server, content: 'x=3' } })
    expect(screen.getByTestId('injected-editor')).toHaveValue('x=2')
  })

  it('字段补丁只提交变化项，保存回执和随后的重读不覆盖新编辑', () => {
    const onWriteFields = vi.fn<ComponentProps<typeof ConfigFileEditor>['onWriteFields']>()
    const { update, onDirtyChange, onAfterSave } = renderEditor({ workspace: true, readData: server, onWriteFields })
    fireEvent.click(screen.getByRole('switch'))
    fireEvent.change(screen.getByPlaceholderText('版本说明（选填）'), { target: { value: '修改验证' } })
    click('保存配置')
    expect(onWriteFields).toHaveBeenCalledWith({ path: server.path, fields: { 'online-mode': 'false' }, message: '修改验证' }, expect.anything())
    setCapacity('25')
    act(() => onWriteFields.mock.calls[0]?.[1]?.onSuccess?.())
    expect(onAfterSave).toHaveBeenCalledOnce()
    update({ readData: {
      ...server, content: 'max-players=20\nonline-mode=false',
      fields: server.fields.map((f) => f.key === 'online-mode' ? { ...f, value: 'false' } : f),
    } })
    expect(screen.getByDisplayValue('25')).toBeInTheDocument()
    expect(onDirtyChange).toHaveBeenLastCalledWith(true)
    click('保存配置')
    expect(onWriteFields).toHaveBeenLastCalledWith({ path: server.path, fields: { 'max-players': '25' }, message: '' }, expect.anything())
    act(() => onWriteFields.mock.calls[1]?.[1]?.onSuccess?.())
    expect(onDirtyChange).toHaveBeenLastCalledWith(false)
    expect(screen.getByText('已保存')).toBeInTheDocument()
    setCapacity('20')
    expect(onDirtyChange).toHaveBeenLastCalledWith(true)
  })
})
