import { describe, it, expect, vi, beforeEach } from 'vitest'

// 用 hoisted mock 暴露 post spy，断言 dispatchBusiness 拼装的请求体。
const { postMock, getMock } = vi.hoisted(() => ({ postMock: vi.fn(), getMock: vi.fn() }))
vi.mock('@/api/client', () => ({ default: { post: postMock, get: getMock } }))

import { dispatchBusiness, fetchBusinessManifest } from './business'

describe('dispatchBusiness 写动作横切参数', () => {
  beforeEach(() => {
    postMock.mockReset()
    getMock.mockReset()
    postMock.mockResolvedValue({ data: { instanceId: 1, domain: 'economy', action: 'deposit', available: true, output: null } })
  })

  it('读动作（无 opts）请求体 write=false 且不带 operationId/reason', async () => {
    await dispatchBusiness(1, 'economy', 'balance', '{"player":"a"}')
    expect(postMock).toHaveBeenCalledTimes(1)
    const [, body] = postMock.mock.calls[0]
    expect(body).toMatchObject({ domain: 'economy', action: 'balance', payload: '{"player":"a"}', write: false })
    expect(body.operationId).toBeUndefined()
    expect(body.reason).toBeUndefined()
  })

  it('写动作携带 write=true + operationId + reason', async () => {
    await dispatchBusiness(2, 'economy', 'deposit', '{"player":"a","amount":"10"}', {
      write: true,
      operationId: 'op-uuid-1',
      reason: '活动补偿',
    })
    const [url, body] = postMock.mock.calls[0]
    expect(url).toBe('/instances/2/business')
    expect(body).toMatchObject({
      domain: 'economy',
      action: 'deposit',
      write: true,
      operationId: 'op-uuid-1',
      reason: '活动补偿',
    })
  })

  it('写动作 operationId 直传不被改写（幂等键稳定性）', async () => {
    const stable = 'stable-op-key'
    await dispatchBusiness(3, 'inventory', 'give', '{}', { write: true, operationId: stable })
    const [, body] = postMock.mock.calls[0]
    expect(body.operationId).toBe(stable)
  })
})

describe('fetchBusinessManifest 归一化 ServerProbe manifest', () => {
  it('把 name/risk/inputSchema 映射成控制台动作契约', async () => {
    getMock.mockResolvedValue({
      data: {
        instanceId: 1,
        domain: 'jbis',
        action: 'manifest',
        available: true,
        output: {
          domains: {
            serverops: {
              actions: [
                { name: 'status', risk: 'READ', inputSchema: null },
                { name: 'config.set', risk: 'WRITE', inputSchema: '{"properties":{"file":{},"key":{}}}' },
              ],
            },
          },
        },
      },
    })

    const result = await fetchBusinessManifest(1)
    expect(result.output?.domains?.serverops?.actions).toEqual([
      { name: 'status', risk: 'READ', inputSchema: null, action: 'status', args: undefined, readOnly: true },
      { name: 'config.set', risk: 'WRITE', inputSchema: '{"properties":{"file":{},"key":{}}}', action: 'config.set', args: ['file', 'key'], readOnly: false },
    ])
  })

  it('保留完整声明，区分未提供动作和显式空列表', async () => {
    getMock.mockResolvedValue({
      data: { available: true, output: { domains: {
        serverops: { specDeclared: true, actions: [] },
        legacy: { specDeclared: true },
      } } },
    })
    const { output } = await fetchBusinessManifest(1)
    expect(output?.domains?.serverops).toEqual({ specDeclared: true, actions: [] })
    expect(output?.domains?.legacy?.actions).toBeUndefined()
  })
})
