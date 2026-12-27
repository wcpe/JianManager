import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18n from 'i18next'
import { initReactI18next, I18nextProvider } from 'react-i18next'
import type { ReactNode } from 'react'

import { ConsoleCommandBar } from '@/components/views/console/ConsoleCommandBar'

/** 
 * 命令栏（spec §2.2/§2.3）· 受控视图测。
 *
 * 这些用例锁的是「弃 xterm 输入换原生 input」买到的东西：整行提交、readline 惯用键、
 * 输入法组合期不被打断。旧实现在 xterm `onData` 里手搓这些，全都是坏的。
 * 补全/历史搜索的端到端纵切（含实例控制台联动）由应用侧用例覆盖。
 */
const testI18n = i18n.createInstance()
void testI18n.use(initReactI18next).init({
  lng: 'zh-CN',
  fallbackLng: 'zh-CN',
  resources: {
    'zh-CN': {
      translation: {
        common: { cancel: '取消' },
        instanceDetail: {
          consoleCommandLabel: '控制台命令输入',
          consoleCommandPlaceholder: '输入命令…',
          consoleCommandSend: '发送',
          consoleCommandDisabledPlaceholder: '命令输入已禁用',
          consoleCompletionLabel: '命令补全候选',
          consoleCompletionHint: 'Tab 补全',
          consolePasteMultilineTitle: '多行粘贴',
          consolePasteMultilineDesc: '粘贴了多行内容',
          consolePasteSendAll: '逐行发送',
          consolePasteFirstOnly: '仅首行',
          consolePastePutInInput: '放入输入框',
          consoleHistorySearchTitle: '搜索历史',
          consoleHistorySearchInput: '搜索历史命令',
          consoleHistorySearchPlaceholder: '输入关键字…',
          consoleHistorySearchHint: '↑↓ 选择，Enter 填入',
          consoleHistorySearchEmpty: '没有匹配的历史命令',
          consoleHistorySearchResults: '匹配结果',
          consoleHistorySearchCount: '{{count}} 条匹配',
        },
      },
    },
  },
  interpolation: { escapeValue: false },
})

/** 包内自备渲染：只需 i18n（组件不触达路由与查询）。 */
function renderBar(ui: ReactNode) {
  return render(<I18nextProvider i18n={testI18n}>{ui}</I18nextProvider> as ReactNode)
}

const label = '控制台命令输入'

function setup(props: Partial<React.ComponentProps<typeof ConsoleCommandBar>> = {}) {
  const onSubmit = vi.fn()
  const view = renderBar(<ConsoleCommandBar onSubmit={onSubmit} {...props} />)
  const input = screen.getByRole('textbox', { name: label }) as HTMLInputElement
  return { onSubmit, input, view }
}

describe('多行粘贴按打开对话框前的选区替换命令', () => {
  it.each([
    ['放入输入框', 0, 7, 'one\ntwo', 7],
    ['仅首行', 0, 7, 'one', 3],
    ['放入输入框', 1, 4, 'sone\ntwoold', 8],
    ['仅首行', 1, 4, 'soneold', 4],
    ['放入输入框', 4, 4, 'say one\ntwoold', 11],
    ['仅首行', 4, 4, 'say oneold', 7],
  ] as const)('%s，原选区 %i 到 %i', async (action, start, end, expected, caret) => {
    const user = userEvent.setup()
    const { onSubmit, input } = setup()
    fireEvent.change(input, { target: { value: 'say old' } })
    input.focus()
    input.setSelectionRange(start, end)
    fireEvent.paste(input, { clipboardData: { getData: () => 'one\r\ntwo' } })
    const button = await screen.findByRole('button', { name: action })
    // 对话框获得焦点后，原输入框的选区可能已被浏览器重置。
    input.setSelectionRange(0, 0)
    await user.click(button)
    expect(input).toHaveValue(expected)
    expect([input.selectionStart, input.selectionEnd]).toEqual([caret, caret])
    expect(onSubmit).not.toHaveBeenCalled()
  })
})

