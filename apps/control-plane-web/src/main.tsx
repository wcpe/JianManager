import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { createBrowserRouter, RouterProvider } from 'react-router'
import InstanceDraftGuard from '@/components/console/InstanceDraftGuard'
import { QueryClientProvider } from '@tanstack/react-query'
// 在任何页面挂载之前注册主语言包，其中包含联邦日志文案。
import '@/i18n'
import './index.css'
import { initThemeFromStorage } from '@jianmanager/ui/lib/theme'
import { queryClient } from '@/lib/shared/query-client'
import { InitialRoute, prepareInitialRoute } from '@/lib/shared/initial-route'
import { useAuthStore } from '@/stores/auth'
import App from './App'
import { mockEnabled, trackMockStartup } from './api/mock-startup'

// 首屏无闪 + 登录/初始化页也套主题：在 React 挂载前先把
// 主题色（data-theme）与明暗（class）套到 <html>，早于任何组件渲染。
initThemeFromStorage()

/** 
 * VITE_MOCK=1 时启 MSW Service Worker，整站打到内存假后端（`npm run dev:mock`）。
 * 动态 import 确保 mock 代码不进生产包。否则直连真后端，行为不变。
 *
 *阶段 6 补丁：
 * - worker 起来之前先还原调试面板持久化的四个旋钮（延迟 / 数据量 / 轮询间隔 / 请求日志）：
 *   `applyPersistedMockRuntime()` 内含「按档位重播种 + 补写登录会话」，替代原先散在这里的
 *   `resetDb()` + 会话补写逻辑；worker 由 devmock 的 `startMockWorker()` 启动——它默认
 *   `quiet`，不再把每个请求的 handler 与响应体打进控制台。
 * - worker 起来之后再挂调试面板，并给 queryClient 装上全局轮询控制（默认 1s 覆盖全部
 *   `refetchInterval`，见 components/devtools/mock-polling.ts）。
 * 面板与轮询控制都是动态 import，生产构建里 `mockEnabled` 为假、
 * 这些分支会被静态消除，mock 相关代码不进产物。
 */
async function enableMocking() {
  const [{ startMockWorker, worker }, runtime, { gitHubSourceHandlers }] = await Promise.all([
    import('@jianmanager/devmock/browser'),
    import('@jianmanager/devmock/runtime-control'),
    import('./components/devtools/gitHubSourceMock'),
  ])
  worker.use(...gitHubSourceHandlers)
  // 内存假后端刷新即重置，但 localStorage 仍存 token / 各档位——还原档位时顺带补一个会话，
  // 使 mock 模式刷新后保持登录（否则刷新→会话丢→首个 API 401→跳登录，整站不可持续点）。
  runtime.applyPersistedMockRuntime()
  await startMockWorker()
}

async function installMockTools() {
  const [{ installMockPollingControl, loadPersistedPollingExclude }, { mountMockControlPanel }] = await Promise.all([
    import('./components/devtools/mock-polling'),
    import('./components/devtools/mount-mock-control-panel'),
  ])
  // 白名单留空 = 全部轮询查询都归面板管；黑名单是面板里点掉的那些（刷新后保持调试现场）
  installMockPollingControl(queryClient, { exclude: loadPersistedPollingExclude() })
  mountMockControlPanel()
}

// 模拟模式下先启动请求接管，避免登录、权限和刷新先打到 Vite 代理。
if (mockEnabled) {
  const worker = enableMocking()
  // 浏览器验收只等当前启动结果，开发面板的加载不阻塞登录。
  const status = window as Window & { __JM_MOCK_READY__?: boolean }
  trackMockStartup(worker, (ready) => { status.__JM_MOCK_READY__ = ready })
  void worker.then(
    () => installMockTools().catch((err) => console.error('[mock] 加载调试面板失败：', err)),
    (err) => console.error('[mock] 启动失败，控制台将以真后端模式继续：', err),
  )
}

async function mount() {
  const initial = await prepareInitialRoute(window.location.pathname, useAuthStore.getState().isAuthenticated)
  // 保留现有的子路由树。数据路由器可在 push、replace 和浏览器前进后退之前统一询问。
  const router = createBrowserRouter([{ path: '*', element: <><InstanceDraftGuard /><App /></> }])
  createRoot(document.getElementById('root')!).render(
    <StrictMode>
      <QueryClientProvider client={queryClient}>
        <InitialRoute.Provider value={initial}>
          <RouterProvider router={router} />
        </InitialRoute.Provider>
      </QueryClientProvider>
    </StrictMode>,
  )
}

void mount()
