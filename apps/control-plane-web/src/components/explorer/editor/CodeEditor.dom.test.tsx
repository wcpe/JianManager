import { beforeAll, beforeEach, describe, expect, it } from 'vitest'
import { act, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import CodeEditor from './CodeEditor'
import { useThemeStore } from '@/stores/theme'

beforeAll(() => {
  if (!('getClientRects' in Range.prototype)) {
    ;(Range.prototype as unknown as { getClientRects: () => DOMRectList }).getClientRects = () =>
      ({ length: 0, item: () => null, [Symbol.iterator]: function* () {} }) as unknown as DOMRectList
  } else {
    Range.prototype.getClientRects = () =>
      ({ length: 0, item: () => null, [Symbol.iterator]: function* () {} }) as unknown as DOMRectList
  }
  Range.prototype.getBoundingClientRect = () =>
    ({ x: 0, y: 0, width: 0, height: 0, top: 0, left: 0, right: 0, bottom: 0, toJSON: () => ({}) }) as DOMRect
})

beforeEach(() => {
  localStorage.clear()
  document.documentElement.classList.remove('light', 'dark')
  act(() => useThemeStore.getState().setTheme('light'))
})

describe('CodeEditor 主题', () => {
  it('跟随全局暗色模式应用编辑器主题状态', async () => {
    act(() => useThemeStore.getState().setTheme('dark'))

    const { container } = render(<CodeEditor value="motd=hello" filename="server.properties" />)

    await waitFor(() =>
      expect(container.querySelector('[data-editor-theme]')).toHaveAttribute('data-editor-theme', 'dark'),
    )
  })

  it('从暗色切回亮色时同步编辑器主题状态', async () => {
    act(() => useThemeStore.getState().setTheme('dark'))
    const { container } = render(<CodeEditor value="motd=hello" filename="server.properties" />)
    await waitFor(() =>
      expect(container.querySelector('[data-editor-theme]')).toHaveAttribute('data-editor-theme', 'dark'),
    )

    act(() => useThemeStore.getState().setTheme('light'))

    await waitFor(() =>
      expect(container.querySelector('[data-editor-theme]')).toHaveAttribute('data-editor-theme', 'light'),
    )
  })
})

/** 取 CodeMirror 的正文容器。 */
function cmContent(container: HTMLElement): HTMLElement {
  const el = container.querySelector('.cm-content')
  if (!el) throw new Error('CodeMirror .cm-content 未挂载')
  return el as HTMLElement
}

/** 受控用法：外部 state 持有 value，编辑器经 onChange 上报。 */
function Controlled({ initial }: { initial: string }) {
  const [value, setValue] = useState(initial)
  // PROBE：onChange 故意不回写，模拟「完全非受控」，用于判断丢字符是否源于回灌。
  return (
    <>
      <CodeEditor value={value} filename="server.properties" onChange={setValue} />
      <button type="button" onClick={() => setValue(initial)}>
        reset
      </button>
    </>
  )
}

describe('CodeEditor 受控同步', () => {
  /** 
   * 外部把文档改短（撤销 / 回滚 / 重新读文件）必须真正生效。
   *
   * 与「连续输入不丢字符」是一对反向约束：那条要求「父层滞后回传的旧值不得覆盖新输入」，
   * 这条要求「外部确实要缩短文档时必须缩短」。两者都表现为「传入值比当前文档少一段」，
   * 仅凭内容形状无法区分——若实现用形状判断代替来源标记，编辑器会跳过这次回灌，
   * 界面继续显示已撤销的内容，随后保存会把多余内容写回文件。
   */
  it('外部改短文档时应真正回退正文', async () => {
    const { container } = render(<Controlled initial="alpha" />)
    const content = cmContent(container)
    await waitFor(() => expect(content.textContent).toContain('alpha'))

    const user = userEvent.setup()
    content.focus()
    await user.type(content, 'ZZZ')
    // 字符可能插在光标处（此处为文档开头），故按「三个 Z 都在」断言，不假定位置。
    await waitFor(() => expect(cmContent(container).textContent).toBe('ZZZalpha'))

    // 外部重置回初始值（等价于撤销 / 回滚）：正文必须真的变回 alpha。
    await user.click(screen.getByRole('button', { name: 'reset' }))
    await waitFor(() => expect(cmContent(container).textContent).toBe('alpha'))
  })

  it('连续输入不应丢字符', async () => {
    const { container } = render(<Controlled initial="alpha" />)
    const content = cmContent(container)
    await waitFor(() => expect(content.textContent).toContain('alpha'))

    const user = userEvent.setup()
    content.focus()
    // 关掉 user-event 的按键间隔，逼出「父层 state 落后于编辑器」的那一帧。
    await user.type(content, 'ZZZ', { delay: null })
    await waitFor(() => expect(cmContent(container).textContent).toBe('ZZZalpha'))
  })
})
