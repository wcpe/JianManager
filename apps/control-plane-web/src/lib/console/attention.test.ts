import { describe, expect, it } from 'vitest'
import type { TFunction } from 'i18next'

import { buildAttentionEntries, formatRelativeTime } from './attention'
import type { InstanceInfo } from '@/lib/instances/instance-types'
import type { Task } from '@/lib/tasks/task-status'
import type { AlertEventInfo } from '@/lib/alerts/alert-contracts'

/**
 * 「需处理」组装的纯逻辑契约。
 *
 * 这是首页点名清单与页眉铃铛共用的一份算法，排错一处两处全错，故单独钉住：
 * - rank 排序（崩溃 0 < 失败任务 1 < 严重告警 1.5 < 警告 2）决定「最紧急的排最前」；
 * - 告警 href 推导（实例维度直达详情 / 其余回退 /alerts）是这条链路最易写错的分支；
 * - 告警级别过滤（只有 critical/error/warning/warn 进清单，info 不进）；
 * - 崩溃实例不编造时间（契约上没有崩溃时刻）。
 */

/** 简化版 t：有 defaultValue 返回之，否则返回 key（足够覆盖本模块用到的三处文案键）。 */
const t = ((key: string, defaultValue?: string) => defaultValue ?? key) as unknown as TFunction

function inst(over: Partial<InstanceInfo>): InstanceInfo {
  return {
    id: 1, uuid: 'u', nodeId: 1, name: 'srv', type: 'minecraft_java', role: 'backend',
    processType: 'direct', status: 'CRASHED', startCommand: 'x', workDir: '/x', serverPort: 1,
    autoStart: false, autoRestart: false, tags: '', createdAt: '2026-01-01T00:00:00Z', ...over,
  }
}

function task(over: Partial<Task>): Task {
  return {
    id: 1, taskId: 'tk', nodeId: 1, kind: 'jdk_install', state: 'failed', progress: 0,
    title: '任务', detail: '', error: '', result: '', cancelRequested: false, createdBy: 1,
    createdAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-01T00:05:00Z', ...over,
  }
}

function alertEvt(over: Partial<AlertEventInfo>): AlertEventInfo {
  return {
    id: 1, ruleId: 1, targetId: 0, level: 'critical', triggerType: 'status', value: 1,
    message: 'msg', count: 1, resolved: false, firedAt: '2026-01-01T00:03:00Z',
    acknowledged: false, read: false, ...over,
  }
}

const nodeNames = new Map([[1, 'node-a']])

describe('buildAttentionEntries rank 排序', () => {
  it('崩溃实例 < 失败任务 < 严重告警 < 警告', () => {
    const entries = buildAttentionEntries({
      crashedItems: [inst({ id: 1 })],
      failedTasks: [task({ taskId: 't1' })],
      alertEvents: [alertEvt({ id: 2, level: 'warning' }), alertEvt({ id: 3, level: 'critical' })],
      nodeNames,
      t,
    })
    expect(entries.map((e) => e.kind)).toEqual(['instance', 'task', 'alert', 'alert'])
    expect(entries.map((e) => e.rank)).toEqual([0, 1, 1.5, 2])
  })

  it('空输入返回空数组', () => {
    expect(buildAttentionEntries({ crashedItems: [], failedTasks: [], alertEvents: [], nodeNames, t })).toEqual([])
  })
})

describe('buildAttentionEntries 字段组装', () => {
  it('崩溃实例：detail 拼节点名 + statusReason，跳实例详情，无 at（不编造崩溃时刻）', () => {
    const [e] = buildAttentionEntries({
      crashedItems: [inst({ id: 7, nodeId: 1, statusReason: '进程异常退出' })],
      failedTasks: [], alertEvents: [], nodeNames, t,
    })
    expect(e.href).toBe('/instances/7')
    expect(e.detail).toBe('node-a · 进程异常退出')
    expect(e.statusLevel).toBe('danger')
    expect(e.at).toBeUndefined()
  })

  it('失败任务：detail 取 error，href 带 taskId 且 url 编码，at 取 updatedAt', () => {
    const [e] = buildAttentionEntries({
      crashedItems: [],
      failedTasks: [task({ taskId: 'a b/c', error: '下载超时', updatedAt: '2026-01-01T01:00:00Z' })],
      alertEvents: [], nodeNames, t,
    })
    expect(e.href).toBe(`/tasks?task=${encodeURIComponent('a b/c')}`)
    expect(e.detail).toBe('下载超时')
    expect(e.at).toBe('2026-01-01T01:00:00Z')
  })
})

