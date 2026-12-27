import '@testing-library/jest-dom/vitest'
import { webcrypto } from 'node:crypto'
import { createRequire } from 'node:module'
import { afterAll, afterEach, beforeAll } from 'vitest'
import { cleanup, configure } from '@testing-library/react'
import { server } from '@jianmanager/devmock/server'
import { resetDb } from '@jianmanager/devmock/db'
import { clearInjections } from '@jianmanager/devmock/inject'
import { useAuthStore, flushAuthDynamicImports } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'
import type { TerminalSessionManager } from '@/lib/console/terminal-session-manager'

// jsdom 下 motion/react 的弹簧、MSW 和 React 提交都在真实计时器上运行。
// 默认 1s asyncUtilTimeout 在并发 worker 或冷启动时会把仍在收敛的断言误报为失败。
// 把等待窗口设为 5s，仍由每个用例的显式超时控制更长工作，不会掩盖真正的挂起。
configure({ asyncUtilTimeout: 5000 })

/** 
 * jsdom Blob 缺 `stream()` 的最小 polyfill（CI Node 20 真机踩坑）：
 * msw 的 XHR 拦截器会把 blob 响应体（如审计导出 responseType:'blob'）交给 undici 的
 * `new Response()`；undici `extractBody` 见对象带 `arrayBuffer` 且 toStringTag=Blob 即按
 * blob-like 调 `object.stream()`——jsdom 的 Blob 无此方法，直接抛 Unhandled Rejection
 * 使 vitest 全绿仍以错误退出（本地 Node 24 的 undici 路径不受影响，故仅 CI 复现）。
 */
/** 
 * jsdom Crypto 缺 `subtle` 的最小 polyfill：发布页上传前用
 * `crypto.subtle.digest('SHA-256', …)` 算秒传预查 hash，jsdom 的 window.crypto 只有
 * getRandomValues——桥接 Node 内建 WebCrypto 的 subtle（与浏览器同规范实现）。
 */
// Radix Select/Checkbox 在 jsdom 缺的四个 API（全站控件统一后升为全局 polyfill，
// 原散落各测试文件的 beforeAll 局部版本由本处统一承担）。
if (!Element.prototype.scrollIntoView) Element.prototype.scrollIntoView = () => {}
// jsdom 31 已声明 Pointer Capture 方法，但在没有真实指针设备时调用会抛
// `NotFoundError: No active pointer`。用最小的按元素跟踪实现保留 has/release 语义，
// 同时避免 DOM 测试被环境实现细节污染。
const capturedPointers = new WeakMap<Element, Set<number>>()
Element.prototype.hasPointerCapture = function (pointerId: number) {
  return capturedPointers.get(this)?.has(pointerId) ?? false
}
Element.prototype.setPointerCapture = function (pointerId: number) {
  const pointers = capturedPointers.get(this) ?? new Set<number>()
  pointers.add(pointerId)
  capturedPointers.set(this, pointers)
}
Element.prototype.releasePointerCapture = function (pointerId: number) {
  capturedPointers.get(this)?.delete(pointerId)
}

if (globalThis.crypto && !globalThis.crypto.subtle) {
  Object.defineProperty(globalThis.crypto, 'subtle', {
    configurable: true,
    value: webcrypto.subtle,
  })
}

if (typeof Blob !== 'undefined' && typeof Blob.prototype.stream !== 'function') {
  Object.defineProperty(Blob.prototype, 'stream', {
    configurable: true,
    writable: true,
    value(this: Blob) {
      // ReadableStream 类型来自 DOM lib、运行时实现来自 Node 18+ 全局，两侧免依赖；
      // start 用箭头函数捕获方法的 this（Blob），避免 no-this-alias。
      return new ReadableStream<Uint8Array>({
        start: async (controller) => {
          controller.enqueue(new Uint8Array(await this.arrayBuffer()))
          controller.close()
        },
      })
    },
  })
}

/**
 * Vitest 5.1 与 jsdom 31 的内部 Blob 绑定路径暂未对齐。
 * Vitest 的 Node Request 适配器需要同步取得 jsdom Blob 的内部字节，
 * 旧路径找不到实现时会在 multipart 请求构造阶段抛错，文件上传因此还没到 MSW handler 就失败。
 * 通过 jsdom 当前公开的 webidl2js 桥接暴露同一个内部实现符号，仅影响 DOM 测试环境。
 */
if (typeof window !== 'undefined' && typeof window.Blob === 'function') {
  try {
    const appRequire = createRequire(import.meta.url)
    const vitestRequire = createRequire(appRequire.resolve('vitest'))
    const { implForWrapper } = vitestRequire('jsdom/lib/generated/idl/webidl2js-api.js') as {
      implForWrapper: (value: object) => unknown
    }
    const blobImplSymbol = Symbol('jianmanager.jsdomBlobImpl')
    Object.defineProperty(window.Blob.prototype, blobImplSymbol, {
      configurable: true,
      get() {
        return implForWrapper(this)
      },
    })
    const patchObject = (objectConstructor: typeof Object) => {
      const getOwnPropertySymbols = objectConstructor.getOwnPropertySymbols
      objectConstructor.getOwnPropertySymbols = ((value: object) => {
        const symbols = getOwnPropertySymbols(value)
        if (value instanceof window.Blob && !symbols.includes(blobImplSymbol)) return [blobImplSymbol, ...symbols]
        return symbols
      }) as typeof Object.getOwnPropertySymbols
    }
    patchObject(Object)
    if (window.Object !== Object) patchObject(window.Object)
  } catch {
    // 其他测试环境可能没有 Vitest 的 jsdom 依赖，保持原生环境行为。
  }
}

