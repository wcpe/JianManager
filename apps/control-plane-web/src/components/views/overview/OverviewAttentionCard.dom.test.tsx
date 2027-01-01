import { describe, it, expect, beforeEach } from 'vitest'
import { screen } from '@testing-library/react'
import { renderWithProviders } from '@/test/render'
import { loginMockUser } from '@/test/auth'
import { OverviewAttentionCard } from './OverviewAttentionCard'
import type { AttentionEntry } from '@/lib/console/attention'

/**
 * 「需处理」卡的条件色与清单放开（用户痛点回归锁）。
 *
 * 锁死的行为：
 * ① 清单含崩溃实例（kind='instance'）→ 头部图标块 danger 红（bg-status-danger/12）；
 * ② 只有告警/失败任务、没有崩溃 → 图标块 warning 橙，不得染红——
 *    红色只留给「有东西崩了」，否则普通告警也红，红色在页面失去信号价值；
 * ③ 空态（没有待办）→ 图标块回落中性色（bg-muted），同样不得染红/橙；
 * ④ 清单区不得再有 max-h-[168px] 内滚硬截断（5 条上限本身已是界，
 *    整页滚动态下内滚把可视行压到 3 条，用户实测「被压缩」）。
 *
 * 判定锚点是 Panel 头部图标块的 toneChipClass 类（`bg-status-danger/12` 等）——
 * 它们是 tone.ts 的契约常量，比浏览器解析后的 rgb 值更贴近源码语义。
 */

function crashEntry(key = 'inst:1'): AttentionEntry {
  return {
    key,
    rank: 0,
    kind: 'instance',
    title: 'proxy-0001',
    detail: 'alpha · 进程异常退出（exit code 137）',
    statusLabel: 'CRASHED',
    statusLevel: 'danger',
    href: '/instances/1',
  }
}

function alertEntry(key = 'alert:1'): AttentionEntry {
  return {
    key,
    rank: 2,
    kind: 'alert',
    title: 'CPU 使用率过高',
    detail: 'node alpha 持续超过阈值',
    statusLabel: 'warning',
    statusLevel: 'warning',
    href: '/alerts',
  }
}

function taskEntry(key = 'task:1'): AttentionEntry {
  return {
    key,
    rank: 1,
    kind: 'task',
    title: '备份 survival-1',
    detail: '磁盘空间不足',
    statusLabel: 'failed',
    statusLevel: 'danger',
    href: '/tasks',
  }
}

/** 头部图标块（Panel data-slot=panel-header 内第一个带 rounded-md 的 span）。 */
function iconChip(container: HTMLElement): HTMLElement | null {
  const header = container.querySelector('[data-slot="panel-header"]')
  return header?.querySelector('span.rounded-md') ?? null
}

beforeEach(() => {
  loginMockUser()
})

describe('OverviewAttentionCard 条件色', () => {
  it('含崩溃实例时图标块染 danger 红', () => {
    const { container } = renderWithProviders(
      <OverviewAttentionCard
        entries={[crashEntry(), alertEntry('alert:2')]}
        total={2}
        isLoading={false}
        isError={false}
        onOpen={() => {}}
      />,
    )
    const chip = iconChip(container)
    expect(chip?.className).toContain('bg-status-danger/12')
    expect(chip?.className).not.toContain('bg-status-warning/12')
    // 标题计数同步红色
    expect(screen.getByText('需处理').parentElement?.textContent).toContain('(2)')
    const count = screen.getByText('(2)')
    expect(count.className).toContain('text-status-danger')
  })

  it('仅告警/失败任务（无崩溃）时图标块染 warning 橙、不染红', () => {
    const { container } = renderWithProviders(
      <OverviewAttentionCard
        entries={[alertEntry(), taskEntry()]}
        total={2}
        isLoading={false}
        isError={false}
        onOpen={() => {}}
      />,
    )
    const chip = iconChip(container)
    expect(chip?.className).toContain('bg-status-warning/12')
    expect(chip?.className).not.toContain('bg-status-danger/12')
    const count = screen.getByText('(2)')
    expect(count.className).toContain('text-status-warning')
    expect(count.className).not.toContain('text-status-danger')
  })

  it('空态（没有待办）时图标块回落中性色，且给出中性空态文案', () => {
    const { container } = renderWithProviders(
      <OverviewAttentionCard
        entries={[]}
        total={0}
        isLoading={false}
        isError={false}
        onOpen={() => {}}
      />,
    )
    const chip = iconChip(container)
    expect(chip?.className).toContain('bg-muted')
    expect(chip?.className).not.toContain('bg-status-danger/12')
    expect(chip?.className).not.toContain('bg-status-warning/12')
    expect(screen.getByText(/当前没有需要处理的事项/)).toBeInTheDocument()
  })

  it('清单区不再有 max-h-[168px] 内滚硬截断', () => {
    const entries = Array.from({ length: 5 }, (_, i) => crashEntry(`inst:${i + 1}`))
    const { container } = renderWithProviders(
      <OverviewAttentionCard
        entries={entries}
        total={12}
        isLoading={false}
        isError={false}
        onOpen={() => {}}
      />,
    )
    // 内滚硬截断已按用户反馈移除：任何节点都不得再带 max-h-[168px]。
    expect(container.querySelector('.max-h-\\[168px\\]')).toBeNull()
    // 5 条全部渲染（不被可视窗口截到 3 条），超出的走「还有 N 项」。
    expect(screen.getAllByText(/proxy-0001/).length).toBeGreaterThanOrEqual(1)
    expect(screen.getByText(/还有 7 项未显示/)).toBeInTheDocument()
  })
})

