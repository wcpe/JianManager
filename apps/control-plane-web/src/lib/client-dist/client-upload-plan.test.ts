import { describe, it, expect, vi } from 'vitest'
import { createHash } from 'node:crypto'
import {
  AGGREGATE_MAX_FILE_BYTES,
  HASH_MAX_FILE_BYTES,
  BATCH_MAX_FILES,
  BATCH_MAX_TOTAL_BYTES,
  shouldHash,
  uploadRouteFor,
  packBatches,
  chunkList,
  runLimited,
  createProgressTracker,
  sha256HexOfBlob,
} from './client-upload-plan'

/** 上传增效纯逻辑：分路 / 装箱 / 并发池 / 单调进度 / 浏览器 hash。 */

describe('分路（shouldHash / uploadRouteFor）', () => {
  it('≤8MiB 走聚合、>8MiB 走分块（边界含 8MiB 本身）', () => {
    expect(uploadRouteFor(0)).toBe('aggregate')
    expect(uploadRouteFor(AGGREGATE_MAX_FILE_BYTES)).toBe('aggregate')
    expect(uploadRouteFor(AGGREGATE_MAX_FILE_BYTES + 1)).toBe('chunked')
  })

  it('≤256MiB 才算 hash 参与预查', () => {
    expect(shouldHash(HASH_MAX_FILE_BYTES)).toBe(true)
    expect(shouldHash(HASH_MAX_FILE_BYTES + 1)).toBe(false)
    expect(shouldHash(0)).toBe(true)
  })
})

describe('packBatches 贪心装箱', () => {
  const item = (size: number) => ({ size })

  it('数量上限：201 个 1 字节文件 → 200 + 1 两批（保序）', () => {
    const items = Array.from({ length: BATCH_MAX_FILES + 1 }, (_, i) => ({ size: 1, i }))
    const batches = packBatches(items, (x) => x.size)
    expect(batches).toHaveLength(2)
    expect(batches[0]).toHaveLength(BATCH_MAX_FILES)
    expect(batches[1]).toHaveLength(1)
    // 保序：扁平化后与输入一致。
    expect(batches.flat().map((x) => x.i)).toEqual(items.map((x) => x.i))
  })

  it('字节上限：5 个 8MiB → 32MiB 封顶分两批（4+1）', () => {
    const items = Array.from({ length: 5 }, () => item(AGGREGATE_MAX_FILE_BYTES))
    const batches = packBatches(items, (x) => x.size)
    expect(batches).toHaveLength(2)
    expect(batches[0]).toHaveLength(4)
    expect(batches[0].reduce((s, x) => s + x.size, 0)).toBe(BATCH_MAX_TOTAL_BYTES)
    expect(batches[1]).toHaveLength(1)
  })

  it('空输入 → 零批；单条目 → 单批', () => {
    expect(packBatches([], () => 0)).toEqual([])
    expect(packBatches([item(3)], (x) => x.size)).toHaveLength(1)
  })

  it('每批都不超过双上限（随机体积模糊验证）', () => {
    const items = Array.from({ length: 500 }, (_, i) => item(((i * 7919) % AGGREGATE_MAX_FILE_BYTES) + 1))
    const batches = packBatches(items, (x) => x.size)
    for (const b of batches) {
      expect(b.length).toBeLessThanOrEqual(BATCH_MAX_FILES)
      expect(b.reduce((s, x) => s + x.size, 0)).toBeLessThanOrEqual(BATCH_MAX_TOTAL_BYTES)
    }
    expect(batches.flat()).toHaveLength(items.length)
  })
})

describe('chunkList', () => {
  it('按固定大小切分（余量成尾批）', () => {
    expect(chunkList([1, 2, 3, 4, 5], 2)).toEqual([[1, 2], [3, 4], [5]])
    expect(chunkList([], 3)).toEqual([])
  })
  it('非法 size 抛错', () => {
    expect(() => chunkList([1], 0)).toThrow()
  })
})

