import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import api from '@/api/client'
import {
  executeBusinessBatch,
  executeBusinessBatchStream,
  BusinessBatchStreamError,
  type BusinessBatchExecuteResponse,
  type BusinessBatchProgress,
} from './businessBatch'

/**
 * 批量下发的流式解析测。
 *
 * SSE 手写解析最容易错在三处，用例逐个盯住：
 *   - 跨 chunk 边界的分帧（一个帧被拆成两次 read）
 *   - 不以空行收尾的最后一帧（服务端关闭时可能不补 \n\n）
 *   - 未知/畸形帧不能中断整条流（否则面板会永远停在「执行中」）
 */

/** 把字符串包成 fetch 能返回的流。 */
function streamOf(chunks: string[]): ReadableStream<Uint8Array> {
  const enc = new TextEncoder()
  return new ReadableStream({
    start(controller) {
      for (const c of chunks) controller.enqueue(enc.encode(c))
      controller.close()
    },
  })
}

/** 构造一个 SSE 响应。 */
function sseResponse(chunks: string[]): Response {
  return new Response(streamOf(chunks), {
    status: 200,
    headers: { 'Content-Type': 'text/event-stream' },
  })
}

beforeEach(() => {
  vi.stubGlobal('fetch', vi.fn())
  // `ensureFreshToken` 读 localStorage 拿 accessToken。node 环境没有它，
  // 用最小 stub 满足读取路径即可——本测试不关心鉴权，只关心 SSE 解析。
  vi.stubGlobal('localStorage', {
    getItem: () => null,
    setItem: () => {},
    removeItem: () => {},
  })
})

afterEach(() => {
  vi.unstubAllGlobals()
})

const baseInput = {
  domain: 'serverops',
  action: 'player.kick',
  requestId: 'req-1',
  target: { instanceIds: [1, 2] },
}

const donePayload: BusinessBatchExecuteResponse = {
  requestId: 'req-1',
  total: 2,
  succeeded: 2,
  failed: 0,
  offline: 0,
  results: [],
}

describe('批量执行请求体', () => {
  it.each(['JSON', 'SSE'])('%s 模式以 JSON 对象发送表单载荷，不改写数字', async (mode) => {
    const input = { ...baseInput, payload: '{"externalId":9007199254740993}' }
    let body: unknown
    if (mode === 'JSON') {
      const post = vi.spyOn(api, 'post').mockResolvedValue({ data: donePayload })
      try {
        await executeBusinessBatch(input)
        body = post.mock.calls[0]?.[1]
      } finally {
        post.mockRestore()
      }
    } else {
      vi.mocked(fetch).mockResolvedValue(sseResponse([]))
      await executeBusinessBatchStream(input, { onProgress: () => {}, onDone: () => {} })
      body = vi.mocked(fetch).mock.calls[0]?.[1]?.body
    }
    expect(body).toContain('"payload":{"externalId":9007199254740993}')
  })

  it('省略空白载荷，拒绝非对象而不发出请求', async () => {
    const handlers = { onProgress: () => {}, onDone: () => {} }
    await expect(executeBusinessBatchStream({ ...baseInput, payload: '[]' }, handlers)).rejects.toThrow(
      '批量载荷须为 JSON 对象或留空',
    )
    expect(fetch).not.toHaveBeenCalled()
    vi.mocked(fetch).mockResolvedValue(sseResponse([]))
    await executeBusinessBatchStream({ ...baseInput, payload: ' ' }, handlers)
    const body = vi.mocked(fetch).mock.calls[0]?.[1]?.body
    expect(JSON.parse(String(body))).toEqual(baseInput)
  })
})

describe('executeBusinessBatchStream', () => {
  it('解析 progress 与 done 两类帧', async () => {
    vi.mocked(fetch).mockResolvedValue(
      sseResponse([
        'event: progress\ndata: {"done":1,"total":2,"succeeded":1,"failed":0,"offline":0}\n\n',
        `event: done\ndata: ${JSON.stringify(donePayload)}\n\n`,
      ]),
    )

    const progresses: BusinessBatchProgress[] = []
    let done: BusinessBatchExecuteResponse | undefined
    await executeBusinessBatchStream(baseInput, {
      onProgress: (p) => progresses.push(p),
      onDone: (r) => {
        done = r
      },
    })

    expect(progresses).toHaveLength(1)
    expect(progresses[0].done).toBe(1)
    expect(done?.succeeded).toBe(2)
  })

  it('帧被拆到多个 chunk 时仍能正确拼接', async () => {
    // 故意在 JSON 中间切开
    vi.mocked(fetch).mockResolvedValue(
      sseResponse([
        'event: progress\ndata: {"done":1,"to',
        'tal":2,"succeeded":1,"failed":0,"offline":0}\n\n',
      ]),
    )

    const progresses: BusinessBatchProgress[] = []
    await executeBusinessBatchStream(baseInput, {
      onProgress: (p) => progresses.push(p),
      onDone: () => {},
    })

    expect(progresses).toHaveLength(1)
    expect(progresses[0].total).toBe(2)
  })

  it('最后一帧没有尾部空行时也要处理', async () => {
    vi.mocked(fetch).mockResolvedValue(
      sseResponse([`event: done\ndata: ${JSON.stringify(donePayload)}`]),
    )

    let done: BusinessBatchExecuteResponse | undefined
    await executeBusinessBatchStream(baseInput, {
      onProgress: () => {},
      onDone: (r) => {
        done = r
      },
    })

    expect(done?.total).toBe(2)
  })

  it('畸形帧不中断整条流', async () => {
    vi.mocked(fetch).mockResolvedValue(
      sseResponse([
        'event: progress\ndata: {not json}\n\n',
        `event: done\ndata: ${JSON.stringify(donePayload)}\n\n`,
      ]),
    )

    let done: BusinessBatchExecuteResponse | undefined
    await executeBusinessBatchStream(baseInput, {
      onProgress: () => {},
      onDone: (r) => {
        done = r
      },
    })

    // 前一个坏帧被吞掉，终态帧照常送达
    expect(done?.succeeded).toBe(2)
  })

  it.each([
    [409, { error: 'CONFIRMATION_REQUIRED', message: '需要确认令牌' }, 'CONFIRMATION_REQUIRED'],
    [403, { code: 'BUSINESS_ACTION_FORBIDDEN', message: '策略不允许下发' }, 'BUSINESS_ACTION_FORBIDDEN'],
  ] as const)('HTTP %s 错误保留服务端错误码和提示', async (status, body, code) => {
    vi.mocked(fetch).mockResolvedValue(
      new Response(JSON.stringify(body), {
        status,
        headers: { 'Content-Type': 'application/json' },
      }),
    )

    await expect(
      executeBusinessBatchStream(baseInput, { onProgress: () => {}, onDone: () => {} }),
    ).rejects.toMatchObject({ name: 'BusinessBatchStreamError', code, status, message: body.message })
  })

  it('响应不是事件流时抛 UNSUPPORTED', async () => {
    vi.mocked(fetch).mockResolvedValue(
      new Response(JSON.stringify(donePayload), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    )

    await expect(
      executeBusinessBatchStream(baseInput, { onProgress: () => {}, onDone: () => {} }),
    ).rejects.toBeInstanceOf(BusinessBatchStreamError)
  })
})
