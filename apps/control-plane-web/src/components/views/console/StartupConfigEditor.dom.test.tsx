import { describe, expect, it, vi } from 'vitest'
import { useState } from 'react'
import { fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18n from 'i18next'
import { initReactI18next, I18nextProvider } from 'react-i18next'
import { StartupConfigEditor } from '@/components/views/console/StartupConfigEditor'
import { deriveLaunchCommand, validateLaunchSpec } from '@/components/views/console/startup-config'

const testI18n = i18n.createInstance()
void testI18n.use(initReactI18next).init({
  lng: 'zh-CN',
  resources: {
    'zh-CN': {
      translation: {
        configSurface: {
          startupCommandLabel: '服务端启动命令',
          startupCommandHint: '支持多行编辑；保存后将在下次启动时生效。',
          startupStructuredMode: '结构化编辑',
          startupJsonMode: 'JSON 编辑',
          startupFormatJson: '格式化',
          startupRestoreJson: '还原',
          startupLaunchSpecLabel: '结构化启动规格 JSON',
          startupCoreJar: '核心 Jar',
          startupMemoryMb: '内存（MB）',
          startupJvmArgs: 'JVM 参数（每行一个）',
          startupExtraArgs: '服务端参数（每行一个）',
          startupOmitNogui: '不附加 nogui',
          startupFinalCommand: '最终启动命令预览',
          startupFinalCommandUnavailable: '无法生成：请修正启动规格 JSON。',
          startupLaunchSpecJsonError: '启动规格必须是合法 JSON。',
          startupLaunchSpecObjectError: '启动规格必须是 JSON 对象。',
          startupLaunchSpecCoreJarRequired: '启动规格必须填写 coreJar。',
          startupLaunchSpecCoreJarError: 'coreJar 必须是字符串。',
          startupLaunchSpecMemoryError: 'memoryMb 必须是非负整数。',
          startupLaunchSpecArrayError: 'JVM 参数、argfile 和服务端参数必须是字符串数组。',
          startupLaunchSpecNoguiError: 'omitNogui 必须是布尔值。',
        },
      },
    },
  },
  interpolation: { escapeValue: false },
})

function renderEditor(value: string, onChange = vi.fn(), onValidationChange = vi.fn()) {
  function Harness() {
    const [draft, setDraft] = useState(value)
    return (
      <I18nextProvider i18n={testI18n}>
        <StartupConfigEditor
          itemKey="startup.launchSpec"
          value={draft}
          onChange={(next) => {
            onChange(next)
            setDraft(next)
          }}
          onValidationChange={onValidationChange}
        />
      </I18nextProvider>
    )
  }
  render(<Harness />)
  return { onChange, onValidationChange }
}

describe('StartupConfigEditor', () => {
  it('校验 JSON 并派生最终命令预览。', () => {
    const spec = '{"memoryMb":2048,"jvmArgs":["-XX:+UseG1GC"],"coreJar":"server.jar","extraArgs":["--demo"]}'
    expect(validateLaunchSpec(spec).valid).toBe(true)
    expect(deriveLaunchCommand(validateLaunchSpec(spec).spec)).toBe('java -Xms2048M -Xmx2048M -XX:+UseG1GC -jar server.jar nogui --demo')

    renderEditor(spec)
    expect(screen.getByTestId('startup-final-command')).toHaveTextContent('java -Xms2048M -Xmx2048M -XX:+UseG1GC -jar server.jar nogui --demo')
    expect(screen.getByLabelText('核心 Jar')).toHaveValue('server.jar')
  })

  it('缺省或 null 的参数数组按空数组归一化，并生成基础最终命令。', () => {
    const missing = validateLaunchSpec('{"coreJar":"server.jar"}')
    expect(missing.valid).toBe(true)
    expect(missing.spec?.jvmArgs).toEqual([])
    expect(missing.spec?.javaArgFiles).toEqual([])
    expect(missing.spec?.extraArgs).toEqual([])
    expect(deriveLaunchCommand(missing.spec)).toBe('java -jar server.jar nogui')

    const nullable = validateLaunchSpec('{"coreJar":"server.jar","jvmArgs":null,"javaArgFiles":null,"extraArgs":null}')
    expect(nullable.valid).toBe(true)
    expect(nullable.spec?.jvmArgs).toEqual([])
    expect(nullable.spec?.javaArgFiles).toEqual([])
    expect(nullable.spec?.extraArgs).toEqual([])
    expect(deriveLaunchCommand(nullable.spec)).toBe('java -jar server.jar nogui')
  })

  it('参数数组为真正非法类型时拒绝启动规格。', () => {
    for (const raw of [
      '{"coreJar":"server.jar","jvmArgs":"-Xmx2G"}',
      '{"coreJar":"server.jar","javaArgFiles":[42]}',
      '{"coreJar":"server.jar","extraArgs":{}}',
    ]) {
      const result = validateLaunchSpec(raw)
      expect(result.valid).toBe(false)
      expect(result.error).toBe('configSurface.startupLaunchSpecArrayError')
    }
  })

  it('合法 argfile 数组参与最终命令派生并保留空格引用。', () => {
    const result = validateLaunchSpec('{"coreJar":"server.jar","javaArgFiles":["libraries/server args.txt"],"omitNogui":true}')
    expect(result.valid).toBe(true)
    expect(deriveLaunchCommand(result.spec)).toBe('java @"libraries/server args.txt"')
  })

  it('JSON 非法时显示错误并通知父级阻止保存。', async () => {
    const user = userEvent.setup()
    const { onValidationChange } = renderEditor('{"coreJar":"server.jar"}')
    await user.click(screen.getByTestId('startup-launch-spec-json-mode'))
    const editor = screen.getByTestId('startup-launch-spec-json')
    await user.clear(editor)
    fireEvent.change(editor, { target: { value: '{bad' } })

    expect(screen.getByRole('alert')).toHaveTextContent('启动规格必须是合法 JSON。')
    expect(onValidationChange).toHaveBeenLastCalledWith(false)
  })

  it('格式化和还原按钮保持原始 JSON 内容契约。', async () => {
    const user = userEvent.setup()
    const raw = '{"coreJar":"server.jar","memoryMb":1024}'
    const { onChange } = renderEditor(raw)
    await user.click(screen.getByTestId('startup-launch-spec-json-mode'))
    await user.click(screen.getByRole('button', { name: '格式化' }))
    expect(onChange).toHaveBeenLastCalledWith(JSON.stringify(validateLaunchSpec(raw).spec, null, 2))
    await user.click(screen.getByRole('button', { name: '还原' }))
    expect(onChange).toHaveBeenLastCalledWith(raw)
  })

  it('启动命令使用多行文本编辑。', () => {
    const onChange = vi.fn()
    render(
      <I18nextProvider i18n={testI18n}>
        <StartupConfigEditor itemKey="startup.command" value="java -jar server.jar" onChange={onChange} />
      </I18nextProvider>,
    )
    expect(screen.getByTestId('startup-command-editor')).toBeInTheDocument()
  })
})
