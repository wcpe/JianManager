import { fireEvent, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { http, HttpResponse } from 'msw'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { renderWithProviders } from '@/test/render'
import { loginMockUserAs } from '@/test/auth'
import { ROLE_PLATFORM_ADMIN } from '@/lib/shared/roles'
import { flushAuthDynamicImports } from '@/stores/auth'
import type { GitOpsWorkspace } from '@/api/gitOpsWorkspace'
import PrivateAccess from './PrivateAccess'
import { WorkspaceReview } from './gitops/WorkspaceReview'

const profile = { domain: 'panel.example.test', address: '127.0.0.1', port: 8443, sources: ['127.0.0.1/32'], agentSources: ['127.0.0.2/32'], mcp: 'read' }
const active = { ...profile, url: window.location.origin, expires: new Date().toISOString(), leaf: 'public' }
const fill = (name: string | RegExp, value: string) => fireEvent.change(screen.getByLabelText(name), { target: { value } })

describe('Private access and workspace review', () => {
  beforeEach(async () => {
    loginMockUserAs(ROLE_PLATFORM_ADMIN)
    await flushAuthDynamicImports()
    server.use(http.get(API('/private-access/destinations'), () => HttpResponse.json([])),http.get(API('/private-access/tools'), () => HttpResponse.json([])))
  })

  it('creates a read-only candidate, never confirms from bootstrap', async () => {
    const staged = vi.fn()
    let data: object = {ready: true, revision: 0}
    server.use(
      http.get(API('/private-access'), () => HttpResponse.json(data)),
      http.post(API('/private-access/stage'), async ({request}) => {
        staged(await request.json())
        data = {ready: true, revision: 1, pending: active, canConfirm: false, deadline: new Date().toISOString()}
        return HttpResponse.json(data)
      }),
    )
    renderWithProviders(<PrivateAccess />)
    await screen.findByLabelText('内部域名')
    fill('内部域名', profile.domain)
    fill('本机私网地址', profile.address)
    fill(/允许的客户端网段/, profile.sources[0])
    fill(/智能体允许来源/, profile.agentSources[0])
    fireEvent.click(screen.getByRole('button', {name: '建立候选入口'}))
    await screen.findByText('打开候选入口')
    expect(staged).toHaveBeenCalledWith({revision: 0, profile})
    expect(screen.queryByText('确认使用此入口')).toBeNull()
  })

  it('requires exact domain before editing the permitted sources', async () => {
    const edit = vi.fn()
    const data = { ready: true, revision: 5, active }
    server.use(
      http.get(API('/private-access'), () => HttpResponse.json(data)),
      http.get(API('/private-access/tools'), () => HttpResponse.json([])),
      http.post(API('/private-access/sources'), async ({request}) => {
        edit(await request.json())
        data.revision++
        return HttpResponse.json(data)
      }),
    )
    renderWithProviders(<PrivateAccess />)
    fireEvent.click(await screen.findByText('调整允许来源'))
    const save = screen.getByRole('button', {name:'更新允许来源'})
    fill('输入当前域名确认', 'other.example.test')
    expect(save).toBeDisabled()
    fill('输入当前域名确认', profile.domain)
    fireEvent.click(save)
    await waitFor(() => expect(edit).toHaveBeenCalledWith({revision:5, profile:{domain:profile.domain, sources:profile.sources, agentSources:profile.agentSources}}))
    await screen.findByText('未配置模型或外部连接')
    await waitFor(()=>expect(screen.getByLabelText('输入当前域名确认')).toHaveValue(''))
  })

  it('shows a failed review gate without exposing a merge action', async () => {
    const ws = {id:1, branch:'topic', headCommit:'a'.repeat(40)} as GitOpsWorkspace
    const body = {head:ws.headCommit, branch:ws.branch, target:'main', base:'b'.repeat(40), changed:[{path:'config.yml',before:'a',after:'b'}],
      approved:true, changesRequested:true, checks:2, passing:1, ready:false, number:4}
    server.use(http.post(API('/gitops/workspaces/1/review/read'), () => HttpResponse.json(body)))
    renderWithProviders(<WorkspaceReview ws={ws} onClose={vi.fn()} />)
    fireEvent.click(screen.getByRole('button',{name:'核对远端'}))
    await screen.findByText(/需要修改/)
    expect(screen.queryByText('压缩合并到目标分支')).toBeNull()
  })
})
