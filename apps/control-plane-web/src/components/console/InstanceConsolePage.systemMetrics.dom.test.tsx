import { beforeEach, describe, expect, it } from 'vitest'
import { screen, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'

import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import InstanceConsolePage from './InstanceConsolePage'

/** 
 * 无探针可用性语义（447）：探针不可用时 TPS/MSPT/在线数在页眉 vitals 带
 * 显式渲染「不可用」，**不再**显示 0 / -1 / 「需探针」伪值，并伴一枚 ServerProbe 未连接芯片。
 * CPU/内存/运行时长与探针无关，仍展示真实值。（密度治理后概览 KPI 卡行已并入页眉 vitals。）
 */
function vitalValue(label: string): HTMLElement {
  // 页眉 vitals 分段（密度治理后 KPI 卡行已并入页眉）：label 在 muted <span>，值在同 wrapper 的 <b>。
  const labelEl = screen.getAllByText(label).find((el) => el.tagName === 'SPAN' && el.parentElement?.querySelector('b'))
  expect(labelEl, `未找到 vitals 标签「${label}」`).toBeTruthy()
  return labelEl!.parentElement!.querySelector('b') as HTMLElement
}

describe('InstanceConsolePage 无探针可用性契约（447）', () => {
  beforeEach(() => {
    loginMockUser()
  })

  it('无探针仍展示 CPU、RSS、运行时长，TPS/在线数与图表按可用性显「不可用」', async () => {
    server.use(
      http.get(API('/instances/:id/metrics'), () => HttpResponse.json({
        tps: -1,
        onlinePlayers: -1,
        memoryMb: 1536,
        msptMillis: 0,
        threads: 0,
        cpuPercent: 37.4,
        heapMaxMb: 0,
        uptimeSeconds: 3661,
        worlds: [],
        probeAvailable: false,
        // 三源皆无（探针未装、SLP/Query 不可达）：可用性位全 false。
        playersAvailable: false,
        motdAvailable: false,
        versionAvailable: false,
        maxPlayersAvailable: false,
        playerNamesAvailable: false,
        pluginsAvailable: false,
        mapAvailable: false,
        slpAvailable: false,
        queryAvailable: false,
        sourceMask: 0,
      })),
      http.get(API('/instances/:id/server-state'), ({ params }) => HttpResponse.json({
        instanceId: Number(params.id),
        connected: false,
        available: false,
        state: null,
        error: '探针未连入',
      })),
      // 探针从未接入的实例没有任何历史序列（数据面一致口径：没有探针就没有采集），
      // devmock 默认供给序列不符合该场景——桩为空序列，图表走空态提示分支。
      http.get(API('/metrics/series'), () =>
        HttpResponse.json({ resolution: 'raw', from: '', to: '', series: [] }),
      ),
    )

    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1' })

    // 密度治理后：CPU/内存/运行时长在页眉 vitals 带各仅一处；与探针无关，仍显示真实值。
    expect(await screen.findAllByText('37%')).toHaveLength(1)
    expect(vitalValue('内存')).toHaveTextContent('1536M')
    expect(screen.getByText('1h 1m')).toBeInTheDocument()

    // 顶栏（方案 B）：探针缺失折叠为聚合芯片，悬停可见说明。
    const chip = screen.getByText('ServerProbe 未连接')
    expect(chip.closest('span')).toHaveAttribute('title', '探针未连入，部分在线玩家与世界数据为预览值')

    // 页眉 vitals：TPS/MSPT/在线 均显「不可用」——不出现 0 / -1 / 「需探针」。
    expect(vitalValue('TPS')).toHaveTextContent('不可用')
    expect(vitalValue('MSPT')).toHaveTextContent('不可用')
    expect(vitalValue('在线')).toHaveTextContent('不可用')
    expect(screen.queryByText('需探针')).not.toBeInTheDocument()
    expect(screen.queryByText('-1/—')).not.toBeInTheDocument()
    // 「不可用」全页仅 vitals 三处（TPS/MSPT/在线，去重后无双份）。
    expect(screen.getAllByText('不可用')).toHaveLength(3)

    // 该卡片容器已由手写 `<section>` 换成共享 Card（渲染为 div + data-slot="card"），
    // 故定位方式随之改为按 data-slot 取整块卡片，断言内容不变。
    const chart = screen.getByRole('heading', { name: 'TPS / MSPT' }).closest('[data-slot="instance-panel-frame"]') as HTMLElement
    expect(within(chart).getByText('探针未连入，部分在线玩家与世界数据为预览值')).toBeInTheDocument()
    // 折条时代遗留类名已随手写 sparkline 一并移除；探针缺失时连图表曲线也不应渲染。
    expect(chart.querySelector('.grid-cols-24')).not.toBeInTheDocument()
    expect(chart.querySelector('.recharts-line-curve')).not.toBeInTheDocument()
    expect(screen.queryByText('TPS 低于 18，建议检查插件或实体数量')).not.toBeInTheDocument()
    expect(screen.queryByText('mock-api')).not.toBeInTheDocument()
  })
})