/**
 * jsdom 31 没有给 Blob wrapper 暴露自己的实现符号，Vitest 5.1 的旧回退路径因此得到
 * `undefined` 属性名。测试里的 File 由已知 parts 构造，可以在构造时保存一份兼容字节，
 * 让 multipart 适配器继续工作，同时保留 jsdom File 的标准行为与 instanceof 关系。
 */
if (typeof window !== 'undefined' && typeof window.File === 'function') {
  const NativeFile = window.File
  const bytesFromParts = (parts: readonly BlobPart[]): Uint8Array => {
    const chunks = parts.map((part) => {
      if (typeof part === 'string') return new TextEncoder().encode(part)
      if (part instanceof ArrayBuffer) return new Uint8Array(part)
      if (ArrayBuffer.isView(part)) return new Uint8Array(part.buffer, part.byteOffset, part.byteLength)
      const bytes = (part as Blob & { undefined?: { _bytes?: Uint8Array } }).undefined?._bytes
      return bytes ? new Uint8Array(bytes) : new Uint8Array(part.size)
    })
    const total = chunks.reduce((sum, chunk) => sum + chunk.byteLength, 0)
    const result = new Uint8Array(total)
    let offset = 0
    for (const chunk of chunks) {
      result.set(chunk, offset)
      offset += chunk.byteLength
    }
    return result
  }
  class CompatFile extends NativeFile {
    constructor(parts: BlobPart[], name: string, options?: FilePropertyBag) {
      super(parts, name, options)
      Object.defineProperty(this, 'undefined', {
        configurable: true,
        value: { _bytes: bytesFromParts(parts) },
      })
    }
  }
  Object.defineProperty(window, 'File', { configurable: true, writable: true, value: CompatFile })
  const nativeAppend = window.FormData.prototype.append
  window.FormData.prototype.append = function (name: string, value: string | Blob, filename?: string) {
    if (filename === undefined) nativeAppend.call(this, name, value)
    else nativeAppend.call(this, name, value, filename)
    const stored = this.getAll(name).at(-1)
    const bytes = (value as Blob & { undefined?: { _bytes?: Uint8Array } }).undefined?._bytes
    if (stored instanceof window.Blob && bytes) {
      Object.defineProperty(stored, 'undefined', {
        configurable: true,
        value: { _bytes: new Uint8Array(bytes) },
      })
      const compatSymbol = Object.getOwnPropertySymbols(value).find((symbol) => String(symbol) === 'Symbol(jianmanager.jsdomBlobImpl)')
      if (compatSymbol) {
        Object.defineProperty(stored, compatSymbol, {
          configurable: true,
          value: { _bytes: new Uint8Array(bytes) },
        })
      }
    }
  }
}

/** 
 * jsdom 缺 `Range.getClientRects` / `getBoundingClientRect`，CodeMirror 6 的坐标测量会异步抛
 * 「textRange(...).getClientRects is not a function」，表现为测试文件在收集阶段即失败。
 * 原先 explorer / config-explorer 的三个测试文件各自在文件内打桩；业务视图回迁后，
 * BotsPage / DatabasePage / NodesPage 等渲染树同样含 CodeMirror，故提升到全局统一垫片。
 * 返回零矩形即可——相关断言不依赖布局几何。
 */
if (typeof Range !== 'undefined') {
  const emptyRects = () =>
    ({ length: 0, item: () => null, [Symbol.iterator]: function* () {} }) as unknown as DOMRectList
  const emptyRect = () =>
    ({ x: 0, y: 0, width: 0, height: 0, top: 0, left: 0, right: 0, bottom: 0, toJSON: () => ({}) }) as DOMRect
  Range.prototype.getClientRects = emptyRects
  Range.prototype.getBoundingClientRect = emptyRect
}

/** 
 * jsdom 缺 `ResizeObserver`：Radix 的 Popper 系组件（Tooltip / DropdownMenu 的定位内容）
 * 通过 `@radix-ui/react-use-size` 观测触发器尺寸，缺少该构造器会在 layout effect 里抛
 * `ReferenceError: ResizeObserver is not defined`——测试**仍然全绿**，但 vitest 记为
 * Uncaught Exception 并以非零码退出。这里给一个只满足契约的空实现（不回调）：
 * jsdom 下没有真实布局，尺寸观测对这些断言没有意义。
 */