describe('OverviewAttentionCard 局部失败（X2）', () => {
  /*
    「需处理」三路查询（崩溃实例 / 失败任务 / 告警）只有部分失败时：
    ① 不能把「没取到」当成「没有异常」宣布一切正常；
    ② 已成功加载的条目仍要展示（保住可用信息）；
    ③ 标题图标用警告橙（不是表示正常的 neutral 灰）。
  */
  it('部分来源失败且无条目：不显示「一切正常」，改为无法确认的提示', () => {
    const { container } = renderWithProviders(
      <OverviewAttentionCard
        entries={[]}
        total={0}
        isLoading={false}
        isError={false}
        failedSources={['alert']}
        onOpen={() => {}}
      />,
    )
    const notice = screen.getByTestId('attention-partial-error')
    // 点明是哪个来源失败
    expect(notice.textContent).toContain('告警')
    expect(notice.textContent).toContain('无法确认是否一切正常')
    // 不得宣布「一切正常，没有需要处理的事」这条正向结论
    expect(screen.queryByText('一切正常，没有需要处理的事')).toBeNull()
    // 头部图标块回到警告橙，不落回「一切正常」的中性色
    const chip = iconChip(container)
    expect(chip?.className).toContain('bg-status-warning/12')
    expect(chip?.className).not.toContain('bg-muted')
  })

  it('部分来源失败但有条目：列表照常展示，并附「可能不完整」提示', () => {
    renderWithProviders(
      <OverviewAttentionCard
        entries={[crashEntry()]}
        total={1}
        isLoading={false}
        isError={false}
        failedSources={['task', 'alert']}
        onOpen={() => {}}
      />,
    )
    expect(screen.getByText(/proxy-0001/)).toBeInTheDocument()
    const notice = screen.getByTestId('attention-partial-error')
    expect(notice.textContent).toContain('失败任务')
    expect(notice.textContent).toContain('告警')
    expect(notice.textContent).toContain('可能不完整')
    expect(screen.queryByText('一切正常，没有需要处理的事')).toBeNull()
  })

  it('三路全败走整卡错误态：不重复渲染局部提示，也不宣布一切正常', () => {
    renderWithProviders(
      <OverviewAttentionCard
        entries={[]}
        total={0}
        isLoading={false}
        isError
        failedSources={['instance', 'task', 'alert']}
        onOpen={() => {}}
      />,
    )
    expect(screen.getByText(/异常信息加载失败/)).toBeInTheDocument()
    expect(screen.queryByTestId('attention-partial-error')).toBeNull()
    expect(screen.queryByText('一切正常，没有需要处理的事')).toBeNull()
  })

  it('三路都成功且为空（无 failedSources）仍显示「一切正常」', () => {
    renderWithProviders(
      <OverviewAttentionCard
        entries={[]}
        total={0}
        isLoading={false}
        isError={false}
        onOpen={() => {}}
      />,
    )
    expect(screen.getByText(/当前没有需要处理的事项/)).toBeInTheDocument()
    expect(screen.queryByTestId('attention-partial-error')).toBeNull()
  })
})
