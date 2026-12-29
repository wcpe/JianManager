import { beforeEach, expect, it } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { db } from '@jianmanager/devmock/db'
import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import { useAddNetworkMembers, useDeleteNetwork, useRemoveNetworkMember, useUpdateNetwork } from './networks'
import { useTopology } from './topology'
import { useInstanceAggregate, useSearchInstances, useInstanceFilterOptions } from './instances'

function NetworkProbe() {
  const network = useTopology().data?.networks.find((n) => n.id === 1)
  const search = useSearchInstances({ networkId: 1 })
  const aggregate = useInstanceAggregate({ networkId: 1 })
  const options = useInstanceFilterOptions({ networkId: 1 }, true)
  const add = useAddNetworkMembers(1)
  const remove = useRemoveNetworkMember(1)
  const rename = useUpdateNetwork(1)
  const del = useDeleteNetwork()
  return (
    <>
      <output aria-label="群组">{network?.name}</output>
      <output aria-label="归属">{network?.memberInstanceIds.includes(1) ? '已加入' : '未加入'}</output>
      <output aria-label="候选">{options.data?.tagOptions.join(',')}</output>
      <output aria-label="计数">{aggregate.data?.total}</output>
      <output aria-label="查询">{search.data?.total}</output>
      <button onClick={() => add.mutate([1])}>加入</button>
      <button onClick={() => remove.mutate(1)}>移除</button>
      <button onClick={() => rename.mutate({ name: '新名称' })}>改名</button>
      <button onClick={() => del.mutate(1)}>删除</button>
    </>
  )
}

beforeEach(() => { loginMockUser() })

it('群组成员增删与更名后，已打开的拓扑和实例筛选同步更新', async () => {
  db<{ id: number; tags: string; role: string }>('instances').update(1, { tags: '["only-new-member"]', role: 'universal' })
  const user = userEvent.setup()
  renderWithProviders(<NetworkProbe />)
  const check = async (name: string, included: boolean, count: number) => {
    await waitFor(() => {
      expect(screen.getByLabelText('群组').textContent).toBe(name)
      expect(screen.getByLabelText('归属').textContent).toBe(included ? '已加入' : '未加入')
      expect(screen.getByLabelText('计数').textContent).toBe(String(count))
      expect(screen.getByLabelText('查询').textContent).toBe(String(count))
      expect(screen.getByLabelText('候选').textContent?.split(',').includes('only-new-member')).toBe(included)
    })
  }
  await check('survival', false, 3)
  await user.click(screen.getByRole('button', { name: '加入' }))
  await check('survival', true, 4)
  await user.click(screen.getByRole('button', { name: '改名' }))
  await check('新名称', true, 4)
  await user.click(screen.getByRole('button', { name: '移除' }))
  await check('新名称', false, 3)
  await user.click(screen.getByRole('button', { name: '删除' }))
  await check('', false, 0)
})
