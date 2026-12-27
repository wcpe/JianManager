import { useEffect, useRef } from 'react'
import { EditorState, EditorSelection, type Extension } from '@codemirror/state'
import {
  EditorView,
  lineNumbers,
  keymap,
  drawSelection,
  highlightActiveLine,
  highlightActiveLineGutter,
} from '@codemirror/view'
import {
  defaultKeymap,
  history,
  historyKeymap,
  insertTab,
} from '@codemirror/commands'
import {
  syntaxHighlighting,
  defaultHighlightStyle,
  foldGutter,
  foldKeymap,
  indentOnInput,
  indentUnit,
  bracketMatching,
} from '@codemirror/language'
import { languageExtensionFor } from '@/lib/explorer/explorer-language'
import { ideExtensions } from '@/lib/explorer/explorer-ide-extensions'

/** 
 * 共享 CodeMirror 6 编辑器（编辑器基础）。
 *
 * 在编辑器之上：
 * - 多格式高亮（yaml/json/properties/ini/toml/...，见 language.ts）；
 * - Ctrl+S / Cmd+S 拦截 → preventDefault 并回调 onSave（接改前快照/版本）；
 * - 行号 / 撤销重做 / 括号匹配 / 自动缩进 / 折行。
 *
 *迷你 IDE 增强在此基础上叠加（见 ide-extensions.ts）：搜索/替换面板（Ctrl+F，
 * 含正则/全词/全部替换）、删除一行/复制一行/上下移动一行/选中整行、按文件类型的
 * 批量注释/取消注释，且所有键位避开 Ctrl+S（保存仍走下方 saveKeymap）。
 */
interface CodeEditorProps {
  /** 文档内容。 */
  value: string
  /** 文件名，决定语法高亮语言。 */
  filename: string
  /** 只读（查看态）。 */
  readOnly?: boolean
  /** 编辑回调。 */
  onChange?: (value: string) => void
  /** Ctrl+S / Cmd+S 触发（仅非只读时生效）。返回后由调用方执行保存。 */
  onSave?: () => void
  /** 
   * 定位到指定行（1 起），用于搜索结果点击跳转。
   * 值变化时滚动并把光标置于该行。0/undefined 不定位。
   */
  gotoLine?: number
  /** 
   * 定位 nonce：与 gotoLine 搭配，变化即重触发定位（即便目标行相同），
   * 用于「再次点击同一搜索命中」也能重新跳转。
   */
  gotoNonce?: number
  /** 解析后的主题（外壳从主题 store 读出注入）；决定编辑器配色。 */
  theme: 'light' | 'dark'
}

/** 
 * 判断 `shorter` 是否恰好是「`longer` 删掉一段连续区间」后的结果。
 *
 * 用于识别连打时的过期回声：父层回传的旧值等于当前文档去掉刚敲入的那几个字符。
 * 求公共前缀与公共后缀，两者拼接覆盖 `shorter` 全长即可。
 */
function isShorterByOneRun(shorter: string, longer: string): boolean {
  if (shorter.length >= longer.length) return false
  let prefix = 0
  while (prefix < shorter.length && shorter[prefix] === longer[prefix]) prefix++
  let suffix = 0
  while (
    suffix < shorter.length - prefix &&
    shorter[shorter.length - 1 - suffix] === longer[longer.length - 1 - suffix]
  ) {
    suffix++
  }
  return prefix + suffix === shorter.length
}

/** 
 * 轻量 CodeMirror 编辑器封装。
 * 编辑器实例随 filename/readOnly 变化重建；外部 value 变化（载入新文件）经第二个 effect 同步，不打断输入。
 * onChange/onSave 经 ref 取最新，避免每次回调变化都重建编辑器。
 */