describe('buildAttentionEntries 崩溃时刻匹配（crashEvents 专项查询）', () => {
  it('crashEvents 中同实例的未解决 instance_crash 提供 at（取最早 firedAt）', () => {
    const [e] = buildAttentionEntries({
      crashedItems: [inst({ id: 7 })],
      failedTasks: [], alertEvents: [],
      crashEvents: [
        alertEvt({ id: 1, triggerType: 'instance_crash', targetId: 7, firedAt: '2026-01-01T00:03:00Z' }),
        alertEvt({ id: 2, triggerType: 'instance_crash', targetId: 7, firedAt: '2026-01-01T00:01:00Z' }),
      ],
      nodeNames, t,
    })
    // 多条匹配取最早一条：第一次崩溃时刻比最近一次更接近「已经崩了多久」。
    expect(e.at).toBe('2026-01-01T00:01:00Z')
  })

  it('匹配从严：triggerType 非 instance_crash 或 targetId 不同则不留 at（不编造）', () => {
    const [e] = buildAttentionEntries({
      crashedItems: [inst({ id: 7 })],
      failedTasks: [], alertEvents: [],
      crashEvents: [
        // metric 类告警虽也挂在实例上，但触发时刻与崩溃时刻没有必然关系。
        alertEvt({ id: 1, triggerType: 'metric', targetId: 7 }),
        // 别的实例的崩溃事件不该算到本实例头上。
        alertEvt({ id: 2, triggerType: 'instance_crash', targetId: 8 }),
      ],
      nodeNames, t,
    })
    expect(e.at).toBeUndefined()
  })

  it('未传 crashEvents 时回落到 alertEvents 窗口匹配（页眉现状，兼容旧行为）', () => {
    const [e] = buildAttentionEntries({
      crashedItems: [inst({ id: 7 })],
      failedTasks: [],
      alertEvents: [alertEvt({ triggerType: 'instance_crash', targetId: 7, firedAt: '2026-01-01T00:02:00Z' })],
      nodeNames, t,
    })
    expect(e.at).toBe('2026-01-01T00:02:00Z')
  })

  it('同为崩溃实例：崩得越久排越前（持续越久越该先修），无 at 的排最后', () => {
    const entries = buildAttentionEntries({
      crashedItems: [
        inst({ id: 1, name: 'no-match' }),      // 无匹配事件
        inst({ id: 2, name: 'crashed-recent' }), // 刚崩 1 小时
        inst({ id: 3, name: 'crashed-long' }),   // 已崩 3 天
      ],
      failedTasks: [], alertEvents: [],
      crashEvents: [
        alertEvt({ id: 1, triggerType: 'instance_crash', targetId: 2, firedAt: '2026-01-08T00:00:00Z' }),
        alertEvt({ id: 2, triggerType: 'instance_crash', targetId: 3, firedAt: '2026-01-05T00:00:00Z' }),
      ],
      nodeNames, t,
    })
    expect(entries.map((e) => e.title)).toEqual(['crashed-long', 'crashed-recent', 'no-match'])
  })

  it('rank 仍是第一排序键：崩得久也不越过 rank 边界', () => {
    const entries = buildAttentionEntries({
      crashedItems: [inst({ id: 1, name: 'inst' })],
      failedTasks: [task({ taskId: 't1' })],
      alertEvents: [],
      crashEvents: [alertEvt({ triggerType: 'instance_crash', targetId: 1, firedAt: '2025-01-01T00:00:00Z' })],
      nodeNames, t,
    })
    expect(entries.map((e) => e.kind)).toEqual(['instance', 'task'])
  })
})

