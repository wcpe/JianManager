import { describe, it, expect } from 'vitest'
import { Route, Routes } from 'react-router'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { renderWithProviders } from '@/test/render'
import { loginMockUser } from '@/test/auth'
import { mockInject } from '@jianmanager/devmock/inject'
import InstanceFilesPage from './InstanceFilesPage'

/** 深链页必须包一层 Routes，才能读到实例 ID。 */
function renderFilePage(params = '') {
  loginMockUser()
  renderWithProviders(
    <Routes>
      <Route path="/instances/:id/files" element={<InstanceFilesPage />} />
    </Routes>,
    { route: `/instances/1/files${params}` },
  )
}

describe('InstanceFilesPage', () => {
  it.each(['plugins/Sample.v2', 'plugins/.hidden', 'plugins/Sample.v2/'])('带点目录 %s 直接列举目录，不读取文件内容', async (path) => {
    const dir = path.replace(/\/$/, '')
    const reads: string[] = []
    const probes: string[] = []
    server.use(
      http.post(API('/instances/1/files/check-access'), async ({ request }) => {
        const { path: target } = await request.json() as { path: string }
        probes.push(target)
        return HttpResponse.json({ exists: true, isDir: target === dir, readable: true, writable: true })
      }),
      http.get(API('/instances/1/files'), ({ request }) => {
        const target = new URL(request.url).searchParams.get('path')
        return HttpResponse.json(target === dir ? [{ name: 'inside.yml', isDir: false, size: 4 }] : [])
      }),
      http.get(API('/instances/1/files/read'), ({ request }) => {
        reads.push(new URL(request.url).searchParams.get('path') ?? '')
        return HttpResponse.text('test')
      }),
    )
    renderFilePage(`?path=${encodeURIComponent(path)}`)
    expect(await screen.findByText('inside.yml')).toBeInTheDocument()
    expect(reads).toEqual([])
    expect(probes).toEqual(path.endsWith('/') ? [] : [dir])
  })

  it.each([
    ['?path=server.properties', 'server.properties'],
    ['?path=plugins%2FSample.v2&file=LICENSE', 'plugins/Sample.v2/LICENSE'],
    ['?file=plugins%2FSample.v2%2Fconfig.yml', 'plugins/Sample.v2/config.yml'],
  ])('兼容旧文件链接和显式文件参数 %s', async (query, expected) => {
    const reads: string[] = []
    server.use(
      http.get(API('/instances/1/files/read'), ({ request }) => {
        reads.push(new URL(request.url).searchParams.get('path') ?? '')
        return HttpResponse.text('test')
      }),
    )
    renderFilePage(query)
    await waitFor(() => expect(reads).toEqual([expected]))
  })

  it('旧路径类型探测失败时先给出重试，不按扩展名打开文件', async () => {
    const user = userEvent.setup()
    let probes = 0
    server.use(
      http.post(API('/instances/1/files/check-access'), () => {
        if (++probes === 1) return HttpResponse.json({ message: '读取失败' }, { status: 500 })
        return HttpResponse.json({ exists: true, isDir: true, readable: true, writable: false })
      }),
    )
    renderFilePage('?path=plugins%2FSample.v2')
    const retry = await screen.findByRole('button', { name: '重试' })
    expect(screen.queryByTestId('resource-explorer')).toBeNull()
    await user.click(retry)
    expect(await screen.findByTestId('resource-explorer')).toBeInTheDocument()
    expect(probes).toBe(2)
  })

  it('带 path 查询渲染资源管理器与返回链', async () => {
    renderFilePage('?path=plugins')

    expect(await screen.findByTestId('instance-files-page')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /返回控制台|Back to console/i })).toHaveAttribute(
      'href',
      '/instances/1?tab=resource',
    )
    expect(await screen.findByTestId('resource-explorer')).toBeInTheDocument()
  })

  /** 
   * 实例不存在（404 / 已删除）时不能照常渲染整页。
   *
   * 原实现只把标题回退成 `#id` 就继续渲染：用户看到的是一个「看起来正常」的文件浏览器，
   * 点进去每一步都失败。`useInstance` 的 `isError` 必须被消费。
   */
  it('实例不存在时给出错误态，不渲染文件浏览器', async () => {
    mockInject('get', '/instances/:id', { kind: 'status', status: 404 })
    renderFilePage()

    expect(await screen.findByText('服务器不存在或正在加载')).toBeInTheDocument()
    expect(screen.queryByTestId('instance-files-page')).not.toBeInTheDocument()
    expect(screen.queryByTestId('resource-explorer')).not.toBeInTheDocument()
  })
})