describe('runLimited 有限并发任务池', () => {
  it('并发峰值不超过 limit 且结果保序', async () => {
    let active = 0
    let peak = 0
    let release!: () => void
    const gate = new Promise<void>((resolve) => { release = resolve })
    const tasks = Array.from({ length: 10 }, (_, i) => async () => {
      active += 1
      peak = Math.max(peak, active)
      await gate
      active -= 1
      return i * 2
    })
    const result = runLimited(tasks, 4)
    const firstWave = active
    release()
    const out = await result
    expect(firstWave).toBe(4)
    expect(peak).toBe(4)
    expect(out).toEqual(tasks.map((_, i) => i * 2))
  })

  it('fail-fast：首错后不再启动新任务，以首错拒绝', async () => {
    const started: number[] = []
    const boom = new Error('boom')
    let release!: () => void
    const gate = new Promise<void>((resolve) => { release = resolve })
    const tasks = Array.from({ length: 8 }, (_, i) => async () => {
      started.push(i)
      if (i === 1) throw boom
      await gate
      return i
    })
    const result = runLimited(tasks, 2)
    release()
    await expect(result).rejects.toBe(boom)
    expect(started).toEqual([0, 1])
  })

  it('拒绝原因为 null 时仍应停止分派，不能返回带空位的成功结果', async () => {
    const skipped = vi.fn(async () => 3)
    await expect(runLimited([async () => Promise.reject(null), skipped], 1)).rejects.toBeNull()
    expect(skipped).not.toHaveBeenCalled()
  })

  it.each([0, -1, 0.5, NaN, Infinity])('拒绝非法并发上限 %s', async (limit) => {
    const task = vi.fn(async () => 1)
    await expect(runLimited([task], limit)).rejects.toThrow()
    expect(task).not.toHaveBeenCalled()
  })

  it('signal 已中止时不再派发并抛 AbortError', async () => {
    const ac = new AbortController()
    ac.abort()
    const ran: number[] = []
    const tasks = [async () => ran.push(0), async () => ran.push(1)]
    await expect(runLimited(tasks, 2, ac.signal)).rejects.toMatchObject({ name: 'AbortError' })
    expect(ran).toHaveLength(0)
  })

  it('空任务表 → 空结果', async () => {
    expect(await runLimited([], 3)).toEqual([])
  })
})

describe('createProgressTracker 单调进度聚合', () => {
  it('完成累计 + 在途求和，汇报单调不倒退', () => {
    const seen: number[] = []
    const tr = createProgressTracker(100, (n) => seen.push(n))
    tr.setInflight('a', 10)
    tr.setInflight('b', 20)
    expect(tr.current()).toBe(30)
    // 在途回退（如重试）：聚合原始值下降但汇报不回退。
    tr.setInflight('b', 5)
    expect(tr.current()).toBe(30)
    tr.complete('a', 40) // 完成量可大于在途报量（按任务总字节入账）
    expect(tr.current()).toBe(45)
    // 全程单调。
    for (let i = 1; i < seen.length; i++) expect(seen[i]).toBeGreaterThanOrEqual(seen[i - 1])
  })

  it('封顶 totalBytes、忽略 NaN 与负值', () => {
    const tr = createProgressTracker(50)
    tr.setInflight('x', Number.NaN)
    tr.setInflight('x', -5)
    expect(tr.current()).toBe(0)
    tr.complete('x', 999)
    expect(tr.current()).toBe(50)
  })

  it('totalBytes=0 时恒为 0（不产生 NaN 百分比输入）', () => {
    const tr = createProgressTracker(0)
    tr.setInflight('a', 10)
    tr.complete('a', 10)
    expect(tr.current()).toBe(0)
  })
})

describe('sha256HexOfBlob', () => {
  it('已知向量：sha256("abc")', async () => {
    const hex = await sha256HexOfBlob(new Blob(['abc']))
    expect(hex).toBe('ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad')
  })

  it('空内容：sha256("")', async () => {
    const hex = await sha256HexOfBlob(new Blob([]))
    expect(hex).toBe('e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855')
  })

  it('HTTP 非安全上下文无 WebCrypto 时，JS 兜底仍符合已知向量', async () => {
    vi.stubGlobal('crypto', {})
    try {
      expect(await sha256HexOfBlob(new Blob(['abc']))).toBe(
        'ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad',
      )
      expect(await sha256HexOfBlob(new Blob([]))).toBe(
        'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
      )
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('JS 兜底跨多个 64 字节块时与 node:crypto 逐字节一致（覆盖消息调度/压缩块边界）', async () => {
    vi.stubGlobal('crypto', {})
    try {
      // 55/56/63/64/65 覆盖补位与块边界，其余覆盖多块与大于一页的输入。
      const sizes = [0, 1, 55, 56, 63, 64, 65, 119, 120, 127, 128, 1000, 65543, 1 << 20]
      for (const size of sizes) {
        const bytes = new Uint8Array(size)
        for (let i = 0; i < size; i += 1) bytes[i] = (i * 31 + 7) & 0xff
        const expected = createHash('sha256').update(bytes).digest('hex')
        await expect(sha256HexOfBlob(new Blob([bytes])), `size=${size}`).resolves.toBe(expected)
      }
    } finally {
      vi.unstubAllGlobals()
    }
  })
})

describe('常量与服务端上限镜像（防漂移备忘）', () => {
  it('阈值取值与 spec §3/§4 一致', () => {
    expect(AGGREGATE_MAX_FILE_BYTES).toBe(8 * 1024 * 1024)
    expect(BATCH_MAX_FILES).toBe(200)
    expect(BATCH_MAX_TOTAL_BYTES).toBe(32 * 1024 * 1024)
    expect(HASH_MAX_FILE_BYTES).toBe(256 * 1024 * 1024)
  })
})