import { afterEach, describe, expect, it, vi } from 'vitest'
import { assertRealCPConfig, isRealCPRequired } from '../../../e2e/real-cp'
import { ensureDecisionData } from '../../../e2e/approval-contract'

type RealCPInfo = Parameters<typeof isRealCPRequired>[0]

function info(realCP: boolean): RealCPInfo {
  return { project: { metadata: realCP ? { realCP: true } : {} } } as RealCPInfo
}

afterEach(() => {
  vi.unstubAllEnvs()
})

describe('真实控制面 Playwright 配置', () => {
  it('默认 mock 配置在强制真实模式下立即报错，不发送登录请求', () => {
    vi.stubEnv('REAL_CP_REQUIRED', '1')
    expect(() => isRealCPRequired(info(false))).toThrow(/playwright\.real\.config\.ts/)
  })

  it('专用真实配置允许强制模式并保持真实项目标记', () => {
    vi.stubEnv('REAL_CP_REQUIRED', '1')
    const testInfo = info(true)
    expect(() => assertRealCPConfig(testInfo)).not.toThrow()
    expect(isRealCPRequired(testInfo)).toBe(true)
  })

  it('未强制真实模式时默认配置仍可运行 mock 验收', () => {
    expect(() => assertRealCPConfig(info(false))).not.toThrow()
    expect(isRealCPRequired(info(false))).toBe(false)
  })

  it('真实审批验收拒绝空列表，mock 空态仍可通过', () => {
    expect(ensureDecisionData([], false)).toBe(false)
    expect(() => ensureDecisionData([], true)).toThrow(/至少一条待审批记录/)
    expect(ensureDecisionData([{ id: 1 }], true)).toBe(true)
  })
})
