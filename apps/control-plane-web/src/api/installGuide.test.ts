import { describe, expect, it } from 'vitest'
import { nodeVerified, sourceVerified, type GuideState } from './installGuide'
describe('first run readiness', () => {
  const state = {
    workerId: 2, online:true, secure:true, logging:true, fresh:true, revision:1, bound:true, ready:true,
    sourceState:'ready', commit:'a'.repeat(40), head:'a'.repeat(40),
  } as GuideState
  it('requires current worker, logging and TLS evidence', () => {
    expect(nodeVerified(state)).toBe(true)
    for (const field of ['online','fresh','secure','logging','workerId']) {
      expect(nodeVerified({...state,[field]:false})).toBe(false)
    }
  })
  it('does not treat a queued sync or a previous commit as ready', () => {
    expect(sourceVerified(state)).toBe(true)
    for (const patch of [{sourceState:'pending'},{bound:false},{commit:'b'.repeat(40)},{ready:false},{head:'',commit:''}]) {
      expect(sourceVerified({...state,...patch})).toBe(false)
    }
  })
})

import { sourceReason,workerReason } from './installGuide'
describe('guide troubleshooting',()=>{
 it('does not treat a missing enrollment, a cold start and a failing collector as identical',()=>{
  const node={workerId:2,online:true,fresh:true,logging:false,secure:true} as GuideState
  expect(workerReason({...node,workerId:0})).toBe('unregistered')
  expect(workerReason({...node,nodeIssue:'starting'})).toBe('starting')
  expect(workerReason({...node,fresh:false})).toBe('stale')
  expect(workerReason(node)).toBe('ingest')
  expect(workerReason({...node,logging:true})).toBe('healthy')
 })
 it('separates a local head from a bound and verified source',()=>{
  const src={head:'a'.repeat(40),revision:0} as GuideState
  expect(sourceReason(src)).toBe('unbound')
  expect(sourceReason({...src,head:''})).toBe('mirrorMissing')
  const binding={...src,bound:true,revision:1}
  expect(sourceReason({...binding,sourceState:'error'})).toBe('sourceFailed')
  expect(sourceReason({...binding,sourceState:'syncing'})).toBe('syncing')
  expect(sourceReason({...binding,sourceState:'ready',commit:src.head,ready:true})).toBe('matched')
 })
})
