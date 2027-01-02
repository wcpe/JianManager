/// <reference types="vitest/config" />
import { defineConfig, loadEnv } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { execFileSync } from 'node:child_process'
import path from 'path'
import { readFileSync } from 'node:fs'
import { validateJournal } from './src/pages/releaseGuides'

// Build an offline, text-only archive. Raw markdown, media and links are never rendered.
function releaseNotes(version:string){
  const sections:Record<string,string[]>={}
  let current=''
  for(const line of readFileSync(path.resolve(import.meta.dirname,'../../CHANGELOG.md'),'utf8').split(/\r?\n/)){
    const heading=/^##\s+\[?v?(Unreleased|\d+\.\d+\.\d+(?:-[\w.]+)?)/.exec(line)?.[1]
    if(heading){
      current=heading==='Unreleased'?(version.includes('-dev')?version:''):heading
      sections[current]??=[]
    }else if(current && /^[-*] /.test(line)){
      const text=line.slice(2).replace(/!?\[([^\]]*)\]\([^)]*\)/g,'$1')
        .replace(/(https?:\/\/|\/(?:home|Users|tmp|var|etc|opt)\/)[^\s`]+/g,'…')
        .replace(/\b(?:\d{1,3}\.){3}\d{1,3}\b/g,'…').replace(/[*`]/g,'').trim()
      if(text)sections[current]?.push(text)
    }
  }
  const journal=Object.fromEntries(Object.entries(sections).filter(([,items])=>items.length))
  validateJournal(version,journal)
  return journal
}


// 版本与 Go 侧同源：由 Git tag 派生（scripts/release-metadata.mjs --print-version）。
// 不再读 internal/version/version.go —— 那只是构建期注入的占位默认值，读它会让前端
// 永远显示占位号，与 CP 自报版本对不上。
// 优先用构建注入的 APP_VERSION（发布流水线与 make 都传），取不到再问 Git；
// 浅克隆/无 tag 的 CI 门禁作业会走到回退分支，那时版本展示不影响门禁结论。
function resolveAppVersion(): string {
  const injected = process.env.APP_VERSION?.trim()
  if (injected) return injected
  try {
    return execFileSync(
      process.execPath,
      [path.resolve(import.meta.dirname, '../../scripts/release-metadata.mjs'), '--print-version'],
      { encoding: 'utf8' },
    ).trim()
  } catch {
    return '0.0.0-dev'
  }
}
const appVersion = resolveAppVersion()

