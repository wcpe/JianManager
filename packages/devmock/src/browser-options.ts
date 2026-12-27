import type { StartOptions } from 'msw/browser'

/** 统一封装 MSW 3 的浏览器启动配置，避免旧版未处理帧配置回流。 */
export function createMockWorkerStartOptions(quiet: boolean): StartOptions {
  return { onUnhandledFrame: 'bypass', quiet }
}
