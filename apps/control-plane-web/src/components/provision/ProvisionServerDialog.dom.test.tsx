import { describe, it, expect, beforeAll } from 'vitest'
import { useState } from 'react'
import { http, HttpResponse } from 'msw'
import { screen, within, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Toaster } from 'sonner'
import { renderWithProviders } from '@/test/render'
import { loginMockUser } from '@/test/auth'
import { API } from '@jianmanager/devmock/api'
import { mockInject } from '@jianmanager/devmock/inject'
import { server } from '@jianmanager/devmock/server'
import { useInstances } from '@/api/instances'
import ProvisionServerDialog from './ProvisionServerDialog'

/** 
 * ProvisionServerDialog 强断言（供给/部署流程，POST /instances/provision/server）。
 * 部署对话框依赖跨域 nodes（GET /nodes）+ groups（GET /groups）+ cores（GET /cores）seed handler，
 * 均已在主 mock 树（node.ts / identity.ts / provision.ts）。统一断言：
 * ① 打开对话框 → 渲染可选节点（Combobox 列出在线节点）+ 版本列表（GET /cores）；
 * ② 填表提交 → POST 成功、实例域 instances 集合联动新增该实例、对话框关闭；
 * ③/④ 切换 SpongeVanilla/SpongeForge → 版本联动、预览与 payload 正确；
 * ⑤ 注入部署端点 500 → 显错误态（toast 失败 + 对话框不关、页面不崩）。
 *
 * FieldLabel 未绑定 htmlFor，按 placeholder/role 定位输入；节点/版本是 Combobox（Radix Popover）。
 */