describe('ConsoleCommandBar 提交', () => {
  it('Enter 提交整行并清空输入框', async () => {
    const user = userEvent.setup()
    const { onSubmit, input } = setup()

    await user.type(input, 'say hello world{Enter}')

    // 整行一次提交，不是逐字符（旧实现每个字符都往 stdin 走一趟）。
    expect(onSubmit).toHaveBeenCalledTimes(1)
    expect(onSubmit).toHaveBeenCalledWith('say hello world')
    expect(input).toHaveValue('')
  })

  it('提交的行不含换行符（Worker 侧写 stdin 时自己补）', async () => {
    const user = userEvent.setup()
    const { onSubmit, input } = setup()
    await user.type(input, 'stop{Enter}')
    expect(onSubmit.mock.calls[0][0]).toBe('stop')
    expect(onSubmit.mock.calls[0][0]).not.toContain('\n')
  })

  it('空行与纯空白不提交', async () => {
    const user = userEvent.setup()
    const { onSubmit, input } = setup()
    await user.type(input, '{Enter}')
    await user.type(input, '   {Enter}')
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it('「发送」按钮与 Enter 等价；空输入时按钮禁用', async () => {
    const user = userEvent.setup()
    const { onSubmit, input } = setup()
    const send = screen.getByRole('button', { name: '发送' })
    expect(send).toBeDisabled()

    await user.type(input, 'list')
    expect(send).toBeEnabled()
    await user.click(send)
    expect(onSubmit).toHaveBeenCalledWith('list')
  })
})

describe('ConsoleCommandBar 输入法组合期（spec §2.3：中文输入无乱码、无重复回显）', () => {
  it('组合中的 Enter 是「确认候选词」，不得被当成提交', () => {
    const { onSubmit, input } = setup()

    // 模拟中文输入法：组合开始 → 候选未定 → 按 Enter 选词。
    fireEvent.compositionStart(input)
    fireEvent.change(input, { target: { value: 'say 大' } })
    // isComposing 为 true 的 keydown 必须被放行给输入法。
    fireEvent.keyDown(input, { key: 'Enter', isComposing: true })
    expect(onSubmit).not.toHaveBeenCalled()

    // 选词结束后再按 Enter 才提交，且值就是输入法上屏的完整文本（不重复、不乱码）。
    fireEvent.compositionEnd(input)
    fireEvent.change(input, { target: { value: 'say 大家好' } })
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onSubmit).toHaveBeenCalledTimes(1)
    expect(onSubmit).toHaveBeenCalledWith('say 大家好')
  })

  it('组合期的 ↑ 不被历史导航劫持（输入法用 ↑↓ 翻候选页）', () => {
    const { input } = setup({ history: ['earlier-command'] })
    fireEvent.change(input, { target: { value: 'shu' } })
    fireEvent.compositionStart(input)
    fireEvent.keyDown(input, { key: 'ArrowUp', isComposing: true })
    expect(input).toHaveValue('shu')
  })
})

describe('ConsoleCommandBar readline 惯用键', () => {
  it('Ctrl/Cmd+A 全选输入内容，Ctrl+E 移到行尾', async () => {
    const user = userEvent.setup()
    const { input } = setup()
    await user.type(input, 'gamemode creative')

    fireEvent.keyDown(input, { key: 'a', ctrlKey: true })
    expect(input.selectionStart).toBe(0)
    expect(input.selectionEnd).toBe('gamemode creative'.length)

    fireEvent.keyDown(input, { key: 'e', ctrlKey: true })
    expect(input.selectionStart).toBe('gamemode creative'.length)
    expect(input.selectionEnd).toBe('gamemode creative'.length)
  })

  it('Ctrl+U 删到行首（只删光标之前）', async () => {
    const user = userEvent.setup()
    const { input } = setup()
    await user.type(input, 'say hello')
    input.setSelectionRange(4, 4)

    fireEvent.keyDown(input, { key: 'u', ctrlKey: true })
    expect(input).toHaveValue('hello')
    expect(input.selectionStart).toBe(0)
  })

  it('Ctrl+W 往前删一个词，连按逐词后退', async () => {
    const user = userEvent.setup()
    const { input } = setup()
    await user.type(input, 'tp Steve 100 64 100')

    fireEvent.keyDown(input, { key: 'w', ctrlKey: true })
    expect(input).toHaveValue('tp Steve 100 64 ')
    fireEvent.keyDown(input, { key: 'w', ctrlKey: true })
    expect(input).toHaveValue('tp Steve 100 ')
  })

  it('Ctrl+Backspace 与 Alt+Backspace 同为删词（Ctrl+W 被浏览器保留时的可用替代）', async () => {
    const user = userEvent.setup()
    const { input } = setup()
    await user.type(input, 'give Steve stone')

    fireEvent.keyDown(input, { key: 'Backspace', ctrlKey: true })
    expect(input).toHaveValue('give Steve ')

    fireEvent.keyDown(input, { key: 'Backspace', altKey: true })
    expect(input).toHaveValue('give ')
  })

  it('删词从光标位置生效，不动光标之后的内容', async () => {
    const user = userEvent.setup()
    const { input } = setup()
    await user.type(input, 'say alpha beta')
    input.setSelectionRange(9, 9) // 'say alpha| beta'

    fireEvent.keyDown(input, { key: 'w', ctrlKey: true })
    expect(input).toHaveValue('say  beta')
    expect(input.selectionStart).toBe(4)
  })
})

describe('ConsoleCommandBar 命令历史（内存内；持久化/^R 属）', () => {
  it('↑ 回溯到最近一条，再 ↑ 到更早，↓ 回到草稿', () => {
    const { input } = setup({ history: ['first', 'second'] })
    fireEvent.change(input, { target: { value: 'draft' } })

    fireEvent.keyDown(input, { key: 'ArrowUp' })
    expect(input).toHaveValue('second')
    fireEvent.keyDown(input, { key: 'ArrowUp' })
    expect(input).toHaveValue('first')
    // 已到最早，继续 ↑ 不动。
    fireEvent.keyDown(input, { key: 'ArrowUp' })
    expect(input).toHaveValue('first')

    fireEvent.keyDown(input, { key: 'ArrowDown' })
    expect(input).toHaveValue('second')
    fireEvent.keyDown(input, { key: 'ArrowDown' })
    // 回到草稿——草稿不能在历史导航中丢掉。
    expect(input).toHaveValue('draft')
  })

  it('历史为空时 ↑ 不改变输入', () => {
    const { input } = setup()
    fireEvent.change(input, { target: { value: 'typed' } })
    fireEvent.keyDown(input, { key: 'ArrowUp' })
    expect(input).toHaveValue('typed')
  })
})

describe('ConsoleCommandBar 非 RUNNING 禁用（spec §2.2/§2.3）', () => {
  it('disabled 时输入框与发送按钮均禁用，且给出原因与直达动作', () => {
    const onStart = vi.fn()
    setup({
      disabled: true,
      disabledReason: '实例未运行（CRASHED），命令输入已禁用',
      action: (
        <button type="button" onClick={onStart}>
          启动实例
        </button>
      ),
    })

    expect(screen.getByRole('textbox', { name: label })).toBeDisabled()
    expect(screen.getByRole('button', { name: '发送' })).toBeDisabled()
    // 原因与动作必须同时在场：只禁用不解释等于让用户猜。
    expect(screen.getByText('实例未运行（CRASHED），命令输入已禁用')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '启动实例' }))
    expect(onStart).toHaveBeenCalledTimes(1)
  })

  it('disabled 时敲不进字符、也提交不出去', async () => {
    const user = userEvent.setup()
    const { onSubmit, input } = setup({ disabled: true, disabledReason: 'x' })

    await user.type(input, 'stop{Enter}')

    expect(input).toHaveValue('')
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it('未禁用时不显示原因行', () => {
    setup({ disabledReason: '不该出现' })
    expect(screen.queryByText('不该出现')).not.toBeInTheDocument()
  })
})