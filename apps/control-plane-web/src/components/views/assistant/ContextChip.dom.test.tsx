import { describe, expect, it, vi } from 'vitest'
import { screen } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import { ContextChip } from './ContextChip'

describe('ContextChip 实例摘要', () => {
  it.each([[-1, ''], [0, ' · TPS 0'], [19.55, ' · TPS 19.6']] as const)('TPS 为 %s 时仍保留 CPU 与内存', async (tps, suffix) => {
    loginMockUser()
    server.use(http.get(API('/instances/1/metrics'), () => HttpResponse.json({
      probeAvailable: true, cpuPercent: 32, memoryMb: 2048, tps,
    })))
    renderWithProviders(<ContextChip chipKey="instance-1" label="demo" entity={{ type: 'instance', id: 1 }} onRemove={vi.fn()} />)
    expect((await screen.findByText(/32%/)).textContent).toBe('CPU 32% · 2G' + suffix)
  })
})

it('实例 CPU 缺测时隐藏占位值，内存仍可见', async () => {
  loginMockUser()
  server.use(http.get(API('/instances/1/metrics'), () => HttpResponse.json({
    probeAvailable: true, tps: -1, cpuAvailable: false, cpuPercent: 95, memoryMb: 2048,
  })))
  renderWithProviders(<ContextChip chipKey="instance-1" label="demo" entity={{ type: 'instance', id: 1 }} onRemove={vi.fn()} />)
  expect((await screen.findByText(/2G/)).textContent).toBe('2G')
})
