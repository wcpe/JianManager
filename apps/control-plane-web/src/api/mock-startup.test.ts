import { afterEach, describe, expect, it, vi } from 'vitest'

describe('请求接管开关', () => {
  afterEach(() => {
    vi.unstubAllEnvs()
    vi.resetModules()
  })

  it.each([
    ['0', false], ['false', false], ['', false], [undefined, false], ['1', true],
  ] as const)('VITE_MOCK 为 %s 时按明确的开关值启动', async (value, expected) => {
    vi.stubEnv('VITE_MOCK', value)
    const { mockEnabled } = await import('./mock-startup')
    expect(mockEnabled).toBe(expected)
  })
})
