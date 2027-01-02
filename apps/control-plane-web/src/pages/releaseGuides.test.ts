import {describe,it,expect} from 'vitest'
import zh from '@/i18n/zh.json'
import en from '@/i18n/en.json'
import {actions,guidesSince,releases,validateJournal} from './releaseGuides'
describe('release guidance',()=>{
 it('keeps old tours and offers only the additional steps after an upgrade',()=>{
  expect(new Set(releases.map(r=>r.version)).size).toBe(releases.length)
  const first='0.0.0-dev+gabc.pack20260101000000'
  const second='0.0.0-dev+gdef.pack20260102000000'
  expect(guidesSince(first,'')).toContain('node')
  expect(guidesSince(second,first)).toEqual([])
  for(const release of releases){
   for(const item of release.items){
    expect(actions[item]).toMatch(/^\/(setup|about|users|notifications)/)
    for(const locale of [zh,en]){
     for(const suffix of ['','Hint','How'])expect(locale.walk[item+suffix as keyof typeof locale.walk]).toBeTruthy()
    }
   }
  }
 })
 it('requires both notes and a walkthrough decision when publishing',()=>{
  expect(()=>validateJournal('1.99.0',{'1.99.0':['Updated']})).toThrow()
  expect(()=>validateJournal(releases[0].version,{})).toThrow()
  expect(()=>validateJournal(releases[0].version,{[releases[0].version]:['Release']})).not.toThrow()
 })
})
