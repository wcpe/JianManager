import { describe, expect, it, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import '@/i18n'
import { NodeRegisterSection } from './NodeRegisterSection'

/**
 * 「使用本机已有运行时」登记段。
 *
 * 【断言的契约】探测失败是**常规输入结果**而不是请求异常：必须内联显示在输入框下，
 * 不能弹 toast，也不能清空用户已输入的路径（否则用户要重打一遍）。
 */
const probeState: {
  mutate: ReturnType<typeof vi.fn>
} = { mutate: vi.fn() }
let probePending = false

vi.mock('@/api/runtimes', () => ({
  useProbeRuntime: () => ({
    mutate: probeState.mutate,
    isPending: probePending,
  }),
}))
vi.mock('@/components/nodes/DirectoryPicker', () => ({
  default: ({ onPick, onCancel }: { onPick: (p: string) => void; onCancel: () => void }) => (
    <div data-testid="dir-picker">
      <button type="button" onClick={() => onPick('/opt/jdk-21')}>选这个目录</button>
      <button type="button" onClick={onCancel}>取消</button>
    </div>
  ),
}))

function setup(over: Partial<Parameters<typeof NodeRegisterSection>[0]> = {}) {
  const onRegister = vi.fn(async () => true)
  render(
    <NodeRegisterSection nodeId={1} type="jdk" online onRegister={onRegister} {...over} />,
  )
  return { onRegister }
}

/** 模拟一次成功的探测回调（组件通过 mutate 的 options 拿结果）。 */
function resolveProbe(result: unknown) {
  const opts = probeState.mutate.mock.calls.at(-1)?.[1] as { onSuccess?: (r: unknown) => void }
  opts?.onSuccess?.(result)
}

const okCandidate = {
  type: 'jdk',
  vendor: 'Temurin',
  version: '21.0.4',
  majorVersion: 21,
  arch: 'x64',
  path: '/opt/jdk-21',
  alreadyRegistered: false,
}

beforeEach(() => {
  probeState.mutate = vi.fn()
  probePending = false
})

describe('NodeRegisterSection 登记已有运行时', () => {
  it('默认不显示「确认登记」按钮为可用状态（还没探测）', () => {
    setup()
    expect(screen.getByTestId('node-register-submit-jdk')).toBeDisabled()
  })

  it('探测成功 → 回显厂商/版本/架构/路径，且可以提交', async () => {
    setup()
    await userEvent.type(screen.getByTestId('node-register-path-jdk'), '/opt/jdk-21')
    await userEvent.click(screen.getByTestId('node-register-probe-jdk'))
    resolveProbe({ valid: true, candidate: okCandidate })

    await waitFor(() => expect(screen.getByTestId('node-register-result-jdk')).toBeInTheDocument())
    const box = screen.getByTestId('node-register-result-jdk')
    expect(box).toHaveTextContent('21.0.4')
    expect(box).toHaveTextContent('x64')
    expect(box).toHaveTextContent('/opt/jdk-21')
    expect(screen.getByTestId('node-register-submit-jdk')).toBeEnabled()
  })

  it('探测失败 → 内联错误、不弹窗、不清空输入、不可提交', async () => {
    setup()
    const input = screen.getByTestId('node-register-path-jdk')
    await userEvent.type(input, '/opt/not-jdk')
    await userEvent.click(screen.getByTestId('node-register-probe-jdk'))
    resolveProbe({ valid: false, error: '该路径下没有找到 JDK 可执行文件' })

    await waitFor(() =>
      expect(screen.getByTestId('node-register-error-jdk')).toHaveTextContent('没有找到 JDK'),
    )
    // 用户输的路径必须还在——清空等于让用户重打。
    expect(input).toHaveValue('/opt/not-jdk')
    expect(screen.getByTestId('node-register-submit-jdk')).toBeDisabled()
  })

  it('提交时带上探测出的字段，且 managed=false（外部登记不归托管根管）', async () => {
    const { onRegister } = setup()
    await userEvent.type(screen.getByTestId('node-register-path-jdk'), '/opt/jdk-21')
    await userEvent.click(screen.getByTestId('node-register-probe-jdk'))
    resolveProbe({ valid: true, candidate: okCandidate })
    await waitFor(() => expect(screen.getByTestId('node-register-submit-jdk')).toBeEnabled())

    await userEvent.click(screen.getByTestId('node-register-submit-jdk'))

    expect(onRegister).toHaveBeenCalledTimes(1)
    expect(onRegister).toHaveBeenCalledWith(
      expect.objectContaining({
        type: 'jdk',
        majorVersion: 21,
        version: '21.0.4',
        arch: 'x64',
        path: '/opt/jdk-21',
        managed: false,
        vendor: 'Temurin',
      }),
    )
  })

  it('已登记的路径 → 显示「已登记」徽章且不可重复提交', async () => {
    setup()
    await userEvent.type(screen.getByTestId('node-register-path-jdk'), '/opt/jdk-21')
    await userEvent.click(screen.getByTestId('node-register-probe-jdk'))
    resolveProbe({ valid: true, candidate: { ...okCandidate, alreadyRegistered: true } })

    await waitFor(() => expect(screen.getByTestId('node-register-already-jdk')).toBeInTheDocument())
    expect(screen.getByTestId('node-register-submit-jdk')).toBeDisabled()
  })

  it('改路径后旧的探测结果失效（否则会让人以为新路径已验证）', async () => {
    setup()
    const input = screen.getByTestId('node-register-path-jdk')
    await userEvent.type(input, '/opt/jdk-21')
    await userEvent.click(screen.getByTestId('node-register-probe-jdk'))
    resolveProbe({ valid: true, candidate: okCandidate })
    await waitFor(() => expect(screen.getByTestId('node-register-result-jdk')).toBeInTheDocument())

    await userEvent.type(input, '2')
    expect(screen.queryByTestId('node-register-result-jdk')).not.toBeInTheDocument()
    expect(screen.getByTestId('node-register-submit-jdk')).toBeDisabled()
  })

  it('目录选择器：选完自动回填并立即探测', async () => {
    setup()
    await userEvent.click(screen.getByTestId('node-register-browse-jdk'))
    await userEvent.click(screen.getByText('选这个目录'))

    expect(screen.getByTestId('node-register-path-jdk')).toHaveValue('/opt/jdk-21')
    // 选完即探测：用户从列表点出来的路径，几乎总想马上确认。
    expect(probeState.mutate).toHaveBeenCalledWith(
      { type: 'jdk', path: '/opt/jdk-21' },
      expect.anything(),
    )
  })

  it('节点离线 → 探测/浏览/提交全禁用，并给出原因', () => {
    setup({ online: false })
    expect(screen.getByRole('alert')).toHaveTextContent('节点离线')
    expect(screen.getByTestId('node-register-probe-jdk')).toBeDisabled()
    expect(screen.getByTestId('node-register-browse-jdk')).toBeDisabled()
    expect(screen.getByTestId('node-register-submit-jdk')).toBeDisabled()
  })

  it('JDK 使用 vendor 而非 name', async () => {
    const onRegister = vi.fn(async () => true)
    render(<NodeRegisterSection nodeId={1} type="jdk" online onRegister={onRegister} />)
    await userEvent.type(screen.getByTestId('node-register-path-jdk'), '/opt/jdk-21')
    await userEvent.click(screen.getByTestId('node-register-probe-jdk'))
    resolveProbe({
      valid: true,
      candidate: { ...okCandidate, type: 'jdk', vendor: 'Temurin', majorVersion: 21, path: '/opt/jdk-21' },
    })
    await waitFor(() => expect(screen.getByTestId('node-register-submit-jdk')).toBeEnabled())
    await userEvent.click(screen.getByTestId('node-register-submit-jdk'))

    expect(onRegister).toHaveBeenCalledWith(
      expect.objectContaining({ type: 'jdk', vendor: 'Temurin', managed: false }),
    )
    // jdk 不带 name（展示名用厂商）。
    expect((onRegister.mock.calls[0]?.[0] as { name?: string }).name).toBeUndefined()
  })
})