export default function CodeEditor({
  value,
  filename,
  readOnly = false,
  onChange,
  onSave,
  gotoLine,
  gotoNonce,
  theme: resolvedTheme,
}: CodeEditorProps) {
  const hostRef = useRef<HTMLDivElement>(null)
  const viewRef = useRef<EditorView | null>(null)
  const onChangeRef = useRef(onChange)
  const onSaveRef = useRef(onSave)
  /** 本编辑器最近一次经 onChange 发出的文档内容，用于识别「父层回执」。 */
  const lastEmittedRef = useRef<string | null>(null)
  /** 是否还有一次「已发出、父层尚未回执」的输入；只有这段时间内的回灌才可能是回声。 */
  const awaitingEchoRef = useRef(false)

  useEffect(() => {
    onChangeRef.current = onChange
    onSaveRef.current = onSave
  }, [onChange, onSave])

  useEffect(() => {
    if (!hostRef.current) return
    // Ctrl+S/Cmd+S：拦截浏览器默认「保存网页」，触发受控保存。
    const saveKeymap = keymap.of([
      {
        key: 'Mod-s',
        preventDefault: true,
        run: () => {
          onSaveRef.current?.()
          return true
        },
      },
    ])

    const extensions: Extension[] = [
      lineNumbers(),
      history(),
      drawSelection(),
      foldGutter(),
      indentOnInput(),
      indentUnit.of('  '),
      bracketMatching(),
      highlightActiveLine(),
      highlightActiveLineGutter(),
      syntaxHighlighting(defaultHighlightStyle, { fallback: true }),
      // 保存键放在默认键位之前，保证 Mod-s 优先被它消费。
      saveKeymap,
      // 迷你 IDE 增强（搜索/替换、行操作、批量注释）。
      // 置于默认键位之前，保证 Mod-/ 等专属键位优先；其内部不绑定 Mod-s，不与保存冲突。
      ...ideExtensions(filename),
      keymap.of([{ key: 'Tab', run: insertTab }, ...foldKeymap, ...defaultKeymap, ...historyKeymap]),
      ...languageExtensionFor(filename),
      EditorState.readOnly.of(readOnly),
      EditorView.editable.of(!readOnly),
      EditorView.lineWrapping,
      EditorView.updateListener.of((u) => {
        if (!u.docChanged) return
        const next = u.state.doc.toString()
        lastEmittedRef.current = next
        awaitingEchoRef.current = true
        onChangeRef.current?.(next)
      }),
      EditorView.theme({
        '&': {
          height: '100%',
          fontSize: '13px',
          color: 'var(--foreground)',
          backgroundColor: 'var(--background)',
        },
        '.cm-scroller': { fontFamily: 'Consolas, Monaco, monospace', overflow: 'auto' },
        '.cm-content': { caretColor: 'var(--primary)' },
        '.cm-cursor': { borderLeftColor: 'var(--primary)' },
        '.cm-gutters': {
          backgroundColor: 'var(--muted)',
          color: 'var(--muted-foreground)',
          borderRightColor: 'var(--border)',
        },
        '.cm-activeLine, .cm-activeLineGutter': {
          backgroundColor: 'color-mix(in srgb, var(--accent) 60%, transparent)',
        },
        '.cm-selectionBackground, &.cm-focused .cm-selectionBackground': {
          backgroundColor: 'color-mix(in srgb, var(--primary) 24%, transparent)',
        },
        // 搜索/替换面板：紧凑排版，按钮可换行，短宽度面板不溢出。
        '.cm-panels': {
          fontSize: '12px',
          color: 'var(--popover-foreground)',
          backgroundColor: 'var(--popover)',
          borderColor: 'var(--border)',
        },
        '.cm-search': { display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '4px' },
        '.cm-search label': { display: 'inline-flex', alignItems: 'center', gap: '2px' },
      }, { dark: resolvedTheme === 'dark' }),
    ]

    const view = new EditorView({
      parent: hostRef.current,
      state: EditorState.create({ doc: value, extensions }),
    })
    viewRef.current = view
    return () => {
      view.destroy()
      viewRef.current = null
    }
    // value 故意不入依赖：输入时由下方 effect 判等同步，避免每次按键重建丢光标。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [filename, readOnly, resolvedTheme])

  useEffect(() => {
    const view = viewRef.current
    if (!view) return
    const doc = view.state.doc.toString()
    if (value === doc) {
      // 父层已回执到当前文档：这轮回声结束。
      awaitingEchoRef.current = false
      return
    }
    // 父层回灌的可能是**更早某次按键**的快照：用户连打时 React 的 state 更新会落后，
    // 回灌的 value 因此是「前几个字符」的版本，而文档已含更多字符。
    // 若照旧整篇替换，就会把后敲的字符抹掉（表现为连打若干字符只留下前几个）。
    //
    // 判据：处在「等待回执」窗口内，且 value 恰好是 doc 删掉一段连续区间后的结果
    // （连打的回声就是「少了刚敲的那几个字符」）。撤销 / 回滚发生在窗口之外——
    // 它们由外部动作触发，此时没有待回执的输入，故不会被误拦。
    if (awaitingEchoRef.current && isShorterByOneRun(value, doc)) return
    awaitingEchoRef.current = false
    view.dispatch({ changes: { from: 0, to: doc.length, insert: value } })
  }, [value])

  // 搜索结果点击跳转：把光标置于目标行并滚动居中。
  // 依赖 value 一并触发，确保「先载入文件内容、后定位」时内容已就绪再定位。
  useEffect(() => {
    const view = viewRef.current
    if (!view || !gotoLine || gotoLine < 1) return
    const lineCount = view.state.doc.lines
    const target = Math.min(gotoLine, lineCount)
    const line = view.state.doc.line(target)
    view.dispatch({
      selection: EditorSelection.cursor(line.from),
      scrollIntoView: true,
    })
    view.focus()
  }, [gotoLine, gotoNonce, value])

  return <div ref={hostRef} className="h-full overflow-hidden text-left" data-editor-theme={resolvedTheme} />
}