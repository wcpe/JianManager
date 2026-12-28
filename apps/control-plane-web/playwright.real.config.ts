import { defineConfig, devices } from '@playwright/test'

// 直连独立 CP 的内嵌前端或指向它的非 mock 前端，不自动启动 webServer。
// REAL_CP_BASE_URL、REAL_CP_USER、REAL_CP_PASS 供两组用例共用。助手还需要 REAL_CP_DB。
export default defineConfig({
  testDir: './e2e',
  globalSetup: './playwright.chromium.ts',
  testMatch: ['**/approvals-page.spec.ts', '**/assistant-page-context-real.spec.ts', '**/firstpaint.spec.ts'],
  forbidOnly: true,
  retries: 0,
  timeout: 60_000,
  expect: { timeout: 30_000 },
  fullyParallel: false,
  workers: 1,
  reporter: [['list']],
  use: {
    baseURL: process.env.REAL_CP_BASE_URL ?? 'http://127.0.0.1:5299',
    trace: 'off',
    screenshot: 'off',
  },
  projects: [{ name: 'chromium', metadata: { realCP: true }, use: { ...devices['Desktop Chrome'] } }],
})
