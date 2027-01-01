import { fireEvent, screen } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { describe, expect, it } from 'vitest'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { renderWithProviders } from '@/test/render'
import { loginMockUserAs } from '@/test/auth'
import { ROLE_PLATFORM_ADMIN } from '@/lib/shared/roles'
import { useAuthStore } from '@/stores/auth'
import zh from '@/i18n/zh.json'
import { OperationBoard } from './OperationBoard'

const root = (path: string) => API('/gitops/desk/operations/' + path)
const text = zh.opsBoard
describe('多入口操作单', () => {
  it('成功回执先于列表刷新更新人数，原确认文字不沿用', async () => {
    loginMockUserAs(ROLE_PLATFORM_ADMIN)
    const target = {id:12,name:'test-backend',online:1,fresh:true,state:'RUNNING',role:'target'}
    const plan = { id:4,ownerId:useAuthStore.getState().claimsUserId,kind:'drain',revision:4,digest:'a'.repeat(64),
      members:[target],state:'held',blockers:[],confirmation:target.name }
    let changed = false
    let release:()=>void=()=>{}
    const held = new Promise<void>(resolve=>{release=resolve})
    const updated = {...plan,revision:5,members:[{...target,online:0}]}
    server.use(http.get(root('12'),async()=>{
      if(changed)await held
      return HttpResponse.json({items:[changed?updated:plan]})
    }),http.post(root('4/move'),async({request})=>{
      const body=await request.json()
      expect(body).toMatchObject({revision:4,confirmation:target.name,digest:plan.digest})
      changed=true
      return HttpResponse.json(updated)
    }))
    renderWithProviders(<OperationBoard target={12} publish review/>)
    const move=await screen.findByRole('button',{name:text.move})
    expect(move).toBeDisabled()
    expect(screen.queryByText(text.request)).toBeNull()
    const label=text.confirm+' '+target.name
    fireEvent.change(screen.getByLabelText(label),{target:{value:target.name}})
    fireEvent.click(move)
    try {
      await screen.findByText(text.online+' 0')
      expect(screen.getByLabelText(label)).toHaveValue('')
      expect(screen.queryByText(text.online+' 1')).toBeNull()
    } finally {release()}
  })
})