// Radix（Popover/Select/Dialog）在 jsdom 下依赖以下 API；vitest jsdom 默认缺，按标准配方补齐。
beforeAll(() => {
  if (!Element.prototype.scrollIntoView) Element.prototype.scrollIntoView = () => {}
  if (!Element.prototype.hasPointerCapture) Element.prototype.hasPointerCapture = () => false
  if (!Element.prototype.setPointerCapture) Element.prototype.setPointerCapture = () => {}
  if (!Element.prototype.releasePointerCapture) Element.prototype.releasePointerCapture = () => {}
  if (!('ResizeObserver' in globalThis)) {
    globalThis.ResizeObserver = class {
      observe() {}
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver
  }
})

/**
 * 部署流程测试壳：渲染对话框 + 一个由 useInstances() 驱动的实例名列表 + Toaster。
 * 部署成功后 useProvisionServer 失效 ['instances']，列表重取应出现新实例（集合联动），
 * 且对话框 onClose 后卸载——两者共同构成「部署成功」的强信号。
 *
 * onReopenReady 把「重新打开」入口交给测试：入口由本组件的状态闭包产生（不能在组件里给
 * 模块级变量赋值，react-hooks/globals 会把它判成对全局变量的越界改写）。
 */
function DeployHarness({ onReopenReady }: { onReopenReady?: (reopen: () => void) => void }) {
  const [open, setOpen] = useState(true)
  // 打开计数器：仅用于测试「关闭后重新打开」时给对话框一个新 key，
  // 让它真正重新挂载（否则关闭只是卸载，重新打开无法复现用户的第二次操作）。
  const [session, setSession] = useState(0)
  const { data: instances } = useInstances()
  // 入口在每次渲染时重新生成并交给测试；没有 onReopenReady 的场景（其余用例）不受影响。
  onReopenReady?.(() => {
    setSession((value) => value + 1)
    setOpen(true)
  })
  return (
    <div>
      <ul aria-label="instances-list">
        {(instances ?? []).map((i) => (
          <li key={i.id}>{i.name}</li>
        ))}
      </ul>
      <ProvisionServerDialog key={session} open={open} onClose={() => setOpen(false)} />
      <Toaster />
    </div>
  )
}

/** 通过 Combobox 选项选择一个已知值：点触发器（按当前显示文案）→ 点选项。 */
async function pickCombo(
  user: ReturnType<typeof userEvent.setup>,
  scope: HTMLElement,
  triggerText: string,
  optionText: string,
) {
  await user.click(within(scope).getByText(triggerText))
  const option = await screen.findByRole('button', { name: optionText })
  await user.click(option)
}

/** 选择核心类型：Radix Select 的触发器显示当前核心名，选项弹层按文本定位即可。 */
async function pickCoreType(user: ReturnType<typeof userEvent.setup>, currentText: string, optionText: string) {
  const value = screen.getAllByText(currentText).find((el) => el.getAttribute('data-slot') === 'select-value')
  const trigger = value?.closest('button')
  expect(trigger).toBeTruthy()
  await user.click(trigger as HTMLElement)
  await waitFor(() => {
    expect(screen.getAllByText(optionText).some((el) => !!el.closest('[data-slot="select-item"]'))).toBe(true)
  })
  const option = screen.getAllByText(optionText).find((el) => el.closest('[data-slot="select-item"]'))
  await user.click(option?.closest('[data-slot="select-item"]') as HTMLElement)
}

describe('ProvisionServerDialog（mock 假后端，部署流程）', () => {
  it('① 打开对话框 → 渲染可选节点与版本列表', async () => {
    const user = userEvent.setup()
    loginMockUser()
    renderWithProviders(<DeployHarness />)

    expect(await screen.findByRole('dialog', { name: '一键搭建后端子服' })).toBeInTheDocument()

    // 节点 Combobox：seed 节点 alpha（status=1）可选，beta（status=0 离线）被过滤掉。
    await user.click(screen.getByText('选择节点'))
    expect(await screen.findByRole('button', { name: 'alpha' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'beta' })).not.toBeInTheDocument()
    // 选中 alpha 后触发器回填名称
    await user.click(screen.getByRole('button', { name: 'alpha' }))

    // 版本 Combobox 数据源 GET /cores?type=paper → ['1.21.1','1.21','1.20.6']。
    await user.click(screen.getByText('选择版本'))
    expect(await screen.findByRole('button', { name: '1.21.1' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '1.20.6' })).toBeInTheDocument()
  })

  it('①-1 Esc 关闭一键搭建后端子服对话框', async () => {
    const user = userEvent.setup()
    loginMockUser()
    renderWithProviders(<DeployHarness />)

    expect(await screen.findByRole('dialog', { name: '一键搭建后端子服' })).toBeInTheDocument()
    await user.keyboard('{Escape}')
    await waitFor(() =>
      expect(screen.queryByRole('dialog', { name: '一键搭建后端子服' })).not.toBeInTheDocument(),
    )
  })

  it('填写了无效构建号时不能静默搭建最新构建', async () => {
    const user = userEvent.setup()
    loginMockUser()
    renderWithProviders(<DeployHarness />)
    await user.type(await screen.findByPlaceholderText('lobby'), 'bad-build')
    await pickCombo(user, document.body, '选择节点', 'alpha')
    await pickCombo(user, document.body, '选择版本', '1.21')
    const input = screen.getByPlaceholderText('最新构建')
    for (const invalid of ['-1', '0', 'bad', '1.2', '1e3']) {
      await user.clear(input)
      await user.type(input, invalid)
      expect(screen.getByRole('button', { name: '搭建' })).toBeDisabled()
      expect(input).toHaveAttribute('aria-invalid', 'true')
    }
    await user.clear(input)
    await waitFor(() => expect(screen.getByRole('button', { name: '搭建' })).toBeEnabled())
  })

  it('② 填写并提交 → 实例集合联动新增 + 对话框关闭', async () => {
    const user = userEvent.setup()
    loginMockUser()
    renderWithProviders(<DeployHarness />)

    await screen.findByText('一键搭建后端子服')
    // seed 实例先到位，确认基线
    const list = screen.getByLabelText('instances-list')
    await waitFor(() => expect(within(list).getByText('survival-1')).toBeInTheDocument())

    // 名称（placeholder=lobby）
    await user.type(screen.getByPlaceholderText('lobby'), 'deploy-paper')
    // 节点 + 版本（必填项）
    await pickCombo(user, document.body, '选择节点', 'alpha')
    await pickCombo(user, document.body, '选择版本', '1.21')

    // 提交（按钮文案=搭建）
    await user.click(screen.getByRole('button', { name: '搭建' }))

    // 联动：POST /instances/provision/server 落 instances 集合 → 失效重取 → 列表出现新实例。
    await waitFor(() => expect(within(list).getByText('deploy-paper')).toBeInTheDocument())
    // 对话框关闭（onSuccess→close()→open=false→卸载）。
    await waitFor(() =>
      expect(screen.queryByText('一键搭建后端子服')).not.toBeInTheDocument(),
    )
  })

  it('③ 选择 SpongeVanilla → 版本联动并提交 spongevanilla payload', async () => {
    const user = userEvent.setup()
    loginMockUser()
    let payload: Record<string, unknown> | undefined
    server.use(
      http.post(API('/instances/provision/server'), async ({ request }) => {
        payload = await request.json() as Record<string, unknown>
        return HttpResponse.json({
          id: 901,
          uuid: 'mock-spongevanilla',
          name: payload.name,
          type: 'minecraft_java',
          role: 'backend',
          status: 0,
        }, { status: 201 })
      }),
    )
    renderWithProviders(<DeployHarness />)

    await screen.findByText('一键搭建后端子服')
    await user.type(screen.getByPlaceholderText('lobby'), 'deploy-spongevanilla')
    await pickCombo(user, document.body, '选择节点', 'alpha')
    await pickCoreType(user, 'Paper', 'SpongeVanilla')
    await pickCombo(user, document.body, '选择版本', '1.20.2')
    expect(await screen.findByText(/spongevanilla-1\.20\.2-12-universal\.jar/)).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: '搭建' }))
    await waitFor(() => expect(payload).toMatchObject({
      name: 'deploy-spongevanilla',
      coreType: 'spongevanilla',
      mcVersion: '1.20.2',
    }))
    expect(payload?.['type']).toBeUndefined()
  })

  it('④ 选择 SpongeForge → 版本联动并提交 spongeforge payload', async () => {
    const user = userEvent.setup()
    loginMockUser()
    let payload: Record<string, unknown> | undefined
    server.use(
      http.post(API('/instances/provision/server'), async ({ request }) => {
        payload = await request.json() as Record<string, unknown>
        return HttpResponse.json({
          id: 902,
          uuid: 'mock-spongeforge',
          name: payload.name,
          type: 'minecraft_java',
          role: 'backend',
          status: 0,
        }, { status: 201 })
      }),
    )
    renderWithProviders(<DeployHarness />)

    await screen.findByText('一键搭建后端子服')
    await user.type(screen.getByPlaceholderText('lobby'), 'deploy-spongeforge')
    await pickCombo(user, document.body, '选择节点', 'alpha')
    await pickCoreType(user, 'Paper', 'SpongeForge')
    expect(screen.getByText(/SpongeForge 会先在 Worker 安装 Forge 服务端/)).toBeInTheDocument()
    await pickCombo(user, document.body, '选择版本', '1.20.1')
    expect(await screen.findByText(/spongeforge-1\.20\.1-7-universal\.jar/)).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: '搭建' }))
    await waitFor(() => expect(payload).toMatchObject({
      name: 'deploy-spongeforge',
      coreType: 'spongeforge',
      mcVersion: '1.20.1',
    }))
    expect(payload?.['type']).toBeUndefined()
  })

  it('⑤ 注入部署端点 500 → 不崩溃、对话框不误关、实例集合不新增', async () => {
    const user = userEvent.setup()
    loginMockUser()
    mockInject('post', '/instances/provision/server', { kind: 'status', status: 500 })
    renderWithProviders(<DeployHarness />)

    await screen.findByText('一键搭建后端子服')
    const list = screen.getByLabelText('instances-list')
    await waitFor(() => expect(within(list).getByText('survival-1')).toBeInTheDocument())

    await user.type(screen.getByPlaceholderText('lobby'), 'deploy-fail')
    await pickCombo(user, document.body, '选择节点', 'alpha')
    await pickCombo(user, document.body, '选择版本', '1.21')

    await user.click(screen.getByRole('button', { name: '搭建' }))

    // 错误态契约（不依赖 sonner 渲染）：onError 不调 close()→对话框仍在；提交按钮回到可点（脱离「搭建中…」）。
    await waitFor(() => expect(screen.getByRole('button', { name: '搭建' })).toBeEnabled())
    expect(screen.getByText('一键搭建后端子服')).toBeInTheDocument()
    // 失败时 instances 集合不新增该实例（部署端点 500，未落库）。
    expect(within(list).queryByText('deploy-fail')).not.toBeInTheDocument()
  })

  it('⑥ 探针默认自动安装，可在提交前关闭并如实传给后端', async () => {
    const user = userEvent.setup()
    loginMockUser()
    const payloads: Record<string, unknown>[] = []
    // 由测试壳提供「重新打开」入口（组件内不能写模块级变量，见 DeployHarness 注释）。
    let reopenDialog: () => void = () => {}
    server.use(
      http.post(API('/instances/provision/server'), async ({ request }) => {
        payloads.push(await request.json() as Record<string, unknown>)
        return HttpResponse.json({ instance: { id: 910, name: 'probe-flag' }, taskId: 'task-probe-flag' }, { status: 201 })
      }),
    )
    renderWithProviders(<DeployHarness onReopenReady={(reopen) => { reopenDialog = reopen }} />)

    await screen.findByText('一键搭建后端子服')
    const toggle = screen.getByRole('checkbox', { name: '自动安装并接入 ServerProbe' })
    // 默认勾选：建服默认就接入探针，用户不需要额外操作。
    expect(toggle).toBeChecked()

    await user.type(screen.getByPlaceholderText('lobby'), 'probe-default')
    await pickCombo(user, document.body, '选择节点', 'alpha')
    await pickCombo(user, document.body, '选择版本', '1.21')
    await user.click(screen.getByRole('button', { name: '搭建' }))
    await waitFor(() => expect(payloads).toHaveLength(1))
    expect(payloads[0].installProbe).toBe(true)

    // 提交成功后对话框关闭：重新打开一次再验「显式取消勾选」。
    // 必须传 false（不是省略字段，免得后端把缺省当 true）。
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    reopenDialog()
    await screen.findByRole('dialog')
    const toggleAgain = await screen.findByRole('checkbox', { name: '自动安装并接入 ServerProbe' })
    // 关闭即复位：重新打开时回到默认勾选。
    expect(toggleAgain).toBeChecked()
    await user.click(toggleAgain)
    expect(screen.getByRole('checkbox', { name: '自动安装并接入 ServerProbe' })).not.toBeChecked()
    await user.type(screen.getByPlaceholderText('lobby'), 'probe-off')
    await pickCombo(user, document.body, '选择节点', 'alpha')
    await pickCombo(user, document.body, '选择版本', '1.21')
    await user.click(screen.getByRole('button', { name: '搭建' }))
    await waitFor(() => expect(payloads).toHaveLength(2))
    expect(payloads[1].installProbe).toBe(false)
  })
})
