import { describe, expect, it } from 'vitest'
import { newUUID } from './uuid'

describe('newUUID', () => {
  it('生成 RFC4122 v4 形态且每次不同', () => {
    const a = newUUID()
    const b = newUUID()
    expect(a).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/)
    expect(b).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/)
    expect(a).not.toBe(b)
  })
})
