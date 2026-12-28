import type { TestInfo } from '@playwright/test'

// 专用配置与显式要求真实后端的运行都应暴露环境错误。
export function isRealCPRequired(info: TestInfo) {
  return info.project.metadata.realCP === true || process.env.REAL_CP_REQUIRED === '1'
}

// 仅在直连真实 CP 时读取，避免给非预期站点发送另一套环境的凭据。
export function realCPAccount() {
  const { REAL_CP_USER: username = 'admin', REAL_CP_PASS: password } = process.env
  if (!password) throw new Error('请通过 REAL_CP_PASS 指定隔离控制面的测试账号密码')
  return { username, password }
}
