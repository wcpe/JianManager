import { describe, it, expect } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useQueryClient, type QueryClient } from '@tanstack/react-query'
import { renderWithProviders } from '@/test/render'
import { mockInject } from '@jianmanager/devmock/inject'
import LoginPage from './LoginPage'

/** 触发 setup-status 重取的探针：把 queryClient 交回用例，并模拟 main.tsx 的 invalidateQueries 重取。 */
function RefetchTrigger({ onClient }: { onClient: (client: QueryClient) => void }) {
  const queryClient = useQueryClient()
  return (
    <button
      type="button"
      onClick={() => {
        onClient(queryClient)
        void queryClient.invalidateQueries({ queryKey: ['setup-status'] })
      }}
    >
      触发 setup-status 重取
    </button>
  )
}

/** 
 * LoginPage 强断言纵切（样例，地基随附）：验 render harness + 假后端 auth 联动 + 错误注入。
 * 注：错误凭据(401) 触发整页刷新的回归断言归「登录失败刷新」fix（sdd-fix-bug），不在地基样例内。
 */
async function fillAndSubmit(username: string, password: string) {
  const user = userEvent.setup()
  await user.type(screen.getByLabelText('用户名'), username)
  await user.type(screen.getByLabelText('密码'), password)
  await user.click(screen.getByRole('button', { name: '登录' }))
}

describe('LoginPage（mock 假后端）', () => {
  it('合法 returnTo → 登录后返回原页面', async () => {
    const returnTo = '/instances?status=running#terminal'
    renderWithProviders(<LoginPage />, { route: `/login?returnTo=${encodeURIComponent(returnTo)}` })
    await screen.findByLabelText('用户名')
    await fillAndSubmit('admin', 'admin123')
    await waitFor(() => {
      expect(`${window.location.pathname}${window.location.search}${window.location.hash}`).toBe(returnTo)
    })
  })

  it.each([
    ['协议外部 URL', 'https://evil.example/path'],
    ['协议相对外部 URL', '//evil.example/path'],
    ['登录页循环', '/login/again?reason=expired'],
    ['初始化页循环', '/setup/step?from=login'],
  ])('%s returnTo → 登录后回首页', async (_name, returnTo) => {
    renderWithProviders(<LoginPage />, { route: `/login?returnTo=${encodeURIComponent(returnTo)}` })
    await screen.findByLabelText('用户名')
    await fillAndSubmit('admin', 'admin123')
    await waitFor(() => expect(window.location.pathname).toBe('/'))
  })

  it('无 returnTo → 登录后回首页', async () => {
    renderWithProviders(<LoginPage />, { route: '/login' })
    await screen.findByLabelText('用户名')
    await fillAndSubmit('admin', 'admin123')
    await waitFor(() => expect(window.location.pathname).toBe('/'))
  })

  it('注入 500 → 显示错误提示，停留登录页', async () => {
    mockInject('post', '/auth/login', { kind: 'status', status: 500, body: { message: '服务器内部错误' } })
    renderWithProviders(<LoginPage />, { route: '/login' })
    await screen.findByLabelText('用户名')
    await fillAndSubmit('admin', 'admin123')
    expect(await screen.findByText(/服务器内部错误|登录失败/)).toBeInTheDocument()
    expect(window.location.pathname).toBe('/login')
  })

  it('setup-status 首次失败后重取在途不回跳整屏加载，密码显隐状态不被卸载', async () => {
    const user = userEvent.setup()
    // 首次 /setup/status 失败（与 mock 模式首批请求抢在 MSW 接管前发出同型：落定成 error 但无数据）
    mockInject('get', '/setup/status', { kind: 'status', status: 500 })
    let client: QueryClient | undefined
    renderWithProviders(
      <>
        <LoginPage />
        <RefetchTrigger onClient={(c) => { client = c }} />
      </>,
      { route: '/login' },
    )
    await screen.findByLabelText('用户名')
    await user.type(screen.getByLabelText('密码'), 'secret123')
    await user.click(screen.getByRole('button', { name: '显示密码' }))
    expect(screen.getByLabelText('密码')).toHaveAttribute('type', 'text')

    // 把重取挂起，制造「invalidateQueries 重取」的在途窗口
    mockInject('get', '/setup/status', { kind: 'delay', ms: 500 })
    await user.click(screen.getByRole('button', { name: '触发 setup-status 重取' }))
    await waitFor(() => {
      expect(client?.getQueryState(['setup-status'])?.fetchStatus).toBe('fetching')
    })

    // 修复前这里会是「加载中...」：整个表单被卸掉，PasswordInput 的显隐状态随之丢失
    expect(screen.queryByText('加载中...')).not.toBeInTheDocument()
    expect(screen.getByLabelText('密码')).toHaveAttribute('type', 'text')
    expect(screen.getByRole('button', { name: '隐藏密码' })).toBeInTheDocument()

    // 重取落地后仍是同一份表单与显隐状态
    await waitFor(() => {
      expect(client?.getQueryState(['setup-status'])?.fetchStatus).toBe('idle')
    })
    expect(screen.getByLabelText('密码')).toHaveAttribute('type', 'text')
    expect(screen.getByRole('button', { name: '隐藏密码' })).toBeInTheDocument()
  })
})
