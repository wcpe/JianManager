import { describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import '@/i18n'
import { RuntimeAddDrawer } from './RuntimeAddDrawer'

vi.mock('@/components/nodes/NodeJDKTab', () => ({
  default: () => {
    return <div data-testid="jdk-panel">JDK 面板</div>
  },
}))
vi.mock('@/components/views/nodes/NodeRuntimeSection', () => ({
  default: () => <div data-testid="runtime-scan-section">扫描段</div>,
}))
vi.mock('@/api/runtimes', () => ({
  useScanRuntimes: () => ({ mutateAsync: vi.fn() }),
  useRegisterRuntime: () => ({ mutateAsync: vi.fn() }),
}))
vi.mock('@/components/nodes/DirectoryPicker', () => ({ default: () => null }))
vi.mock('@/components/nodes/PingNodeButton', () => ({ PingNodeButton: () => null }))
vi.mock('@/api/nodeRuntime', () => ({ useJDKCatalog: () => ({ data: undefined }) }))
vi.mock('@/api/jdks', () => ({
  useNodeJDKs: () => ({ data: [], isLoading: false }),
  useCreateJDK: () => ({ mutateAsync: vi.fn() }),
  useDeleteJDK: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useInstallJDK: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useProbeJDK: () => ({ mutateAsync: vi.fn() }),
  useUpdateJDK: () => ({ mutateAsync: vi.fn() }),
}))

function setup(tab: 'jdk' | 'register' | 'scan') {
  const onTab = vi.fn()
  render(
    <RuntimeAddDrawer
      open
      onOpenChange={vi.fn()}
      nodeId={1}
      online
      tab={tab}
      onTab={onTab}
      editing={null}
      onCloseEdit={vi.fn()}
      onSaveEdit={async () => true}
      pendingDelete={null}
      onCloseDelete={vi.fn()}
      onConfirmDelete={vi.fn()}
    />,
  )
  return { onTab }
}

describe('RuntimeAddDrawer 分段与内容对应', () => {
  it('只提供 JDK 安装、登记和扫描，点击分段进入对应流程', async () => {
    const { onTab } = setup('jdk')
    expect(screen.getByTestId('jdk-panel')).toBeInTheDocument()
    expect(screen.getByTestId('runtime-add-jdk')).toBeInTheDocument()
    expect(screen.queryByTestId('runtime-add-node')).not.toBeInTheDocument()
    expect(screen.queryByTestId('runtime-add-register-node')).not.toBeInTheDocument()
    await userEvent.click(screen.getByTestId('runtime-add-register'))
    expect(onTab).toHaveBeenCalledWith('register')
    await userEvent.click(screen.getByTestId('runtime-add-scan'))
    expect(onTab).toHaveBeenCalledWith('scan')
  })

  it('登记分段保留 JDK 面板', () => {
    setup('register')
    expect(screen.getByTestId('jdk-panel')).toBeInTheDocument()
  })

  it('扫描分段只展示扫描入口', () => {
    setup('scan')
    expect(screen.getByTestId('runtime-scan-section')).toBeInTheDocument()
    expect(screen.queryByTestId('jdk-panel')).not.toBeInTheDocument()
  })

  it('编辑 JDK A 取消后再编辑 JDK B 不会串入 JDK A 的残留草稿，且非 JDK 行不会弹出 JDK 编辑框', async () => {
    const jdkA = {
      key: 'jdk-1', id: 1, type: 'jdk', name: 'Temurin', version: '21.0.4', majorVersion: 21,
      arch: 'x64', path: '/opt/jdk-21', managed: true, refCount: 0, refs: [], deleteBlocked: false, deleteBlockedReason: '',
    }
    const jdkB = {
      key: 'jdk-2', id: 2, type: 'jdk', name: 'Zulu', version: '17.0.9', majorVersion: 17,
      arch: 'x64', path: '/opt/jdk-17', managed: false, refCount: 0, refs: [], deleteBlocked: false, deleteBlockedReason: '',
    }
    const nodeRow = {
      key: 'nodejs-1', id: 1, type: 'nodejs', name: 'Node.js 22', version: '22.17.0', majorVersion: 22,
      arch: 'x64', path: '/opt/node-22/bin/node', managed: true, refCount: 0, refs: [], deleteBlocked: false, deleteBlockedReason: '',
    }
    const onSaveEdit = vi.fn(async () => true)
    const { rerender } = render(
      <RuntimeAddDrawer
        open={false}
        onOpenChange={vi.fn()}
        nodeId={1}
        online
        tab="jdk"
        onTab={vi.fn()}
        editing={jdkA}
        onCloseEdit={vi.fn()}
        onSaveEdit={onSaveEdit}
        pendingDelete={null}
        onCloseDelete={vi.fn()}
        onConfirmDelete={vi.fn()}
      />,
    )

    const vendorInput = screen.getByDisplayValue('Temurin')
    await userEvent.clear(vendorInput)
    await userEvent.type(vendorInput, 'Corretto')

    // 受控关闭后再打开 JDK B，必须展示 JDK B 自身字段，不能带出 Corretto。
    rerender(
      <RuntimeAddDrawer
        open={false}
        onOpenChange={vi.fn()}
        nodeId={1}
        online
        tab="jdk"
        onTab={vi.fn()}
        editing={null}
        onCloseEdit={vi.fn()}
        onSaveEdit={onSaveEdit}
        pendingDelete={null}
        onCloseDelete={vi.fn()}
        onConfirmDelete={vi.fn()}
      />,
    )
    rerender(
      <RuntimeAddDrawer
        open={false}
        onOpenChange={vi.fn()}
        nodeId={1}
        online
        tab="jdk"
        onTab={vi.fn()}
        editing={jdkB}
        onCloseEdit={vi.fn()}
        onSaveEdit={onSaveEdit}
        pendingDelete={null}
        onCloseDelete={vi.fn()}
        onConfirmDelete={vi.fn()}
      />,
    )
    expect(screen.getByDisplayValue('Zulu')).toBeInTheDocument()
    expect(screen.queryByDisplayValue('Corretto')).not.toBeInTheDocument()

    // 即使上层误传非 JDK 行，也不得打开 JDK 编辑框。
    rerender(
      <RuntimeAddDrawer
        open={false}
        onOpenChange={vi.fn()}
        nodeId={1}
        online
        tab="jdk"
        onTab={vi.fn()}
        editing={nodeRow}
        onCloseEdit={vi.fn()}
        onSaveEdit={onSaveEdit}
        pendingDelete={null}
        onCloseDelete={vi.fn()}
        onConfirmDelete={vi.fn()}
      />,
    )
    expect(screen.queryByText('编辑 JDK 登记信息')).not.toBeInTheDocument()
  })
})
