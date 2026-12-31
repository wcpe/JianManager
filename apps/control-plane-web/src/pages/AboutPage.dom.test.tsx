import { afterEach, describe, expect, it, vi } from 'vitest'
import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { usePermissionsStore } from '@/stores/permissions'
import { renderWithProviders } from '@/test/render'
import { loginMockUser } from '@/test/auth'
import { copyToClipboard } from '@/lib/shared/clipboard'
import { useSystemInfo } from '@/api/systemInfo'
import AboutPage from './AboutPage'

vi.mock('@/api/systemInfo', () => ({ useSystemInfo: vi.fn() }))
vi.mock('@/lib/shared/clipboard', () => ({ copyToClipboard: vi.fn(async () => true) }))

describe('关于', () => {
  const initial = usePermissionsStore.getState()
  afterEach(() => {
    usePermissionsStore.setState(initial)
    vi.clearAllMocks()
  })

  it('展示两端版本，复制原始版本号，项目许可可展开并保留第三方清单入口', async () => {
    const user = userEvent.setup()
    loginMockUser()
    usePermissionsStore.setState({ loaded: true, isPlatformAdmin: true })
    vi.mocked(useSystemInfo).mockReturnValue({ data: { version: 'v1.2.3+local.4' } } as ReturnType<typeof useSystemInfo>)
    renderWithProviders(<AboutPage />)
    expect(screen.getByRole('heading', { name: '关于' })).toBeVisible()
    expect(screen.getByText('v1.2.3+local.4')).toBeVisible()
    expect(screen.getByText('前端版本')).toBeVisible()
    await user.click(screen.getByRole('button', { name: '复制面板版本' }))
    expect(copyToClipboard).toHaveBeenCalledWith('v1.2.3+local.4')
    await user.click(screen.getByText('MIT License'))
    expect(screen.getByText(/Permission is hereby granted/)).toBeVisible()
    expect(screen.getByRole('link', { name: /第三方开源许可/ })).toHaveAttribute('href', '/licenses')
  })

  it('面板信息不可用时仍展示前端版本和 MIT 协议，非管理员无第三方清单入口', () => {
    loginMockUser()
    usePermissionsStore.setState({ loaded: true, isPlatformAdmin: false, nodes: new Set(['license.read']) })
    vi.mocked(useSystemInfo).mockReturnValue({ isLoading: false } as ReturnType<typeof useSystemInfo>)
    renderWithProviders(<AboutPage />)
    expect(screen.getByText('暂时无法获取')).toBeVisible()
    expect(screen.getByRole('button', { name: '复制前端版本' })).toBeEnabled()
    expect(screen.queryByRole('button', { name: '复制面板版本' })).toBeNull()
    expect(screen.getByText('MIT License')).toBeVisible()
    expect(screen.queryByRole('link', { name: /第三方开源许可/ })).toBeNull()
  })
})