// https://vite.dev/config/
export default defineConfig(({ mode }) => {
  // **必须从配置函数的 `env` 读，不能读 `process.env`**（NEW-1，2026-10-12 修复）：
  // vite 的 `loadEnv` 把 `.env*` 装进**配置函数收到的 `env` 对象**与 `import.meta.env`，
  // **不写回 `process.env`**；`constants.ts` 的包装也只为 NODE_ENV/BROWSER 开了特例。
  // 此前的 `process.env.VITE_API_TARGET` 因此**永远读不到 `.env.development.local`**
  // 里的覆盖值（实测：本机该文件已设 19000，dev 模式代理仍指向 8080 ⇒ 静默打到错误的 CP）。
  // 仍保留 `process.env` 优先：shell 显式 `VITE_API_TARGET=... pnpm dev` 的行为不变。
  const env = loadEnv(mode, process.cwd(), 'VITE_')
  const apiTarget = process.env.VITE_API_TARGET ?? env.VITE_API_TARGET
  const mockFlag = env.VITE_MOCK ?? (mode === 'mock' ? '1' : '0')
  return {
  // 注入前端版本号，运维控制台侧栏底部展示（来源见上）
  define: {
    __APP_VERSION__: JSON.stringify(appVersion),
    __RELEASE_NOTES__: JSON.stringify(releaseNotes(appVersion)),
    'import.meta.env.VITE_MOCK': JSON.stringify(mockFlag),
  },
  build: {
    // safe-delete 环境下 vite 清空 dist/assets（>50 文件的批量 rmSync）会被拦截报错
    // （SAFE_DELETE_BULK_CONFIRM_REQUIRED，见 .workbuddy 部署日志）。产物全部带内容哈希、
    // index.html 只引用本次构建的文件，残留旧 chunk 无害；彻底清理走脚本 rename 迁移。
    emptyOutDir: false,
    rolldownOptions: {
      output: {
        // 只合并静态依赖。入口和登录后的外壳分别成组，页面、图表、编辑器仍然按需获取。
        codeSplitting: {
          groups: [
            { name: 'editor', test: /(?:@codemirror|codemirror|@lezer)\//, priority: 60, includeDependenciesRecursively: false },
            { name: 'icons', test: /\/node_modules\/lucide-react\//, minShareCount: 2, priority: 55, includeDependenciesRecursively: false },
            { name: 'runtime', test: /\/node_modules\/(?:react|react-dom|scheduler)\//, priority: 55, includeDependenciesRecursively: false },
            { name: 'motion', test: /\/node_modules\/(?:framer-motion|motion|motion-dom|motion-utils)\//, priority: 55, includeDependenciesRecursively: false },
            { name: 'zh', test: /\/src\/i18n\/zh\.json$/, priority: 50 },
            { name: 'en', test: /\/src\/i18n\/en\.json$/, priority: 50 },
            { name: 'bootstrap', test: /\/src\/main\.tsx$/, priority: 40 },
            { name: 'markdown', test: /\/node_modules\/(?:react-markdown|remark-gfm)\//, priority: 37 },
            { name: 'controls', test: /\/packages\/ui\/src\/components\//, minShareCount: 3, priority: 35 },
            { name: 'dashboard', test: /\/src\/pages\/DashboardPage\.tsx$/, priority: 30 },
          ],
        },
      },
    },
  },
  plugins: [react(), tailwindcss()],
  // @jianmanager/ui 经 pnpm workspace 真依赖解析（源码 exports，Vite 直接转译），不再 alias。
  resolve: {
    alias: [{ find: '@', replacement: path.resolve(import.meta.dirname, './src') }],
  },
  optimizeDeps: {
    // 第一方 workspace 包以**源码**形式被消费（exports 直接指向 src、由消费方 Vite 转译），
    // 因此不应参与依赖预构建——预构建会把它们打成单文件，使包内改动失去 HMR。
    //
    // 注：曾短暂怀疑本配置能修「访问某些页面时长时间白屏」，实测**无关**（加了 exclude 后
    // 同样复现，见 e2e/navigation-benchmark 的已知问题）。保留它只因这是第一方源码包的
    // 正确形态，与那次白屏无因果关系，勿据此处注释去推断白屏的成因。
    exclude: ['@jianmanager/ui', '@jianmanager/devmock'],
  },
  server: {
    host: '127.0.0.1',
    port: 5173,
    proxy: {
      '/api': {
        // 默认目标＝仓库自带 CP HTTP 端口（configs/control-plane.yml 的 server.port、
        // docker-compose 的 JIANMANAGER_SERVER_PORT，均为 8080）——按仓库文档起 CP 再 `pnpm dev`
        // 即开箱可用。
        //
        // 本机若跑的是另一个 CP（例如生产实例），**不要**改这里的默认值：把覆盖写进
        // `.env.development.local`（该文件被 .gitignore 忽略、不入库），例如
        // `VITE_API_TARGET=http://127.0.0.1:<端口>`。该覆盖值由上方 `loadEnv` 读取
        // （**不是** `process.env`，见 NEW-1 的说明）。默认值一旦指向某台具体部署，仓库默认
        // 开发流就不可用，且 mock 模式（MSW `onUnhandledFrame: 'bypass'`）会把未被假后端
        // 实现的端点真实打到那台部署上。
        //
        // mock 模式（`pnpm dev:mock` / Playwright e2e）默认指向一个**明确无监听**的回环端口：
        // MSW 只对已实现端点给假响应，未实现的一律 bypass —— 若沿用真实目标，这些请求会
        // 打到「恰好监听该端口的那台部署」上（实测：`/api/v1/logs/federation` 因 devmock 无
        // 假实现被转发到真实 CP 并返回 401/5xx），使 e2e 结果依赖本机进程而不可复现。
        // 指向空端口后未实现端点**确定性失败**（ECONNREFUSED ⇒ 页面走既有的降级/失败态），
        // 缺口应补 devmock 假后端而非依赖出网。仍可经 shell 显式 `VITE_API_TARGET=...` 覆盖。
        target: apiTarget
          ?? (mode === 'mock' ? 'http://127.0.0.1:9' : 'http://127.0.0.1:8080'),
        changeOrigin: true,
      },
    },
  },
  // vitest 双 project：node 跑纯逻辑单测（保留现状），
  // dom 跑 jsdom + testing-library 的组件 / 页面强断言（*.dom.test.tsx）。互不污染。
  test: {
    // 无终端的分片运行也要持续输出进度，便于区分耗时测试与进程未退出。
    reporters: process.stdout.isTTY ? undefined : ['tree'],
    /** 
     * 覆盖率（补齐规则与工具的脱节）。
     *
     * `.claude/rules/testing-and-quality.md` 要求「新增代码覆盖率 ≥60%」，
     * 但此前既没装 @vitest/coverage-v8 也没任何配置——该规则在前端无法执行。
     *
     * 口径：只统计 `src/**` 的实现文件（排除测试、测试工具、类型声明、语言包 JSON）。
     * thresholds 见下方注释——**不在本次设定硬阈值**，理由是需要先有基线数据，
     * 否则一开就是红的、反而会被人绕过。
     */
    coverage: {
      provider: 'v8',
      reporter: ['text-summary', 'html', 'json-summary'],
      reportsDirectory: './coverage',
      include: ['src/**/*.{ts,tsx}'],
      exclude: [
        'src/**/*.test.{ts,tsx}',
        'src/**/*.d.ts',
        'src/test/**',
        'src/i18n/zh.json',
        'src/i18n/en.json',
      ],
    },
    projects: [
      {
        extends: true,
        test: {
          name: 'node',
          environment: 'node',
          include: ['src/**/*.test.{ts,tsx}'],
          exclude: ['src/**/*.dom.test.tsx'],
          sequence: { groupOrder: 0 },
        },
      },
      {
        extends: true,
        test: {
          name: 'dom',
          environment: 'jsdom',
          // pretendToBeVisual 补上 jsdom 默认缺失的 rAF——动效库的
          // 帧循环靠 rAF 驱动，缺它 spring 永不着陆，动效件断言全部超时假死。
          environmentOptions: { jsdom: { pretendToBeVisual: true } },
          include: ['src/**/*.dom.test.tsx'],
          setupFiles: ['./src/test/setup.ts'],
          // 页面级 jsdom 用例会同时驱动真实动画、MSW 请求和虚拟列表。并发 worker
          // 的冷启动下单例用例偶尔超过 10s，但仍在正常收敛。30s 给它留出余量，
          // 真正的未结束用例仍会被 timeout 命令/CI 外层门禁捕获。
          testTimeout: 30_000,
          // DOM 项目里有若干**真实计时**的用例（WS 重连、热缓存 LRU、页签 keep-alive），
          // 单个用例本身就要跑 5 秒以上。开到 4 并发时，在负载较高的机器上会因 CPU 饥饿
          // 让 React 状态更新来不及在 waitFor 默认窗口内落地，表现为「每轮换一批用例失败、
          // 单跑又全过」的抖动（实测 maxWorkers=4 时 0–3 个失败且失败集合每次不同，
          // 降到 2 后 3277 项稳定全过）。这里取 2 换确定性。
          maxWorkers: 2,
          sequence: { groupOrder: 1 },
        },
      },
    ],
  },
  }
})
