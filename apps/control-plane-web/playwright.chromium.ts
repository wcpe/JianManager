import { chromium, type FullConfig } from '@playwright/test'

/**
 * 每次验收只检查一次。直接启动 Playwright 会使用的浏览器，覆盖仅安装完整
 * Chromium 却缺少 headless shell 的情况。连接远程浏览器时无需本地二进制。
 */
export default async function checkChromium({ projects }: FullConfig) {
  const project = projects.find(({ use }) => (use.browserName ?? use.defaultBrowserType ?? 'chromium') === 'chromium' && !use.connectOptions)
  if (!project) return
  const { channel, headless, launchOptions } = project.use
  try {
    const browser = await chromium.launch({
      ...launchOptions,
      channel: channel ?? launchOptions?.channel,
      headless: headless ?? launchOptions?.headless,
    })
    await browser.close()
  } catch (cause) {
    throw new Error(
      'Chromium 未能启动，页面用例尚未执行。请先运行 pnpm --filter control-plane-web exec playwright install chromium，并检查系统依赖及浏览器路径。',
      { cause },
    )
  }
}
