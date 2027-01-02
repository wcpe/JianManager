import { describe, expect, it } from 'vitest'
import { layoutKey, paneWidth, readLayout, rememberLayout } from './instance-layout'
import { leavingInstanceWorkspace, reportInstanceDraft, clearInstanceDrafts } from '@/lib/console/console-draft-registry'

describe('详情页离开保护与布局偏好', () => {
  it('草稿只关心实际卸载，保留跨实例编辑，表单和命令分别清签', () => {
    reportInstanceDraft(77, 'config', true)
    reportInstanceDraft(77, 'command', true)
    try {
      expect(leavingInstanceWorkspace('/instances/77', '/instances/78')).toBe(false)
      expect(leavingInstanceWorkspace('/instances/78', '/logs')).toBe(true)
      reportInstanceDraft(77, 'command', false)
      expect(leavingInstanceWorkspace('/instances/78', '/tasks')).toBe(true)
      expect(leavingInstanceWorkspace('/instances/78', '/instances')).toBe(true)
      reportInstanceDraft(77, 'config', false)
      expect(leavingInstanceWorkspace('/instances/77', '/logs')).toBe(false)
    } finally {
      clearInstanceDrafts(77)
    }
  })

  it('账号、实例、屏幕分别记忆，宽度和标签异常时收敛', () => {
    const key = layoutKey(91, 99)
    localStorage.setItem(key, JSON.stringify({ side: ['bot','bot','unknown'], width: -5 }))
    expect(readLayout(key).side).toEqual(['bot'])
    expect(readLayout(key).width).toBe(50)
    rememberLayout(key, { compact: false, width: paneWidth(83) })
    rememberLayout(key, { desktop: true })
    expect(readLayout(key)).toMatchObject({ compact: false, desktop: true, width: 65, side: ['bot'] })
    expect(readLayout(layoutKey(90, 99)).side).toEqual([])
    expect(readLayout(layoutKey(91, 98)).side).toEqual([])
    expect(paneWidth(9)).toBe(35)
    expect(paneWidth(52)).toBe(50)
    localStorage.removeItem(key)
  })
})
