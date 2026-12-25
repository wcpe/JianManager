import { beforeAll, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18n from 'i18next'
import { initReactI18next, I18nextProvider } from 'react-i18next'
import type { ReactNode } from 'react'
import NodeRuntimeSection, {
  type RuntimeCandidateView,
} from '@/components/views/nodes/NodeRuntimeSection'

const testI18n = i18n.createInstance()
void testI18n.use(initReactI18next).init({
  lng: 'zh-CN',
  fallbackLng: 'zh-CN',
  resources: {
    'zh-CN': {
      translation: {
        common: { cancel: '取消', delete: '删除' },
        nodes: {
          jdkManaged: '托管',
          jdkExternal: '外部',
          runtimeLib: {
            title: '运行时',
            subtitle: '扫描节点常见安装路径，发现可登记的 JDK。',
            scan: '扫描发现',
            scanTitle: '扫描发现运行时',
            scanning: '正在扫描节点常见安装路径…',
            scanEmpty: '未发现运行时候选',
            alreadyRegistered: '已在库',
            register: '入库所选（{{count}}）',
            empty: '尚无运行时',
          },
        },
      },
    },
  },
  interpolation: { escapeValue: false },
})

beforeAll(() => {
  // Radix Dialog 依赖 ResizeObserver；jsdom 未必提供。
  globalThis.ResizeObserver ??= class ResizeObserver {
    observe() {}
    unobserve() {}
    disconnect() {}
  }
})

type SectionProps = Parameters<typeof NodeRuntimeSection>[0]

function renderSection(props: Partial<SectionProps> = {}) {
  const handlers: SectionProps = {
    onScan: vi.fn().mockResolvedValue([]),
    onRegister: vi.fn().mockResolvedValue(0),
    ...props,
  }
  function Wrapper({ children }: { children: ReactNode }) {
    return <I18nextProvider i18n={testI18n}>{children}</I18nextProvider>
  }
  const result = render(<NodeRuntimeSection {...handlers} />, { wrapper: Wrapper })
  return { ...handlers, ...result }
}

const candidates: RuntimeCandidateView[] = [
  { type: 'jdk', vendor: 'temurin', majorVersion: 21, version: '21.0.2', arch: 'amd64', path: '/opt/jdks/temurin-21', alreadyRegistered: true },
  { type: 'jdk', vendor: 'Zulu', majorVersion: 17, version: '17.0.12', arch: 'amd64', path: '/opt/jdks/zulu-17', alreadyRegistered: false },
  { type: 'nodejs', vendor: 'nodejs', majorVersion: 22, version: '22.11.0', arch: 'amd64', path: '/usr/local/bin/node', alreadyRegistered: false },
]

describe('NodeRuntimeSection', () => {
  it('只展示 JDK 候选，已登记项目禁选', async () => {
    const user = userEvent.setup()
    // 自带 mock 而非取 renderSection 的返回值：后者是可被 props 覆盖的联合类型，
    // 拿它断言 `.mock.calls` 既不类型安全、也容易断到默认 mock 上（详见先前 307 测试的教训）。
    const onRegister = vi.fn<(picked: RuntimeCandidateView[]) => Promise<number>>().mockResolvedValue(1)
    const { onScan } = renderSection({
      onScan: vi.fn().mockResolvedValue(candidates),
      onRegister,
    })

    await user.click(screen.getByRole('button', { name: /扫描发现/ }))
    expect(onScan).toHaveBeenCalledTimes(1)
    expect(await screen.findByText('扫描发现运行时')).toBeInTheDocument()

    // jdk 候选与已登记路径相同 → 标「已在库」且禁勾；新 JDK 候选可勾。
    expect(await screen.findByText('已在库')).toBeInTheDocument()
    const jdkCheckbox = screen.getByRole('checkbox', { name: '/opt/jdks/zulu-17' })
    expect(screen.queryByRole('checkbox', { name: '/usr/local/bin/node' })).not.toBeInTheDocument()
    expect(jdkCheckbox).toBeEnabled()
    expect(screen.getByRole('checkbox', { name: '/opt/jdks/temurin-21' })).toBeDisabled()

    // 未勾选时入库按钮禁用；勾选 新 JDK 候选后入库，且只上报被勾中的那一条。
    expect(screen.getByRole('button', { name: /入库所选/ })).toBeDisabled()
    await user.click(jdkCheckbox)
    await user.click(screen.getByRole('button', { name: /入库所选/ }))

    await waitFor(() => expect(onRegister).toHaveBeenCalledTimes(1))
    expect(onRegister.mock.calls[0][0].map((c) => c.path)).toEqual(['/opt/jdks/zulu-17'])
    // 上报成功 1 条 → 视图关闭模态（列表由外壳刷新，不在此断言）。
    await waitFor(() => expect(screen.queryByText('扫描发现运行时')).not.toBeInTheDocument())
  })

  it('重扫返回已登记候选时全部禁勾，入库按钮保持禁用', async () => {
    const user = userEvent.setup()
    const allRegistered = candidates.map((c) => ({ ...c, alreadyRegistered: true }))
    const { onScan } = renderSection({
      // 首次未登记 → 第二次全部已在库（模拟入库后重扫）。
      onScan: vi
        .fn()
        .mockResolvedValueOnce(candidates)
        .mockResolvedValueOnce(allRegistered),
      onRegister: vi.fn().mockResolvedValue(1),
    })

    await user.click(screen.getByRole('button', { name: /扫描发现/ }))
    await user.click(await screen.findByRole('checkbox', { name: '/opt/jdks/zulu-17' }))
    await user.click(screen.getByRole('button', { name: /入库所选/ }))
    await waitFor(() => expect(screen.queryByText('扫描发现运行时')).not.toBeInTheDocument())

    await user.click(screen.getByRole('button', { name: /扫描发现/ }))
    expect(onScan).toHaveBeenCalledTimes(2)
    await waitFor(() => expect(screen.getAllByText('已在库')).toHaveLength(2))
    expect(screen.getByRole('checkbox', { name: '/opt/jdks/zulu-17' })).toBeDisabled()
    expect(screen.getByRole('button', { name: /入库所选/ })).toBeDisabled()
  })
})
