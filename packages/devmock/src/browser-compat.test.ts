import { describe, expect, it } from 'vitest'
import { createMockWorkerStartOptions } from './browser-options'

describe('MSW 3 浏览器启动配置', () => {
  it('使用 onUnhandledFrame 放行未处理的网络帧并保留 quiet 开关', () => {
    expect(createMockWorkerStartOptions(true)).toEqual({
      onUnhandledFrame: 'bypass',
      quiet: true,
    })
  })
})
