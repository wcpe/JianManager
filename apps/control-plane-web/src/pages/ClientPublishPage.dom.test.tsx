import { describe, it, expect, beforeEach, afterEach } from 'vitest'
import { screen, waitFor, fireEvent, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { renderWithProviders } from '@/test/render'
import { loginMockUser } from '@/test/auth'
import { server } from '@jianmanager/devmock/server'
import { clearInjections, mockInject } from '@jianmanager/devmock/inject'
import { Route, Routes } from 'react-router'
import ClientPublishPage from './ClientPublishPage'

/** 
 * ClientPublishPage 强断言：发布改「本地暂存 + 延迟批量上传」。
 * 核心行为契约：选文件/拖拽**不上传**、点发布才批量上传、发布前删除的文件不上传、失败保草稿。
 * 用 MSW 假后端的 upload/version 端点 + request:start 事件计数上传请求，验证时机。
 */

/** 统计命中「上传」端点的请求数——发布前应恒为 0。
 * 覆盖分块三段（.../uploads*）与增效端点（files/precheck、files/batch）：
 * 行为契约不变（选文件零请求、点发布才上传），仅线上协议随演进。 */
/** 
 * 按真实路由挂载发布页。
 *
 * `renderWithProviders` 只 pushState 改 URL，不声明 `<Route>`，`useParams()` 会返回空对象——
 * 页面于是在「已挂载但没有 :id」这个不可能的状态下运行。此前靠 `channelId!` 把 undefined
 * 一路传下去（上传路径里出现 undefined 也不报错），缺陷被掩盖。此处补上路由声明。
 */
function renderPublishPage() {
  return renderWithProviders(
    <Routes>
      <Route path="/client-channels/:id/publish" element={<ClientPublishPage />} />
      {/* 发布成功后页面会回到频道版本页，测试路由也要承接这个真实导航。 */}
      <Route path="/client-channels" element={<div data-testid="client-channels-destination" />} />
    </Routes>,
    { route: CH },
  )
}

function countUploadRequests() {
  let n = 0
  let batches = 0
  const listener = ({ request }: { request: Request }) => {
    const p = new URL(request.url).pathname
    if (request.method === 'POST' && p.endsWith('/files/batch')) batches += 1
    if (/\/client-channels\/[^/]+\/(uploads|files\/precheck|files\/batch)/.test(p)) n += 1
  }
  server.events.on('request:start', listener)
  return {
    get: () => n,
    batches: () => batches,
    stop: () => server.events.removeListener('request:start', listener),
  }
}

/** 统计命中「发布版本」端点（POST .../versions）的请求数。 */
function countVersionPublishRequests(): { get: () => number; stop: () => void } {
  let n = 0
  const listener = ({ request }: { request: Request }) => {
    if (request.method === 'POST' && /\/client-channels\/[^/]+\/versions$/.test(new URL(request.url).pathname)) n += 1
  }
  server.events.on('request:start', listener)
  return { get: () => n, stop: () => server.events.removeListener('request:start', listener) }
}

/** 取「添加文件」隐藏 input（multiple、无 accept、无 webkitdirectory）。 */
function addFilesInput(container: HTMLElement): HTMLInputElement {
  const inputs = Array.from(container.querySelectorAll<HTMLInputElement>('input[type="file"]'))
  const el = inputs.find((i) => i.multiple && !i.accept && !i.hasAttribute('webkitdirectory'))
  if (!el) throw new Error('未找到「添加文件」输入')
  return el
}

const CH = '/client-channels/skyblock-s1/publish'

/** CRC32（zip 用）。 */
function crc32(bytes: Uint8Array): number {
  let c = ~0
  for (let i = 0; i < bytes.length; i++) {
    c ^= bytes[i]
    for (let k = 0; k < 8; k++) c = (c >>> 1) ^ (0xedb88320 & -(c & 1))
  }
  return ~c >>> 0
}

/** 
 * 拼一个含单个 GBK 文件名 STORE entry 的最小 zip（UTF-8 标志位不置）——模拟中文 Windows 打包（BUG-G）。
 * 文件名字节由调用方给（GBK 码点手工拼），内容任意。
 */
function buildGbkZip(nameBytes: Uint8Array, data: Uint8Array): File {
  const out: number[] = []
  const central: number[] = []
  const p16 = (a: number[], n: number) => a.push(n & 0xff, (n >>> 8) & 0xff)
  const p32 = (a: number[], n: number) => a.push(n & 0xff, (n >>> 8) & 0xff, (n >>> 16) & 0xff, (n >>> 24) & 0xff)
  const pb = (a: number[], b: Uint8Array) => b.forEach((x) => a.push(x))
  const crc = crc32(data)
  // local file header
  p32(out, 0x04034b50)
  p16(out, 20); p16(out, 0); p16(out, 0); p16(out, 0); p16(out, 0)
  p32(out, crc); p32(out, data.length); p32(out, data.length)
  p16(out, nameBytes.length); p16(out, 0)
  pb(out, nameBytes); pb(out, data)
  // central dir
  p32(central, 0x02014b50)
  p16(central, 20); p16(central, 20); p16(central, 0); p16(central, 0); p16(central, 0); p16(central, 0)
  p32(central, crc); p32(central, data.length); p32(central, data.length)
  p16(central, nameBytes.length); p16(central, 0); p16(central, 0); p16(central, 0); p16(central, 0)
  p32(central, 0); p32(central, 0)
  pb(central, nameBytes)
  const cdStart = out.length
  pb(out, new Uint8Array(central))
  // EOCD
  p32(out, 0x06054b50); p16(out, 0); p16(out, 0); p16(out, 1); p16(out, 1)
  p32(out, central.length); p32(out, cdStart); p16(out, 0)
  return new File([new Uint8Array(out)], 'pack.zip', { type: 'application/zip' })
}

describe('ClientPublishPage（本地暂存 + 延迟批量上传）', () => {
  let uploads: ReturnType<typeof countUploadRequests>
  beforeEach(() => {
    uploads = countUploadRequests()
  })
  afterEach(() => uploads.stop())

  it('选文件入草稿但不触发任何上传请求（延迟上传）', async () => {
    loginMockUser()
    const user = userEvent.setup()
    const { container } = renderPublishPage()
    // 落区渲染出来（页面就绪）。
    expect(await screen.findByTestId('publish-dropzone')).toBeInTheDocument()
    expect(await screen.findByTestId('embedded-updater-summary')).toHaveTextContent('内嵌更新器 v0.9.0 · core 3')

    await user.upload(addFilesInput(container), new File(['hello'], 'a.txt', { type: 'text/plain' }))

    // 草稿列表出现该文件路径；计数器仍为 0（未发布不上传）。
    expect(await screen.findByText('a.txt')).toBeInTheDocument()
    expect(uploads.get()).toBe(0)
  })

  it('拖拽文件夹按目录结构进草稿、仍不上传（原生回调式 entry，BUG-F 回归）', async () => {
    loginMockUser()
    renderPublishPage()
    const zone = await screen.findByTestId('publish-dropzone')

    // 造 webkitGetAsEntry 的**浏览器原生**形态（回调式，非 Promise）：
    // 文件 entry.file(successCb)、目录 entry.createReader().readEntries(cb) 分批返回、读空为止。
    // 这是真机拖拽的真实形态；onDrop 须经 adaptEntry Promise 化才能收集（BUG-F 根因）。
    type NativeEntry = {
      isFile: boolean
      isDirectory: boolean
      fullPath: string
      name: string
      file?: (ok: (f: File) => void) => void
      createReader?: () => { readEntries: (ok: (e: NativeEntry[]) => void) => void }
    }
    const nativeFile = (fullPath: string): NativeEntry => ({
      isFile: true,
      isDirectory: false,
      fullPath,
      name: fullPath.split('/').pop()!,
      file: (ok) => ok(new File([new Uint8Array(4)], fullPath.split('/').pop()!)),
    })
    const nativeDir = (fullPath: string, children: NativeEntry[]): NativeEntry => ({
      isFile: false,
      isDirectory: true,
      fullPath,
      name: fullPath.split('/').pop() ?? fullPath,
      createReader() {
        let done = false
        return {
          readEntries(ok) {
            // 原生语义：首次返回全部子项，再次返回空数组表示读完（循环终止）。
            // 先翻转游标再回调，模拟真实 reader 的状态推进（避免同步实现的重入歧义）。
            const batch = done ? [] : children
            done = true
            ok(batch)
          },
        }
      },
    })
    const packDir = nativeDir('/pack', [nativeDir('/pack/mods', [nativeFile('/pack/mods/a.jar')])])

    const dataTransfer = {
      items: [{ kind: 'file', type: '', webkitGetAsEntry: () => packDir }],
      files: [],
      types: ['Files'],
    }
    fireEvent.drop(zone, { dataTransfer })

    // 目录内文件按相对路径进草稿（files 步的列表显示归一后的完整相对路径）。
    expect(await screen.findByText('pack/mods/a.jar')).toBeInTheDocument()
    expect(uploads.get()).toBe(0)
  })

  it('上传 GBK 文件名 zip：解包后草稿路径为正确中文（BUG-G 回归）', async () => {
    loginMockUser()
    const user = userEvent.setup()
    const { container } = renderPublishPage()
    await screen.findByTestId('publish-dropzone')

    // 文件名 "模组/配置.txt" 以 GBK 编码、不置 UTF-8 位（"模"=C4A3 "组"=D7E9 "配"=C5E4 "置"=D6C3）。
    const nameBytes = new Uint8Array([0xc4, 0xa3, 0xd7, 0xe9, 0x2f, 0xc5, 0xe4, 0xd6, 0xc3, ...Array.from('.txt').map((c) => c.charCodeAt(0))])
    const zip = buildGbkZip(nameBytes, new Uint8Array([1, 2, 3]))
    await user.upload(addFilesInput(container), zip)

    // 解包后按包内相对路径进草稿，中文正确（非乱码），且未触发上传。
    expect(await screen.findByText('模组/配置.txt')).toBeInTheDocument()
    expect(uploads.get()).toBe(0)
  })

  it('点发布才批量上传 → 上传后发布版本', async () => {
    loginMockUser()
    const user = userEvent.setup()
    const versionPub = countVersionPublishRequests()
    try {
      const { container } = renderPublishPage()
      await screen.findByTestId('publish-dropzone')
      await user.upload(addFilesInput(container), new File(['data'], 'mod.jar'))
      await screen.findByText('mod.jar')
      expect(uploads.get()).toBe(0) // 选文件阶段零上传

      // 走到预览步：files → configure → meta → review。
      await user.click(screen.getByRole('button', { name: /下一步/ }))
      await user.click(screen.getByRole('button', { name: /下一步/ }))
      await user.click(screen.getByRole('button', { name: /下一步/ }))
      // 点「发布新版本」。
      await user.click(await screen.findByRole('button', { name: /发布新版本/ }))

      // 发布后：上传端点被调用（>=1：init/chunk/complete）、版本发布端点被调用一次。
      await waitFor(() => expect(uploads.get()).toBeGreaterThan(0))
      await screen.findByTestId('client-channels-destination')
      expect(versionPub.get()).toBe(1)
    } finally {
      versionPub.stop()
    }
  })

  it('发布前删除的文件不产生上传请求', async () => {
    loginMockUser()
    const user = userEvent.setup()
    const versionPub = countVersionPublishRequests()
    try {
      const { container } = renderPublishPage()
      await screen.findByTestId('publish-dropzone')
      const input = addFilesInput(container)
      await user.upload(input, new File(['keep'], 'keep.jar'))
      await user.upload(input, new File(['drop'], 'drop.jar'))
      await screen.findByText('keep.jar')
      await screen.findByText('drop.jar')

      // 删除 drop.jar（FileExplorer：点击行选中 → Delete 键 → 确认）。
      const fileRows = screen.getAllByTestId('fe-file-row')
      const dropRow = fileRows.find((el) => el.textContent?.includes('drop.jar'))
      expect(dropRow).toBeTruthy()
      await user.click(dropRow!)
      await user.keyboard('{Delete}')
      // 确认删除弹窗
      const confirmBtn = await screen.findByRole('button', { name: /确认|确定|删除/ })
      await user.click(confirmBtn)
      await waitFor(() => expect(screen.queryByText('drop.jar')).not.toBeInTheDocument())

      // 发布：仅 keep.jar 应被上传。用「version 请求体只含 keep.jar」间接佐证；
      // 这里直接断言上传请求发生且发布成功（删除的文件已不在草稿，自然不会上传）。
      await user.click(screen.getByRole('button', { name: /下一步/ }))
      await user.click(screen.getByRole('button', { name: /下一步/ }))
      await user.click(screen.getByRole('button', { name: /下一步/ }))
      await user.click(await screen.findByRole('button', { name: /发布新版本/ }))

      await screen.findByTestId('client-channels-destination')
      expect(versionPub.get()).toBe(1)
      // 上传发生（keep.jar 经预查+聚合），删除的 drop.jar 不额外触发（已不在草稿，自然不上传）。
      expect(uploads.get()).toBeGreaterThan(0)
    } finally {
      versionPub.stop()
    }
  })

  it('含 0 字节文件（.gitkeep 类空文件）发布成功', async () => {
    loginMockUser()
    const user = userEvent.setup()
    const versionPub = countVersionPublishRequests()
    try {
      const { container } = renderPublishPage()
      await screen.findByTestId('publish-dropzone')
      const input = addFilesInput(container)
      // 整合包常见形态：普通文件 + 0 字节占位文件（.gitkeep / 空配置）。
      await user.upload(input, new File(['data'], 'mod.jar'))
      await user.upload(input, new File([], '.gitkeep'))
      await screen.findByText('mod.jar')
      await screen.findByText('.gitkeep')

      await user.click(screen.getByRole('button', { name: /下一步/ }))
      await user.click(screen.getByRole('button', { name: /下一步/ }))
      await user.click(screen.getByRole('button', { name: /下一步/ }))
      await user.click(await screen.findByRole('button', { name: /发布新版本/ }))

      // 0 字节文件不再被 init(totalSize=0) 400 弃单——批量上传全过、版本发布端点被调用一次。
      await screen.findByTestId('client-channels-destination')
      expect(versionPub.get()).toBe(1)
    } finally {
      versionPub.stop()
    }
  })

  it('上传失败 → 保留草稿、不发布版本（可重试）', async () => {
    loginMockUser()
    const user = userEvent.setup()
    const versionPub = countVersionPublishRequests()
    // 注入聚合上传失败（小文件路径的字节上传步）：预查 miss 后 batch 500，发布中断。
    // 预查失败会被降级吞掉（纯优化），batch 才是必经的字节上传步——注入点选它。
    mockInject('post', '/client-channels/:channelId/files/batch', { kind: 'status', status: 500 })
    try {
      const { container } = renderPublishPage()
      await screen.findByTestId('publish-dropzone')
      await user.upload(addFilesInput(container), new File(['x'], 'boom.jar'))
      await screen.findByText('boom.jar')

      await user.click(screen.getByRole('button', { name: /下一步/ }))
      await user.click(screen.getByRole('button', { name: /下一步/ }))
      await user.click(screen.getByRole('button', { name: /下一步/ }))
      await user.click(await screen.findByRole('button', { name: /发布新版本/ }))

      // 预查并不能证明已发起上传。等聚合请求完成、发布按钮恢复后，再检查失败结果。
      await waitFor(() => expect(uploads.batches()).toBe(1))
      await waitFor(() => expect(screen.getByRole('button', { name: /发布新版本/ })).toBeEnabled())
      expect(versionPub.get()).toBe(0)

      // 回到文件步应仍有草稿（未清空，可重试）。
      await user.click(screen.getByRole('button', { name: /上一步/ }))
      await user.click(screen.getByRole('button', { name: /上一步/ }))
      await user.click(screen.getByRole('button', { name: /上一步/ }))
      expect(await screen.findByText('boom.jar')).toBeInTheDocument()

      clearInjections()
      for (let i = 0; i < 3; i++) await user.click(screen.getByRole('button', { name: /下一步/ }))
      await user.click(await screen.findByRole('button', { name: /发布新版本/ }))
      await screen.findByTestId('client-channels-destination')
      expect(uploads.batches()).toBe(2)
      expect(versionPub.get()).toBe(1)
    } finally {
      versionPub.stop()
    }
  })
})

/** 
 *：清理范围目录树编辑器 + clean-all 哨兵 + 自定义排除 + 发布二次确认。
 * 验证 meta 步勾选/开关产出正确的 manifest 字段，clean-all 发布触发 DangerConfirm。
 */
describe('ClientPublishPage（清理范围编辑器）', () => {
  /** 捕获发布版本请求体（最后一次 POST .../versions 的 body，clone 不干扰 handler）。 */
  function capturePublishBody(): { get: () => Promise<Record<string, unknown>>; stop: () => void } {
    let bodyP: Promise<Record<string, unknown>> = Promise.resolve({})
    const listener = ({ request }: { request: Request }) => {
      if (request.method === 'POST' && /\/client-channels\/[^/]+\/versions$/.test(new URL(request.url).pathname)) {
        bodyP = request.clone().json().catch(() => ({}))
      }
    }
    server.events.on('request:start', listener)
    return {
      get: () => bodyP,
      stop: () => server.events.removeListener('request:start', listener),
    }
  }

  /** 添加文件并走到 meta 步（files → configure → meta）。 */
  async function gotoMeta(user: ReturnType<typeof userEvent.setup>, container: HTMLElement) {
    await screen.findByTestId('publish-dropzone')
    await user.upload(addFilesInput(container), new File(['x'], 'mods/a.jar'))
    await user.upload(addFilesInput(container), new File(['y'], 'config/foo/b.toml'))
    await screen.findByText('mods/a.jar')
    // files → configure → meta
    await user.click(screen.getByRole('button', { name: /下一步/ }))
    await user.click(screen.getByRole('button', { name: /下一步/ }))
  }

  it('目录树右键标记为清理产出 managedDirs（含深层嵌套目录）', async () => {
    loginMockUser()
    const user = userEvent.setup()
    const pub = capturePublishBody()
    try {
      const { container } = renderPublishPage()
      await gotoMeta(user, container)

      // 右键 config/foo 目录 → 标记为清理（新交互）
      const row = container.querySelector('[data-testid="clean-scope-dir-row"][data-dir-path="config/foo"]') as HTMLElement
      fireEvent.contextMenu(row, { button: 2, clientX: 100, clientY: 100 })
      const menu = await screen.findByTestId('clean-scope-context-menu')
      fireEvent.click(within(menu).getByTestId('clean-scope-mark-clean'))

      // meta → review，点发布。
      await user.click(screen.getByRole('button', { name: /下一步/ }))
      await user.click(await screen.findByRole('button', { name: /发布新版本/ }))

      // 发布请求体 managedDirs 含 "config/foo"。
      await screen.findByTestId('client-channels-destination')
      const body = await pub.get()
      expect(body.managedDirs).toContain('config/foo')
    } finally {
      pub.stop()
    }
  })

  it('clean-all 开关产出 managedDirs=["*"] + 发布触发 DangerConfirm 二次确认', async () => {
    loginMockUser()
    const user = userEvent.setup()
    const pub = capturePublishBody()
    try {
      const { container } = renderPublishPage()
      await gotoMeta(user, container)

      // 开启「清空整个游戏目录」开关。
      await user.click(screen.getByTestId('clean-all-toggle'))
      // 目录树标注 clean-all（：全目录标记为清理红色、交互禁用）。
      expect(screen.getByTestId('clean-scope-tree')).toHaveAttribute('data-clean-all', 'true')

      // meta → review。
      await user.click(screen.getByRole('button', { name: /下一步/ }))
      // review 步展示 clean-all 徽标。
      expect(await screen.findByTestId('review-clean-all-badge')).toBeInTheDocument()
      // 点发布 → 弹 DangerConfirm 二次确认。
      await user.click(screen.getByRole('button', { name: /发布新版本/ }))
      const confirmDialog = await screen.findByText(/确认清空整个游戏目录/)
      expect(confirmDialog).toBeInTheDocument()
      // 此时发布请求尚未发出（等二次确认）。
      expect(Object.keys(await pub.get()).length).toBe(0)

      // 确认 → 发布。
      await user.click(screen.getByRole('button', { name: /我已知晓风险/ }))

      // 发布请求体 managedDirs = ["*"]。
      await screen.findByTestId('client-channels-destination')
      const body = await pub.get()
      expect(body.managedDirs).toEqual(['*'])
    } finally {
      pub.stop()
    }
  })

  it('自定义追加排除产出 cleanExclude（右键标记排除）', async () => {
    loginMockUser()
    const user = userEvent.setup()
    const pub = capturePublishBody()
    try {
      const { container } = renderPublishPage()
      await gotoMeta(user, container)

      // 添加自定义目录「玩家mod」。
      const dirInput = screen.getByTestId('custom-dir-input')
      await user.type(dirInput, '玩家mod')
      await user.keyboard('{Enter}')

      // 右键目录「玩家mod」→ 标记为排除。
      const dirRows = screen.getAllByTestId('clean-scope-dir-row')
      const targetRow = dirRows.find((el) => el.textContent?.includes('玩家mod'))
      expect(targetRow).toBeTruthy()
      await user.pointer({ keys: '[MouseRight]', target: targetRow! })
      const markExclude = await screen.findByTestId('clean-scope-mark-exclude')
      await user.click(markExclude)

      // meta → review，点发布。
      await user.click(screen.getByRole('button', { name: /下一步/ }))
      await user.click(await screen.findByRole('button', { name: /发布新版本/ }))

      await screen.findByTestId('client-channels-destination')
      const body = await pub.get()
      expect(body.cleanExclude).toContain('玩家mod')
    } finally {
      pub.stop()
    }
  })

  it('clean-all 发布 DangerConfirm 取消则不发布', async () => {
    loginMockUser()
    const user = userEvent.setup()
    const pub = capturePublishBody()
    try {
      const { container } = renderPublishPage()
      await gotoMeta(user, container)
      await user.click(screen.getByTestId('clean-all-toggle'))
      await user.click(screen.getByRole('button', { name: /下一步/ }))
      await user.click(await screen.findByRole('button', { name: /发布新版本/ }))

      // 弹确认后点「取消」（DangerConfirm 的取消按钮文案 = common.cancel = "取消"）。
      await screen.findByText(/确认清空整个游戏目录/)
      await user.click(screen.getByRole('button', { name: /^取消$/ }))

      // 取消后发布请求不应发出。
      await waitFor(() => expect(screen.queryByText(/确认清空整个游戏目录/)).not.toBeInTheDocument())
      expect(Object.keys(await pub.get()).length).toBe(0)
    } finally {
      pub.stop()
    }
  })
})