/**
 * jsdom 缺 `matchMedia`：effects 动效件经 useReducedMotion 读
 * `(prefers-reduced-motion: reduce)`，缺该 API 渲染即抛 TypeError。
 * 垫为「无偏好」（matches 恒 false）——测试默认验证正常动效路径，
 * 降级路径的契约由 packages/ui 内 effects 单测覆盖。
 */
if (typeof window !== 'undefined' && typeof window.matchMedia !== 'function') {
  window.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => false,
  })) as unknown as typeof window.matchMedia
}

/**
 * jsdom 缺 `IntersectionObserver`：motion 库的 useInView 依赖它触发入视口回调，
 * 空 stub（不回调）会让数字滚动/入场动效永远停在初始帧——测试 awaiting 终值将超时。
 * 故垫片在 observe 时**立即异步回调 isIntersecting=true**：jsdom 无真实视口几何，
 * 「立即在视口内」是对断言最诚实的环境语义。
 */
if (typeof globalThis.IntersectionObserver === 'undefined') {
  class IntersectionObserverStub {
    private callback: IntersectionObserverCallback
    constructor(callback: IntersectionObserverCallback) {
      this.callback = callback
    }
    observe(target: Element): void {
      queueMicrotask(() => {
        this.callback(
          [{ isIntersecting: true, target } as unknown as IntersectionObserverEntry],
          this as unknown as IntersectionObserver,
        )
      })
    }
    unobserve(): void {}
    disconnect(): void {}
    takeRecords(): IntersectionObserverEntry[] {
      return []
    }
  }
  globalThis.IntersectionObserver = IntersectionObserverStub as unknown as typeof IntersectionObserver
}

if (typeof globalThis.ResizeObserver === 'undefined') {
  class ResizeObserverStub implements ResizeObserver {
    observe(): void {}
    unobserve(): void {}
    disconnect(): void {}
  }
  globalThis.ResizeObserver = ResizeObserverStub as unknown as typeof ResizeObserver
}

/** 
 * jsdom 组件 / 页面测试的全局 setup（vitest dom project）。
 * onUnhandledRequest:'error' 是有意的覆盖闸：未 mock 的请求即让测试失败，逼域簇补齐 handler。
 * 每例后卸载 DOM + 重置 handler 覆盖 + 假后端 + 注入 + 鉴权态（localStorage / store），保证用例隔离
 * （否则成功登录用例写入的 token 会泄漏到下个用例，使 LoginPage 误判已登录而重定向）。
 */

/** 
 * 终端会话常驻单例管理器，在 beforeAll 里动态 import 缓存到此，缘由有二：
 * ① **动态 import**——晚于各测试文件的 `vi.mock` 注册与全局桩安装，import 拿到的是这些桩生效后的模块；
 *    静态顶层 import 会抢在它们之前把模块绑进缓存。
 * ② **缓存供 afterEach 同步调用**——afterEach 内若 `await import(...)` 会多出一个拆卸 tick，
 *    让在途查询（如 `/nodes`）在鉴权态已清后走到刷新令牌失败路径、抛出未处理 rejection 污染无关用例。
 */
let terminalSessionManager: TerminalSessionManager | null = null

beforeAll(async () => {
  server.listen({ onUnhandledRequest: 'error' })
  ;({ terminalSessionManager } = await import('@/lib/console/terminal-session-manager'))
})
afterEach(async () => {
  cleanup()
  localStorage.clear()
  useAuthStore.getState().logout()
  usePermissionsStore.getState().reset()
  // 每例后统一释放终端会话，防止会话（WS/xterm/计时器）泄漏到下个用例。
  terminalSessionManager?.disposeAll()
  // `logout()` 会发起两个动态 import（权限 store、终端会话管理器），它们**不被同步等待**；
  // 若本处拆除环境时仍在飞，node 报 `EnvironmentTeardownError: Cannot load '.../axios/index.js'
  // ... after the environment was torn down` 的 unhandled rejection —— **全部用例都通过**的
  // 轮次仍以非零码退出（2026-10-12 主干 CI 实测：319 files / 2505 tests 全 passed 却判失败）。
  // 与上面 Blob polyfill 同型：都是「CI 才复现的 unhandled rejection 污染」。
  //
  // `flushAuthDynamicImports` 只等**本模块已经发起**的那些 import（内部登记表），不新增任何
  // 解析/加载；无在途时立即 resolve ⇒ 常规用例的拆卸不增加 tick（本文件 ② 条注释规避的
  // 正是「await 一个新解析」这类污染）。
  await flushAuthDynamicImports()
  // 【为何 MSW 的重置放在 flush 之后】在途的 `loadFromAuthMe()` 会发一个真的
  // `GET /auth/me`；先 resetHandlers() 再 flush，这个请求就会落到「无 handler」分支，
  // 虽被 catch 住不再抛，但会污染 MSW 的 unhandled 计数并拖慢拆卸。
  // 先让它拿到响应（或按现有 handler 失败回落），再清服务端状态。
  server.resetHandlers()
  resetDb()
  clearInjections()
})
afterAll(() => server.close())
