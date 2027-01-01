import { expect, it } from 'vitest'
import { claimInboxSignal, inboxPath } from './inbox-signal'

it('does not replay the previous incident when a newer one closes', () => {
  const data = new Map<string, string>()
  const storage = { getItem: (k: string) => data.get(k), setItem: (k: string, v: string) => data.set(k, v) } as unknown as Storage
  expect(['a','b','a','a2'].map(key => claimInboxSignal(storage, 7, key))).toEqual([true, true, false, true])
  expect(claimInboxSignal(storage, 8, 'a')).toBe(true)
})
it('allows local links only, including timeline steps', () => {
  for (const href of ['//example.invalid', '/\\example.invalid', 'https://example.invalid', '/\t/example.invalid']) {
    expect(inboxPath(href)).toBeUndefined()
  }
  expect(inboxPath('/tasks?task=check')).toBe('/tasks?task=check')
})
