import { beforeEach, describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import { http, HttpResponse } from 'msw'

import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import i18n from '@/i18n'
import { buildWatchItems } from '@/components/views/console/console-kpi-parts'
import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import InstanceConsolePage from './InstanceConsolePage'

/** 
 * 采集优先级链三态渲染：
 * - 探针 + 直探：TPS/在线以探针为准，来源芯片列出全部命中来源。
 * - 仅直探（SLP）：探针缺失 TPS「不可用」，在线数回落 SLP 真实值。
 * - 三源皆无：TPS/在线均「不可用」，无来源芯片（不显示 0）。
 */
function vitalValue(label: string): HTMLElement {
  // 页眉 vitals 分段（密度治理后 KPI 卡行已并入页眉）：label 在 muted <span>，值在同 wrapper 的 <b>。
  const labelEl = screen.getAllByText(label).find((el) => el.tagName === 'SPAN' && el.parentElement?.querySelector('b'))
  expect(labelEl, `未找到 vitals 标签「${label}」`).toBeTruthy()
  return labelEl!.parentElement!.querySelector('b') as HTMLElement
}

function stubMetrics(body: Record<string, unknown>) {
  server.use(
    http.get(API('/instances/:id/metrics'), () => HttpResponse.json({
      memoryMb: 2048,
      msptMillis: 28,
      threads: 86,
      cpuPercent: 35,
      heapMaxMb: 4096,
      uptimeSeconds: 86400,
      worlds: [],
      motdAvailable: false,
      versionAvailable: false,
      playerNamesAvailable: false,
      pluginsAvailable: false,
      mapAvailable: false,
      ...body,
    })),
    // 探针 server-state 关闭，改由实例实时指标（含直探）提供在线数，隔离被测路径。
    http.get(API('/instances/:id/server-state'), ({ params }) => HttpResponse.json({
      instanceId: Number(params.id),
      connected: false,
      available: false,
      state: null,
      error: '探针未连入',
    })),
  )
}

describe('InstanceConsolePage 采集优先级链三态（447）', () => {
  beforeEach(() => {
    loginMockUser()
  })

  it('探针 + SLP + Query：在线以探针为准显 x/y，TPS 显真实值，来源芯片列出三源', async () => {
    stubMetrics({
      tps: 19.8,
      onlinePlayers: 12,
      probeAvailable: true,
      playersAvailable: true,
      maxPlayers: 20,
      maxPlayersAvailable: true,
      slpAvailable: true,
      queryAvailable: true,
      sourceMask: 7,
    })
    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1' })

    // 概览 KPI 卡行已并入页眉 vitals，「12/20」仅顶栏一处；await 到数据就绪再断言。
    expect(await screen.findAllByText('12/20')).not.toHaveLength(0)
    expect(vitalValue('TPS')).toHaveTextContent('19.8')

    const chip = document.querySelector('[data-metric-sources]') as HTMLElement
    expect(chip).not.toBeNull()
    expect(chip).toHaveAttribute('data-metric-sources', 'probe,slp,query')
    expect(chip).toHaveTextContent('探针')
    expect(chip).toHaveTextContent('SLP 直探')
    expect(chip).toHaveTextContent('Query 直探')
  })

  it.each([
    [-1, -1, '不可用', '不可用'],
    [-1, 0, '不可用', '0ms'],
    [0, -1, '0.0', '不可用'],
  ] as const)('探针在线时独立判断 TPS %s / MSPT %s，保留真实零值', async (tps, msptMillis, tpsLabel, msptLabel) => {
    stubMetrics({ tps, msptMillis, probeAvailable: true, playersAvailable: true, onlinePlayers: 12, maxPlayers: 20, maxPlayersAvailable: true })
    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1' })
    await screen.findAllByText('12/20')
    expect(vitalValue('TPS').textContent).toBe(tpsLabel)
    expect(vitalValue('MSPT').textContent).toBe(msptLabel)
  })

  it('缺测不触发低 TPS 或高 MSPT 告警，保留真实停摆和高延迟告警', () => {
    const alerts = (tps: number, msptMillis: number) => buildWatchItems({
      metrics: { tps, msptMillis, cpuPercent: 13, probeAvailable: true },
      probeConnected: true,
      mcSemantics: true,
      t: i18n.t,
    })
    expect(alerts(-1, -1)).toEqual([])
    expect(alerts(Number.NaN, Number.POSITIVE_INFINITY)).toEqual([])
    expect(alerts(0, -1)).toEqual([i18n.t('serverConsole.watch.tpsLow')])
    expect(alerts(-1, 51)).toEqual([i18n.t('serverConsole.watch.msptHigh')])
  })

  it('仅直探（SLP）：在线回落到 SLP 真实值，TPS 仍「不可用」，来源芯片仅标 SLP', async () => {
    stubMetrics({
      tps: 0,
      onlinePlayers: 7,
      probeAvailable: false,
      playersAvailable: true,
      maxPlayers: 30,
      maxPlayersAvailable: true,
      slpAvailable: true,
      queryAvailable: false,
      sourceMask: 2,
    })
    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1' })

    expect(await screen.findAllByText('7/30')).not.toHaveLength(0)
    expect(vitalValue('TPS')).toHaveTextContent('不可用')

    const chip = document.querySelector('[data-metric-sources]') as HTMLElement
    expect(chip).toHaveAttribute('data-metric-sources', 'slp')
    expect(chip).toHaveTextContent('SLP 直探')
    expect(chip).not.toHaveTextContent('Query 直探')
  })

  it('三源皆无：TPS/在线均「不可用」，不渲染来源芯片', async () => {
    stubMetrics({
      tps: 0,
      onlinePlayers: 0,
      probeAvailable: false,
      playersAvailable: false,
      maxPlayers: 0,
      maxPlayersAvailable: false,
      slpAvailable: false,
      queryAvailable: false,
      sourceMask: 0,
    })
    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1' })

    expect(await screen.findByText('ServerProbe 未连接')).toBeInTheDocument()
    expect(vitalValue('TPS')).toHaveTextContent('不可用')
    expect(vitalValue('在线')).toHaveTextContent('不可用')
    expect(document.querySelector('[data-metric-sources]')).toBeNull()
  })
})
