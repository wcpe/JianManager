import { describe, expect, it } from 'vitest'

import { canRunBatchAction } from './instance-batch'
import { instanceLifecycleControls, instanceLifecyclePresentation, isProvisioningInstance } from './instance-lifecycle-status'

describe('instanceLifecyclePresentation', () => {
  it('按面板用途控制操作，改名不会切换生产保护', () => {
    const item = { name: 'prod-shadow', status: 'RUNNING', tags: ['environment:prod', 'namespace:prod'] }
    const labels = { deployment: 'development', purpose: 'simulation', environment: 'prod', namespace: 'prod', conflict: false } as const
    expect(instanceLifecycleControls({ ...item, labels }).restart).toBe(true)
    expect(instanceLifecycleControls({ ...item, tags: ['env:test'] }).stop).toBe(true)
    expect(instanceLifecycleControls(item).stop).toBe(false)
    expect(instanceLifecycleControls({ ...item, labels: { ...labels, conflict: true } }).stop).toBe(false)
    expect(instanceLifecycleControls({ status: 'STOPPED', labels: {
      ...labels, deployment: 'production', purpose: 'production', environment: '', namespace: '',
    } }).start).toBe(false)
  })

  it('没有生命周期记录时，节点离线不等于有待确认的操作', () => {
    expect(instanceLifecycleControls({ status: 'DAMAGED' }, true).pending).toBe(false)
    expect(instanceLifecycleControls({ status: 'STOPPED', lifecycle: { inFlight: true } }, true).pending).toBe(true)
  })

  it('未识别的进程状态不当作关机', () => {
    expect(instanceLifecyclePresentation({ status: 'UNRECOGNIZED' })).toMatchObject({
      labelKey: 'instances.unknownStatus', tone: 'neutral', kind: 'notice',
    })
  })

  it('目录内仍有未纳管进程时普通、批量启动均需等待接管', () => {
    const row = { status: 'STOPPED', runtimeDriftPid: 42 }
    expect(instanceLifecycleControls(row).start).toBe(false)
    expect(canRunBatchAction(row, 'start')).toBe(false)
    expect(instanceLifecycleControls({ ...row, runtimeDriftPid: 0 }).start).toBe(true)
  })

  it('目录迁移中或未完成的实例均不能启动，失败后可移除记录', () => {
    const pending = { status: 'STOPPED', importState: 'pending' as const }
    const failed = { status: 'STOPPED', importState: 'failed' as const }
    expect(isProvisioningInstance(pending)).toBe(true)
    expect(instanceLifecycleControls(pending).start).toBe(false)
    expect(instanceLifecycleControls(failed).start).toBe(false)
    expect(instanceLifecyclePresentation(failed).kind).toBe('failed')
    expect(isProvisioningInstance(failed)).toBe(false)
  })

  it.each([
    ['操作失败，状态待心跳收敛: 启动失败: 上一代进程未在预算内退出', 'instances.lifecycle.operationFailed'],
    ['启动失败：上一代进程未在预算内退出', 'instances.lifecycle.startFailed'],
  ])('明确操作失败优先于保留的 STARTING 状态：%s', (statusReason, labelKey) => {
    const instance = { status: 'STARTING', statusReason }
    const result = instanceLifecyclePresentation(instance)
    expect(result.kind).toBe('failed')
    expect(result.tone).toBe('danger')
    expect(result.labelKey).toBe(labelKey)
    expect(result.transitioning).toBe(false)
    expect(result.detail).toBe(statusReason)
    expect(instance.status).toBe('STARTING')
  })
  it('不把巡检、配额和泛化待确认文本误称启动失败或 RPC 待确认', () => {
    for (const statusReason of ['配额超限已停止（内存）', '需要人工待确认后再操作', '进程侧证据显示实例仍在运行（心跳清单暂缺）']) {
      const result = instanceLifecyclePresentation({ status: 'STOPPED', statusReason })
      expect(result.kind).toBe('notice')
      expect(result.tone).toBe('warning')
      expect(result.detail).toBe(statusReason)
    }
  })

  it('HTTP 未返回时说明提交中，不改写也不声明后端已进入 STARTING', () => {
    const instance = { status: 'STOPPED', statusReason: '之前的启动错误' }
    const result = instanceLifecyclePresentation(instance, { pendingAction: 'start' })
    expect(result.kind).toBe('submitting')
    expect(result.labelFallback).toBe('启动请求提交中')
    expect(result.detail).toBe('正在提交请求，等待控制面受理')
    expect(instance.status).toBe('STOPPED')
  })
  it('把 RPC/传输取消的待确认结果显示为琥珀待收敛，而不是启动失败', () => {
    const result = instanceLifecyclePresentation({
      status: 'STARTING',
      statusReason: '操作结果待确认，状态查询/心跳收敛: Worker 未连接',
    })

    expect(result.kind).toBe('awaiting_confirmation')
    expect(result.tone).toBe('warning')
    expect(result.detail).toBe('操作结果待确认，状态查询/心跳收敛: Worker 未连接')
  })

  it('复核已确认终态后解除待确认标记，保留真正的操作失败', () => {
    const terminal = { status: 'STOPPED', lifecycle: { business: 'exited' } }
    const resolved = instanceLifecyclePresentation({ ...terminal, statusReason: '操作结果待确认，状态查询/心跳收敛: 连接断开' })
    expect(resolved.kind).toBe('stopped')
    expect(resolved.transitioning).toBe(false)
    expect(instanceLifecyclePresentation({ ...terminal, statusReason: '停止失败: 拒绝访问' }).detail).toContain('拒绝访问')
  })

  it('把真实启动失败原因保持为明确的红色失败', () => {
    const result = instanceLifecyclePresentation({
      status: 'CRASHED',
      statusReason: '启动失败：上一代进程未在预算内退出',
    })

    expect(result.kind).toBe('failed')
    expect(result.tone).toBe('danger')
    expect(result.detail).toBe('启动失败：上一代进程未在预算内退出')
  })

  it('没有后端原因时只说明正在收敛，不编造进度或 READY', () => {
    const result = instanceLifecyclePresentation({ status: 'STARTING', statusReason: '' })

    expect(result.kind).toBe('starting')
    expect(result.tone).toBe('warning')
    expect(result.detail).toContain('等待')
    expect(result.detail).not.toMatch(/\d+%|READY|就绪/)
  })

  it('卡片和列表使用相同的搭建中语义', () => {
    const result = instanceLifecyclePresentation({
      status: 'STOPPED',
      statusReason: '搭建中：正在下载核心（完成前请勿启动）',
    }, { provisioning: true })

    expect(result.kind).toBe('provisioning')
    expect(result.tone).toBe('warning')
    expect(result.detail).toContain('搭建中：正在下载核心')
  })
})
