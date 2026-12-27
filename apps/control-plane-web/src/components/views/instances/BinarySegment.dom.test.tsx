import { describe, expect, it, vi } from 'vitest'
import { act, fireEvent, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { renderWithI18n } from '@/test/i18n'
import BinarySegment, { LaunchParamsPanel } from '@/components/views/instances/BinarySegment'

/** 
 *§2.3.4 进程能力分段 · 受控视图测。
 *
 * 断言不依赖具体文案（按钮按角色取），进程指标块由 slot 注入、这里用一个标记元素代替，
 * 以证明「分段只负责把它放在启动参数上方」这一契约，而不引入 ProcessPanel 的取数。
 */
describe('BinarySegment / LaunchParamsPanel', () => {
  const launch = { startCommand: './paper.jar --nogui', loaded: true, saving: false, onSave: vi.fn() }

  it('进程指标块经 slot 注入，且位于启动参数区之前', () => {
    const { container } = renderWithI18n(
      <BinarySegment processSlot={<div data-testid="process-slot" />} launch={launch} />,
    )
    const slot = screen.getByTestId('process-slot')
    const params = screen.getByTestId('launch-params-panel')
    expect(slot).toBeInTheDocument()
    // 顺序：进程指标在前、启动参数在后。
    expect(slot.compareDocumentPosition(params) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(container).toBeTruthy()
  })

  it('草稿从注入的已持久化命令初始化，未改动时保存禁用', () => {
    renderWithI18n(<LaunchParamsPanel {...launch} />)
    const input = screen.getByRole('textbox', { name: 'binary.launchCommand' }) as HTMLInputElement
    expect(input.value).toBe('./paper.jar --nogui')
    expect(screen.getByTestId('launch-save')).toBeDisabled()
  })

  it('改动后保存可用，点击上报新命令', async () => {
    const user = userEvent.setup()
    const onSave = vi.fn().mockResolvedValue(true)
    renderWithI18n(<LaunchParamsPanel {...launch} onSave={onSave} />)

    const input = screen.getByRole('textbox', { name: 'binary.launchCommand' })
    await user.clear(input)
    await user.type(input, './server.jar')
    await user.click(screen.getByTestId('launch-save'))

    await waitFor(() => expect(onSave).toHaveBeenCalledWith('./server.jar'))
  })

  it.each(['回执先到', '回读先到', '再次保存仍未回读'] as const)('%s时保留提交后改回旧值的新草稿，可再次保存', async (order) => {
    const user = userEvent.setup()
    let resolve!: (ok: boolean) => void
    const promise = new Promise<boolean>((done) => { resolve = done })
    const save = vi.fn().mockReturnValueOnce(promise).mockResolvedValue(true)
    const panel = (command: string) => <LaunchParamsPanel {...launch} startCommand={command} onSave={save} />
    const original = launch.startCommand
    const view = renderWithI18n(panel(original))
    const input = screen.getByRole('textbox', { name: 'binary.launchCommand' })
    const submit = screen.getByTestId('launch-save')
    fireEvent.change(input, { target: { value: './second' } })
    await user.click(submit)
    expect(save).toHaveBeenCalledWith('./second')
    fireEvent.change(input, { target: { value: original } })
    expect(input).toHaveValue(original)
    if (order === '回读先到') view.rerender(panel('./second'))
    await act(async () => { resolve(true) })
    if (order === '回执先到') view.rerender(panel('./second'))
    expect(input).toHaveValue(original)
    expect(submit).toBeEnabled()
    await user.click(submit)
    expect(save).toHaveBeenLastCalledWith(original)
    view.rerender(panel(original))
    expect(submit).toBeDisabled()
    view.rerender(panel('./external'))
    expect(input).toHaveValue('./external')
  })

  it('保存失败时保留新输入并允许重试，没有改动时继续跟随外部更新', async () => {
    const user = userEvent.setup()
    let resolve!: (ok: boolean) => void
    const promise = new Promise<boolean>((done) => { resolve = done })
    const view = renderWithI18n(<LaunchParamsPanel {...launch} onSave={() => promise} />)
    const input = screen.getByRole('textbox', { name: 'binary.launchCommand' })
    const submit = screen.getByTestId('launch-save')
    fireEvent.change(input, { target: { value: './second' } })
    await user.click(submit)
    fireEvent.change(input, { target: { value: './third' } })
    expect(submit).toBeDisabled()
    await act(async () => { resolve(false) })
    expect(input).toHaveValue('./third')
    expect(submit).toBeEnabled()
    fireEvent.change(input, { target: { value: launch.startCommand } })
    view.rerender(<LaunchParamsPanel {...launch} startCommand="./external" />)
    expect(input).toHaveValue('./external')
  })

  it('实例未加载（loaded=false）时即使草稿不同也不可保存', () => {
    renderWithI18n(<LaunchParamsPanel {...launch} startCommand="" loaded={false} />)
    expect(screen.getByTestId('launch-save')).toBeDisabled()
  })

  it('保存在途时按钮禁用', () => {
    renderWithI18n(<LaunchParamsPanel {...launch} saving />)
    expect(screen.getByTestId('launch-save')).toBeDisabled()
  })
})


describe('LaunchParamsPanel JVM 结构化编辑', () => {
  const javaLaunch = { startCommand: 'java -Xms512M -Xmx2G -XX:+UseG1GC -jar paper.jar nogui', loaded: true, saving: false, onSave: vi.fn() }

  it('java -jar 形态命令进入结构化模式：分项字段渲染，命令行只读预览', () => {
    renderWithI18n(<LaunchParamsPanel {...javaLaunch} />)
    expect(screen.getByTestId('jvm-launch-fields')).toBeInTheDocument()
    // 命令行 input 只读（结构化模式预览），分项字段可编辑。
    const preview = screen.getByDisplayValue('java -Xms512M -Xmx2G -XX:+UseG1GC -jar paper.jar nogui') as HTMLInputElement
    expect(preview.readOnly).toBe(true)
    expect(screen.getByDisplayValue('paper.jar')).toBeInTheDocument()
    expect(screen.getByDisplayValue('nogui')).toBeInTheDocument()
    expect(screen.getByDisplayValue('512')).toBeInTheDocument()
    expect(screen.getByDisplayValue('2')).toBeInTheDocument()
  })

  it('编辑最大内存数字即重建命令，保存上报新命令', async () => {
    const user = userEvent.setup()
    const onSave = vi.fn().mockResolvedValue(true)
    renderWithI18n(<LaunchParamsPanel {...javaLaunch} onSave={onSave} />)

    const xmx = screen.getByDisplayValue('2')
    await user.clear(xmx)
    await user.type(xmx, '4')
    // 预览行实时合成新命令（单位 G 保留）。
    expect(screen.getByDisplayValue('java -Xms512M -Xmx4G -XX:+UseG1GC -jar paper.jar nogui')).toBeInTheDocument()

    await user.click(screen.getByTestId('launch-save'))
    await waitFor(() => expect(onSave).toHaveBeenCalledWith('java -Xms512M -Xmx4G -XX:+UseG1GC -jar paper.jar nogui'))
  })

  it('编辑程序参数字段，token 不丢失', async () => {
    const user = userEvent.setup()
    renderWithI18n(<LaunchParamsPanel {...javaLaunch} />)
    const progArgs = screen.getByDisplayValue('nogui')
    await user.clear(progArgs)
    await user.type(progArgs, 'nogui --port 25565')
    expect(screen.getByDisplayValue('java -Xms512M -Xmx2G -XX:+UseG1GC -jar paper.jar nogui --port 25565')).toBeInTheDocument()
  })

  it('切原始模式可直接编辑命令，切回结构化仍承接', async () => {
    const user = userEvent.setup()
    renderWithI18n(<LaunchParamsPanel {...javaLaunch} />)

    await user.click(screen.getByTestId('launch-mode-toggle'))
    expect(screen.queryByTestId('jvm-launch-fields')).not.toBeInTheDocument()
    const raw = screen.getByDisplayValue(javaLaunch.startCommand) as HTMLInputElement
    expect(raw.readOnly).toBe(false)

    await user.click(screen.getByTestId('launch-mode-toggle'))
    expect(screen.getByTestId('jvm-launch-fields')).toBeInTheDocument()
  })

  it('非 java 命令（原生二进制）不渲染结构化编辑器与切换钮', () => {
    renderWithI18n(<LaunchParamsPanel startCommand="./beacon-1.1.0-linux-amd64 --port 8080" loaded onSave={vi.fn()} />)
    expect(screen.queryByTestId('jvm-launch-fields')).not.toBeInTheDocument()
    expect(screen.queryByTestId('launch-mode-toggle')).not.toBeInTheDocument()
    const raw = screen.getByDisplayValue('./beacon-1.1.0-linux-amd64 --port 8080') as HTMLInputElement
    expect(raw.readOnly).toBe(false)
  })

  it('无 Xms 的命令字段留空（未指定），不产生幻觉值', () => {
    renderWithI18n(<LaunchParamsPanel startCommand="java -Xmx2G -jar paper.jar nogui" loaded onSave={vi.fn()} />)
    expect(screen.getByTestId('jvm-launch-fields')).toBeInTheDocument()
    // Xms amount input 为空（placeholder —），Xmx 为 2。
    const inputs = screen.getByTestId('jvm-launch-fields').querySelectorAll('input')
    const amounts = Array.from(inputs).map((el) => (el as HTMLInputElement).value)
    expect(amounts).toContain('2')
    expect(amounts[0]).toBe('')
  })
})
