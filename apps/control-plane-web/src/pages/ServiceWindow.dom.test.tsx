import { fireEvent, screen } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { renderWithProviders } from '@/test/render'
import { ROLE_PLATFORM_ADMIN } from '@/lib/shared/roles'
import { loginMockUserAs } from '@/test/auth'
import { ServiceWindow } from './gitops/ServiceWindow'

const current = {
  id: 1, instanceId: 22, gatewayId: 23, revision: 4, state: 'draining', ownerId: 1, reviewerId: 2,
  targetName: 'backend', gateName: 'gateway', online: 0, edgeOnline: 0, fresh: true, blocked: true, denied: 2, joined: 0,
  createdAt: '2027-01-01T00:00:00Z',
}

function show(patch: Partial<typeof current>) {
  server.use(http.get(API('/gitops/desk/windows/target/22'), () => HttpResponse.json({...current,...patch})))
  renderWithProviders(<ServiceWindow target={22} publish open={vi.fn()} />)
}

describe('测试服维护', () => {
  beforeEach(() => loginMockUserAs(ROLE_PLATFORM_ADMIN))
  it.each([{online:1},{edgeOnline:1},{fresh:false},{blocked:false}])('未同时确认关闭和排空时不能停服 %o', async patch => {
    show(patch)
    expect(await screen.findByRole('button',{name:'排空后停服'})).toBeDisabled()
  })
  it('复述两个完整名称才能确认', async () => {
    show({})
    fireEvent.click(await screen.findByRole('button',{name:'排空后停服'}))
    const field=screen.getByRole('textbox')
    const button=screen.getByRole('button',{name:'确认 · 排空后停服'})
    fireEvent.change(field,{target:{value:'backend'}})
    expect(button).toBeDisabled()
    fireEvent.change(field,{target:{value:'backend + gateway'}})
    expect(button).toBeEnabled()
  })
  it('仅重新开放不能结束维护', async () => {
    show({state:'reopened',blocked:false})
    expect(await screen.findByRole('button',{name:'结束维护'})).toBeDisabled()
  })
})
