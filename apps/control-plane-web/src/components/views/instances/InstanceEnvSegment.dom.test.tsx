import { describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18n from 'i18next'
import { initReactI18next, I18nextProvider } from 'react-i18next'
import type { ReactNode } from 'react'
import InstanceEnvSegment from '@/components/views/instances/InstanceEnvSegment'

/** 
 *环境变量页签 · 受控视图测。
 *
 * 自带局部 i18n（本组件文案面是整个 `env.*` 命名空间且不带 defaultValue），
 * 文案与主控台 zh.json 一致——断言落在这几个键上，故必须与线上同值。
 */
const testI18n = i18n.createInstance()
void testI18n.use(initReactI18next).init({
  lng: 'zh-CN',
  fallbackLng: 'zh-CN',
  resources: {
    'zh-CN': {
      translation: {
        common: { delete: '删除' },
        env: {
          customTitle: '自定义启动环境变量',
          customHint: '保存后写入实例工作目录 .env 文件，下次启动注入进程生效。',
          empty: '暂无自定义环境变量，点「添加」新增。',
          add: '添加',
          save: '保存',
          configuredCount: '已配置 {{count}} 项',
          unsaved: '有未保存修改',
          reset: '还原',
          duplicateKey: '变量名重复，保存时以后出现的值为准',
          emptyKeyIgnored: '变量名为空，保存时将忽略该行',
          keyLabel: '环境变量名',
          valueLabel: '环境变量值',
          runtimeTitle: '运行时实际环境（只读）',
          runtimeUnavailable: '实例未运行或该平台不支持读取运行时进程环境。',
          runtimeSearch: '筛选运行时变量',
          runtimeSearchPlaceholder: '筛选变量名或值…',
          runtimeCount: '共 {{count}} 项',
          runtimeNoMatch: '没有匹配的运行时变量',
          keyColumn: '变量名',
          valueColumn: '值',
        },
      },
    },
  },
  interpolation: { escapeValue: false },
})

type Props = Parameters<typeof InstanceEnvSegment>[0]

function renderSegment(props: Partial<Props> = {}) {
  const onSave = vi.fn().mockResolvedValue(true)
  function Wrapper({ children }: { children: ReactNode }) {
    return <I18nextProvider i18n={testI18n}>{children}</I18nextProvider>
  }
  render(<InstanceEnvSegment runtimeAvailable saving={false} onSave={onSave} {...props} />, { wrapper: Wrapper })
  return { onSave }
}

describe('InstanceEnvSegment', () => {
  it('已配置变量渲染为可编辑行，运行时环境渲染为只读表', () => {
    renderSegment({
      configured: { JAVA_HOME: '/opt/jdks/temurin-21' },
      runtime: { PATH: '/usr/bin', JAVA_HOME: '/opt/jdks/temurin-21' },
      runtimeAvailable: true,
    })

    const keyInputs = screen.getAllByRole('textbox', { name: '环境变量名' }) as HTMLInputElement[]
    expect(keyInputs).toHaveLength(1)
    expect(keyInputs[0].value).toBe('JAVA_HOME')
    // 运行时环境只读表按 key 排序渲染（PATH 在 JAVA_HOME 之后？按 localeCompare：JAVA_HOME < PATH）。
    const rows = screen.getAllByRole('row')
    expect(rows.length).toBeGreaterThanOrEqual(2)
  })

  it('保存时剔除空键，只上报有名字的变量', async () => {
    const user = userEvent.setup()
    const { onSave } = renderSegment({ configured: { KEEP: '1' }, runtimeAvailable: false })

    // 新增一行但不填名字 → 不应进入提交体。
    await user.click(screen.getByRole('button', { name: '添加' }))
    const keyInputs = screen.getAllByRole('textbox', { name: '环境变量名' })
    await user.type(keyInputs[1], '   ')
    await user.click(screen.getByRole('button', { name: '保存' }))

    await waitFor(() => expect(onSave).toHaveBeenCalledWith({ KEEP: '1' }))
  })

  it('删除行后保存，空对象表示清空', async () => {
    const user = userEvent.setup()
    const { onSave } = renderSegment({ configured: { ONLY: 'x' }, runtimeAvailable: false })

    await user.click(screen.getByRole('button', { name: '删除' }))
    await user.click(screen.getByRole('button', { name: '保存' }))

    await waitFor(() => expect(onSave).toHaveBeenCalledWith({}))
  })

  it('运行环境不可取时展示后端说明（note 优先于兜底文案）', () => {
    renderSegment({ configured: {}, runtimeAvailable: false, note: '实例未运行，无法读取进程环境' })
    expect(screen.getByText('实例未运行，无法读取进程环境')).toBeInTheDocument()
    expect(screen.queryByText('实例未运行或该平台不支持读取运行时进程环境。')).not.toBeInTheDocument()
  })

  it('无自定义变量时给出空态提示', () => {
    renderSegment({ configured: {}, runtimeAvailable: false })
    expect(screen.getByText('暂无自定义环境变量，点「添加」新增。')).toBeInTheDocument()
  })

  /** 
   * 自定义变量行是可编辑行，key 必须稳定（行自己的 id，不是数组下标）。
   *
   * 用下标当 key 时，删掉中间一行会让其后每行的 DOM 身份前移一格：正在编辑的输入框
   * （焦点、光标位置、输入法组合态）会落到下一条数据上——用户删一行，结果改了别人的内容。
   */
  it('删中间行后其余行保持同一 DOM 节点（行 key 稳定）', async () => {
    const user = userEvent.setup()
    renderSegment({
      configured: { FIRST: '1', SECOND: '2', THIRD: '3' },
      runtimeAvailable: false,
    })

    const before = screen.getAllByRole('textbox', { name: '环境变量名' }) as HTMLInputElement[]
    expect(before).toHaveLength(3)
    const third = before[2]
    const thirdValue = (screen.getAllByRole('textbox', { name: '环境变量值' }) as HTMLInputElement[])[2]

    // 删中间那行（SECOND）。
    await user.click(screen.getAllByRole('button', { name: '删除' })[1])

    const after = screen.getAllByRole('textbox', { name: '环境变量名' }) as HTMLInputElement[]
    expect(after).toHaveLength(2)
    expect(after.map((el) => el.value)).toEqual(['FIRST', 'THIRD'])
    // 关键：原来的第 3 行仍是同一个 DOM 节点（下标 key 会让它变成新的第 2 行节点）。
    expect(after[1]).toBe(third)
    expect((screen.getAllByRole('textbox', { name: '环境变量值' }) as HTMLInputElement[])[1]).toBe(thirdValue)
  })

  it('编辑后显示未保存状态，还原后回到初始值', async () => {
    const user = userEvent.setup()
    renderSegment({ configured: { KEEP: '1' }, runtimeAvailable: false })
    const valueInput = screen.getByRole('textbox', { name: '环境变量值' })
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()

    await user.clear(valueInput)
    await user.type(valueInput, '2')
    expect(screen.getByTestId('env-unsaved-badge')).toHaveTextContent('有未保存修改')
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled()

    await user.click(screen.getByRole('button', { name: '还原' }))
    expect(valueInput).toHaveValue('1')
    expect(screen.queryByTestId('env-unsaved-badge')).toBeNull()
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
  })

  it('重复变量名与空变量名给出可视化提示，保存仍按后者覆盖并忽略空键', async () => {
    const user = userEvent.setup()
    const { onSave } = renderSegment({ configured: { KEEP: '1' }, runtimeAvailable: false })

    await user.click(screen.getByRole('button', { name: '添加' }))
    let keys = screen.getAllByRole('textbox', { name: '环境变量名' })
    let values = screen.getAllByRole('textbox', { name: '环境变量值' })
    await user.type(keys[1], 'KEEP')
    await user.type(values[1], '2')
    expect(screen.getByText('变量名重复，保存时以后出现的值为准')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: '添加' }))
    keys = screen.getAllByRole('textbox', { name: '环境变量名' })
    values = screen.getAllByRole('textbox', { name: '环境变量值' })
    await user.type(values[2], 'orphan')
    expect(screen.getByText('变量名为空，保存时将忽略该行')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(onSave).toHaveBeenCalledWith({ KEEP: '2' }))
  })

  it('运行时环境支持按名称或值筛选', async () => {
    const user = userEvent.setup()
    renderSegment({
      configured: {},
      runtime: { PATH: '/usr/bin', JAVA_HOME: '/opt/jdk-21' },
      runtimeAvailable: true,
    })

    const search = screen.getByRole('textbox', { name: '筛选运行时变量' })
    await user.type(search, 'jdk')
    expect(screen.getByText('共 1 项')).toBeInTheDocument()
    expect(screen.getByText('JAVA_HOME')).toBeInTheDocument()
    expect(screen.queryByText('PATH')).toBeNull()

    await user.clear(search)
    await user.type(search, 'not-found')
    expect(screen.getByText('没有匹配的运行时变量')).toBeInTheDocument()
  })
})
