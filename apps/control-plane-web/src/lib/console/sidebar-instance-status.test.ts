import { describe, expect, it } from 'vitest'
import type { InstanceInfo } from '@/lib/instances/instance-types'
import { sidebarInstanceStatus, sidebarLifecycleControls } from './sidebar-instance-status'
import { comparatorOf, type PanelRow } from './sidebar-sections'

function row(status: string, patch: Partial<InstanceInfo> = {}): PanelRow {
  const inst = { id: 1, status, name: 'server', ...patch } as InstanceInfo
  return { kind: 'instance', inst }
}

describe('侧栏状态与排序', () => {
  it('节点明确离线时，即使没有生命周期记录也不允许启动或重启', () => {
    expect(sidebarLifecycleControls({ status: 'STOPPED' }, true).start).toBe(false)
    expect(sidebarLifecycleControls({ status: 'RUNNING' }, true).restart).toBe(false)
  })

  it.each([
    [row('STOPPED', { statusReason: '搭建中' }), 'provisioning', 'transition'],
    [row('DAMAGED', { statusReason: '重建中' }), 'rebuilding', 'transition'],
    [row('STOPPED', { importState: 'pending' }), 'importing', 'transition'],
    [row('STOPPED', { importState: 'failed' }), 'importFailed', 'abnormal'],
    [row('STOPPED', { runtimeDriftPid: 123 }), 'unmanaged', 'abnormal'],
    [row('STARTING', { statusReason: '启动失败：进程退出' }), 'startFailed', 'abnormal'],
    [row('RUNNING', { statusReason: '操作结果待确认：等待节点响应' }), 'pending', 'abnormal'],
    [row('UNRECOGNIZED'), 'unknown', 'abnormal'],
  ] as const)('实例 %j 按 %s 展示并隐藏过期指标', (item, state, filter) => {
    expect(sidebarInstanceStatus(item)).toMatchObject({ state, filter, live: false })
  })

  it('错误先于过渡态，正常运行和关机依次排在后面', () => {
    const input = [row('STOPPED'), row('RUNNING'), row('STARTING'), row('DAMAGED')]
    expect(input.sort(comparatorOf('status')).map(item => sidebarInstanceStatus(item).state))
      .toEqual(['damaged', 'starting', 'running', 'stopped'])
  })

  it('收藏快照即使曾经运行，也不能展示当前指标', () => {
    expect(sidebarInstanceStatus({
      kind: 'snapshot', snap: { id: 1, uuid: 'server-a', nodeId: 1, status: 'RUNNING', name: 'demo' },
    })).toMatchObject({ historical: true, live: false, state: 'running' })
  })
})
