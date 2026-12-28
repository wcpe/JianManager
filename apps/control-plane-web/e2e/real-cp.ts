import type { TestInfo } from '@playwright/test'

const REAL_CP_CONFIG_HINT =
  'REAL_CP_REQUIRED=1 需要使用 --config playwright.real.config.ts，并设置 REAL_CP_BASE_URL、REAL_CP_USER、REAL_CP_PASS'

/** 在发出登录请求前校验真实控制面配置，避免把凭据发送给默认 mock 站点。 */
export function assertRealCPConfig(info: TestInfo) {
  if (process.env.REAL_CP_REQUIRED === '1' && info.project.metadata.realCP !== true) {
    throw new Error(REAL_CP_CONFIG_HINT)
  }
}

// 专用配置与显式要求真实后端的运行都应暴露环境错误。
export function isRealCPRequired(info: TestInfo) {
  assertRealCPConfig(info)
  return info.project.metadata.realCP === true || process.env.REAL_CP_REQUIRED === '1'
}

// 仅在直连真实 CP 时读取，避免给非预期站点发送另一套环境的凭据。
export function realCPAccount() {
  const { REAL_CP_USER: username = 'admin', REAL_CP_PASS: password } = process.env
  if (!password) throw new Error('请通过 REAL_CP_PASS 指定隔离控制面的测试账号密码')
  return { username, password }
}