describe('buildAttentionEntries 告警处理', () => {
  it('实例维度告警（instanceName + targetId>0）直达实例详情，标题含实例名', () => {
    const [e] = buildAttentionEntries({
      crashedItems: [], failedTasks: [],
      alertEvents: [alertEvt({ targetId: 11, instanceName: 'example-hub', message: '反复崩溃' })],
      nodeNames, t,
    })
    expect(e.href).toBe('/instances/11')
    expect(e.title).toBe('example-hub · 反复崩溃')
  })

  it('非实例维度告警（无 instanceName / targetId=0）回退 /alerts，标题只用 message', () => {
    const [noName] = buildAttentionEntries({
      crashedItems: [], failedTasks: [],
      alertEvents: [alertEvt({ targetId: 5, message: '节点 CPU 高' })],
      nodeNames, t,
    })
    expect(noName.href).toBe('/alerts')
    expect(noName.title).toBe('节点 CPU 高')

    const [zeroTarget] = buildAttentionEntries({
      crashedItems: [], failedTasks: [],
      alertEvents: [alertEvt({ targetId: 0, instanceName: 'x', message: 'm' })],
      nodeNames, t,
    })
    expect(zeroTarget.href).toBe('/alerts')
  })

  it('只收 critical/error/warning/warn，info 级不进清单', () => {
    const entries = buildAttentionEntries({
      crashedItems: [], failedTasks: [],
      alertEvents: [
        alertEvt({ id: 1, level: 'info' }),
        alertEvt({ id: 2, level: 'critical' }),
        alertEvt({ id: 3, level: 'warning' }),
        alertEvt({ id: 4, level: 'error' }),
        alertEvt({ id: 5, level: 'warn' }),
      ],
      nodeNames, t,
    })
    expect(entries.map((e) => e.key)).toEqual(['alert:2', 'alert:4', 'alert:3', 'alert:5'])
  })

  it('critical/error 为严重（danger），warning/warn 为警告（warning）', () => {
    const entries = buildAttentionEntries({
      crashedItems: [], failedTasks: [],
      alertEvents: [alertEvt({ id: 1, level: 'critical' }), alertEvt({ id: 2, level: 'warning' })],
      nodeNames, t,
    })
    expect(entries.find((e) => e.key === 'alert:1')?.statusLevel).toBe('danger')
    expect(entries.find((e) => e.key === 'alert:2')?.statusLevel).toBe('warning')
  })

  it('at 优先取 lastFiredAt（反复触发看最近一次），缺省回退 firedAt', () => {
    const [withLast] = buildAttentionEntries({
      crashedItems: [], failedTasks: [],
      alertEvents: [alertEvt({ firedAt: '2026-01-01T00:03:00Z', lastFiredAt: '2026-01-01T02:00:00Z' })],
      nodeNames, t,
    })
    expect(withLast.at).toBe('2026-01-01T02:00:00Z')

    const [noLast] = buildAttentionEntries({
      crashedItems: [], failedTasks: [],
      alertEvents: [alertEvt({ firedAt: '2026-01-01T00:03:00Z' })],
      nodeNames, t,
    })
    expect(noLast.at).toBe('2026-01-01T00:03:00Z')
  })
})

describe('formatRelativeTime', () => {
  it('秒/分/时/天分档', () => {
    const now = Date.now()
    expect(formatRelativeTime(new Date(now - 30_000).toISOString(), 'zh-CN')).toMatch(/秒|前/)
    expect(formatRelativeTime(new Date(now - 5 * 60_000).toISOString(), 'zh-CN')).toMatch(/分钟/)
    expect(formatRelativeTime(new Date(now - 3 * 3600_000).toISOString(), 'zh-CN')).toMatch(/小时/)
    expect(formatRelativeTime(new Date(now - 2 * 86400_000).toISOString(), 'zh-CN')).toMatch(/天/)
  })

  it('无效/空输入返回空串（不显示，而非输出噪声）', () => {
    expect(formatRelativeTime(undefined, 'zh-CN')).toBe('')
    expect(formatRelativeTime('not-a-date', 'zh-CN')).toBe('')
  })
})
