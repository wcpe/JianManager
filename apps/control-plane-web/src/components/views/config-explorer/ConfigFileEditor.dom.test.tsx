import { describe, it, expect, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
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
        common: { loading: '加载中…', save: '保存' },
        configExplorer: {
          reverted: '已还原',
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
  const view = render(
    <I18nextProvider i18n={testI18n}>
      <ConfigFileEditor {...(merged as ComponentProps<typeof ConfigFileEditor>)} />
    </I18nextProvider> as ReactNode,
  )
  return { ...merged, ...view, onDirtyChange, onWrite, renderCodeEditor }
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
