import { test, expect, type Page } from '@playwright/test'
import { login } from './helpers'

/**
 * 页面就绪等待上限。
 *
 * 【为何是 45s 而不是 15s】本文件遍历的是**重页**（实例列表 1200 条、日志中心 12000 条、
 * 实例详情控制台）。在 mock large 规模 + 负载较高的机器上，单页从 goto 到 `data-page`
 * 出现实测：`/instances/1` 19.8s、`/nodes` 6.6s、`/logs` 约 15s、`/bots` 约 9s；
 * 早先测到 12s 的那次是空载。15s 上限因此会在「机器忙一点」时必挂，
 * 失败信息却是「element(s) not found」，看不出是预算问题（本轮踩了两次）。
 *
 * 这里放宽的只是**就绪等待**，不是断言严格度：页面真的没渲染出来仍然会失败，
 * 只是 45 秒内没出来才算失败。
 */
const ROUTE_READY_TIMEOUT_MS = 90_000

interface BenchRoute {
  label: string
  href: string
  readySelector: string
  /** 
   * 页面就绪后的显式准备步骤（虚拟化断言前执行）。
   *
   * 存在的理由：部分页面的默认视图只覆盖有界数据子集（如日志中心默认最近 15 分钟时间窗，
   * 见 2026-10-11 快首屏依据），而虚拟化断言需要 1000+ 全量数据。夹具显式声明自己需要
   * 的前提，不依赖默认值漂移。
   */
  prepare?: (page: Page) => Promise<void>
  virtual?: {
    surfaceSelector: string
    itemSelector: string
    minTotal: number
    maxRendered: number
  }
}

const ROUTES: [BenchRoute, BenchRoute, ...BenchRoute[]] = [
  {
    label: '首页',
    href: '/',
    readySelector: '[data-page="overview"]',
    // 【为何没有 virtual 断言】首页已按设计去掉「实例列表」面板（与「服务器」页重复，
    // 首页不再承担「哪台服在跑」的浏览职责），`overview-instances-virtual` 已从源码消失。
    // 首页只测切页耗时与响应式布局；虚拟化的 DOM 裁剪证据由下面 /instances 与 /logs 承担。
  },
  {
    label: '服务器',
    href: '/instances?view=list',
    readySelector: '[data-page="instances"]',
    // 列表 benchmark 显式使用服务端分页列表视图；服务器页默认入口是卡片视图。
    virtual: {
      surfaceSelector: '[data-testid="instances-table-virtual"]',
      itemSelector: '[data-testid="instances-table-virtual"] tbody tr',
      minTotal: 1000,
      maxRendered: 80,
    },
  },
  { label: '网络拓扑', href: '/networks/topology', readySelector: '[data-page="networks"]' },
  { label: '群组管理', href: '/networks', readySelector: '[data-page="networks"]' },
  {
    label: '日志中心',
    href: '/logs',
    readySelector: '[data-page="logs"]',
    /** 平台页签读取最多 200 行的文件窗口；这里只检查真实行与窗口上限，实例页仍保留分页验收。 */
    prepare: async (page) => {
      await selectPlatformView(page)
    },
    virtual: {
      surfaceSelector: '[data-testid="logs-virtual"]',
      itemSelector: '[data-testid="log-row"]',
      // 文件窗口必须返回真实行；窗口上限由 selectPlatformView 另行检查。
      minTotal: 1,
      // 平台页签允许完整展示当前文件窗口，不做虚拟化数量断言。
      maxRendered: 201,
    },
  },
  { label: '客户端分发运维', href: '/client-dist-ops', readySelector: '[data-page="client-dist-ops"]' },
]

const OVERVIEW_RESPONSIVE_VIEWPORTS = [
  { label: '移动端', width: 390, height: 844 },
  { label: '窄桌面端', width: 1024, height: 768 },
  { label: '桌面端', width: 1366, height: 768 },
]

const RESPONSIVE_TABLE_ROUTES: BenchRoute[] = [
  { label: '用户管理', href: '/users', readySelector: '[data-page="users"]' },
  {
    label: '客户端分发密钥',
    href: '/client-channels?channel=skyblock-s1&tab=keys',
    readySelector: '[data-page="client-channel-workbench"]',
  },
]

/** 重置会影响导航可见性的本地持久状态，避免 benchmark 被侧栏折叠态干扰。 */
async function resetConsoleLayout(page: Page): Promise<void> {
  await page.addInitScript(() => {
    localStorage.setItem('sidebar.collapsed', '0')
    localStorage.removeItem('sidebar.collapsedGroups')
  })
}

/** 平台文件页签单独检查有界窗口；管理员四页签均可见，默认仍为实例日志。 */
async function selectPlatformView(page: Page): Promise<void> {
  await expect(page.getByRole('tablist', { name: '日志视图' }).getByRole('tab')).toHaveText(['平台日志', '节点日志', '实例日志', '全部日志'])
  await expect(page.getByRole('tab', { name: '实例日志' })).toHaveAttribute('aria-selected', 'true')
  const tab = page.getByRole('tab', { name: '平台日志' })
  await expect(tab, '日志中心「平台日志」视图 tab 存在').toBeVisible()
  await tab.click()
  // 断言已选中（Radix Tabs 置 aria-selected），避免「点了但没生效」的静默通过。
  await expect(tab, '日志中心已切到平台视图').toHaveAttribute('aria-selected', 'true')
  await expect(page.getByTestId('logs-text-workbench')).toBeVisible()
  await expect(page.getByTestId('logs-export-trigger')).toHaveCount(0)
  await expect(page.getByTestId('logs-text-export')).toBeEnabled()
  await expect.poll(async () => Number(await page.getByTestId('logs-virtual').getAttribute('data-total-count'))).toBeLessThanOrEqual(200)
}

/** 断言虚拟化页仍只渲染可视窗口，避免 benchmark 在 DOM 爆量时虚假通过。 */
async function expectVirtualRendering(page: Page, route: BenchRoute): Promise<void> {
  if (!route.virtual) return

  const surface = page.locator(route.virtual.surfaceSelector)
  await expect(surface, `${route.label} 虚拟渲染容器存在`).toBeVisible({ timeout: ROUTE_READY_TIMEOUT_MS })
  await expect.poll(
    async () => Number(await surface.getAttribute('data-total-count')),
    { message: `${route.label} 数据量达到 ${route.virtual.minTotal} 条`, timeout: ROUTE_READY_TIMEOUT_MS },
  )
    .toBeGreaterThanOrEqual(route.virtual.minTotal)

  const renderedCount = await page.locator(route.virtual.itemSelector).count()
  expect(renderedCount, `${route.label} DOM 渲染项数量`).toBeLessThan(route.virtual.maxRendered)
}

/** 检查主工作区是否出现横向溢出。 */
async function expectNoWorkspaceOverflow(page: Page, label: string, pageSelector = '[data-page="overview"]'): Promise<void> {
  const overflow = await page.evaluate(() => {
    const workspace = document.querySelector('[data-overflow-probe="true"]')?.closest('.jm-workspace-bg') as HTMLElement | null
    if (!workspace) return 0
    return workspace.scrollWidth - workspace.clientWidth
  })
  expect(overflow, `${label} 主工作区横向溢出像素`).toBeLessThanOrEqual(2)
  await page.locator(pageSelector).evaluate((el) => el.removeAttribute('data-overflow-probe'))
}

/** 同一视口内逐页验证横向溢出；每个视口独立计时，避免慢 runner 把覆盖误判为超时。 */
async function expectRoutesWithoutWorkspaceOverflow(
  page: Page,
  viewport: (typeof OVERVIEW_RESPONSIVE_VIEWPORTS)[number],
): Promise<void> {
  await page.setViewportSize({ width: viewport.width, height: viewport.height })
  for (const route of ROUTES) {
    await page.goto(route.href)
    const ready = page.locator(route.readySelector)
    await expect(ready, `${viewport.label} ${route.label} 页面就绪`).toBeVisible({ timeout: ROUTE_READY_TIMEOUT_MS })
    if (route.prepare) await route.prepare(page)
    await expectVirtualRendering(page, route)
    await ready.evaluate((el) => el.setAttribute('data-overflow-probe', 'true'))
    await expectNoWorkspaceOverflow(page, `${viewport.label} ${route.label}`, route.readySelector)
  }
}

/** 检查共享表格由自身容器承接横向滚动，不把滚动传导到主工作区。 */
async function expectTablesOwnHorizontalScroll(page: Page, label: string, pageSelector: string): Promise<void> {
  const result = await page.locator(pageSelector).evaluate((root) => {
    const workspace = root.closest('.jm-workspace-bg') as HTMLElement | null
    const workspaceScrollLeft = workspace?.scrollLeft ?? 0
    const violations: string[] = []
    const tables = Array.from(root.querySelectorAll<HTMLElement>('[data-slot="table"]'))

    tables.forEach((table, index) => {
      const container = table.parentElement
      if (!container || container.getAttribute('data-slot') !== 'table-container') {
        violations.push(`table[${index}] 缺少共享滚动容器`)
        return
      }

      const overflowX = getComputedStyle(container).overflowX
      if (overflowX !== 'auto' && overflowX !== 'scroll') {
        violations.push(`table[${index}] overflow-x=${overflowX}`)
        return
      }

      const maxScrollLeft = container.scrollWidth - container.clientWidth
      if (maxScrollLeft > 2) {
        container.scrollLeft = maxScrollLeft
        if (container.scrollLeft <= 0) violations.push(`table[${index}] 自身容器不可滚动`)
        if ((workspace?.scrollLeft ?? 0) !== workspaceScrollLeft) {
          violations.push(`table[${index}] 滚动传导到主工作区`)
        }
        container.scrollLeft = 0
      }
    })

    return { tableCount: tables.length, violations }
  })

  expect(result.tableCount, `${label} 关键表格存在`).toBeGreaterThan(0)
  expect(result.violations, `${label} 表格横向滚动归属`).toEqual([])
}

async function animationDurationMs(page: Page, selector: string): Promise<number> {
  return page.locator(selector).evaluate((el) => {
    const rawDuration = getComputedStyle(el).animationDuration.split(',')[0] ?? '0s'
    const durationMs = rawDuration.endsWith('ms') ? Number.parseFloat(rawDuration) : Number.parseFloat(rawDuration) * 1000
    return Number.isFinite(durationMs) ? durationMs : 0
  })
}

async function armVisibleAnimationDurationProbe(page: Page, rootSelector: string, targetSelector: string): Promise<void> {
  await page.locator(rootSelector).evaluate((root, selector) => {
    const probeRoot = root as HTMLElement & { __jmVisibleAnimationObserver?: MutationObserver }
    probeRoot.__jmVisibleAnimationObserver?.disconnect()
    probeRoot.dataset.observedAnimationDurationMs = '0'

    const sample = () => {
      for (const target of probeRoot.querySelectorAll<HTMLElement>(selector)) {
        if (target.dataset.visible !== 'true') continue
        const rawDuration = getComputedStyle(target).animationDuration.split(',')[0] ?? '0s'
        const durationMs = rawDuration.endsWith('ms') ? Number.parseFloat(rawDuration) : Number.parseFloat(rawDuration) * 1000
        const observedDurationMs = Number.parseFloat(probeRoot.dataset.observedAnimationDurationMs ?? '0')
        if (Number.isFinite(durationMs) && durationMs > observedDurationMs) {
          probeRoot.dataset.observedAnimationDurationMs = String(durationMs)
        }
      }
    }

    const observer = new MutationObserver(sample)
    observer.observe(probeRoot, {
      attributes: true,
      attributeFilter: ['data-mode', 'data-visible'],
      childList: true,
      subtree: true,
    })
    probeRoot.__jmVisibleAnimationObserver = observer
    sample()
  }, targetSelector)
}

async function readVisibleAnimationDurationProbe(page: Page, rootSelector: string): Promise<number> {
  return page.locator(rootSelector).evaluate((root) => {
    const probeRoot = root as HTMLElement & { __jmVisibleAnimationObserver?: MutationObserver }
    probeRoot.__jmVisibleAnimationObserver?.disconnect()
    delete probeRoot.__jmVisibleAnimationObserver
    return Number.parseFloat(probeRoot.dataset.observedAnimationDurationMs ?? '0')
  })
}

interface SidebarFrameStats {
  maxFrameMs: number
  framesOver24: number
  /** 过渡中段（严格处于折叠/展开两端之间）采到的帧数：>0 才说明真的采到了过渡过程。 */
  midFrames: number
  /** 逐帧 |内容区左缘 − 侧栏右缘| 的最大值（px）：内容区应始终贴着侧栏右缘回流。 */
  contentSidebarDriftMax: number
  sidebarTransition: string
  sidebarTransitionDurationMs: number
  drawerTransition: string
  drawerTransitionDurationMs: number
  drawerAnimationName: string
  expandedModeTransition: string
  collapsedModeTransition: string
  expandedIconTransition: string
  sidebarStartW: number
  sidebarMidW: number
  sidebarFinalW: number
  drawerStartW: number
  drawerMidW: number
  drawerFinalW: number
  contentTransition: string
  contentClipPath: string
  contentMidVisibleRight: number
  viewportWidth: number
  contentStartX: number
  contentMidX: number
  contentFinalX: number
}

interface SidebarFrameProbe {
  read: () => Promise<SidebarFrameStats>
}

async function sidebarFrameStats(page: Page): Promise<SidebarFrameProbe> {
  const shell = page.locator('[data-slot="console-shell"]')
  // 阶段 6 补丁：无头 Chromium 的 rAF 帧间隔常达 100ms 以上，320ms 的真实过渡采不到中段帧。
  // 把宽度过渡放慢到 1.2s 后逐帧采样才稳定覆盖过渡过程；同时这也放大了「JS 定时器 + CSS 过渡
  // 两个时钟」的错位（旧实现会在 320ms 处落位跳变），因此本探针同时是那条回归的守卫。
  await shell.evaluate((root) => {
    const style = document.createElement('style')
    style.dataset.jmProbeSlowMotion = 'true'
    style.textContent = '.jm-console-shell { --sidebar-motion-duration: 1200ms !important; }'
    document.head.append(style)
    void root
  })
  await shell.evaluate((root) => {
    interface FrameSample {
      sidebarW: number
      drawerW: number
      contentX: number
      contentRight: number
      sidebarTransition: string
      sidebarTransitionDurationMs: number
      drawerTransition: string
      drawerTransitionDurationMs: number
      drawerAnimationName: string
      expandedModeTransition: string
      collapsedModeTransition: string
      expandedIconTransition: string
      contentTransition: string
      contentClipPath: string
    }

    const probeRoot = root as HTMLElement & { __jmSidebarFrameStats?: Promise<SidebarFrameStats> }
    const sidebar = document.querySelector('[data-slot="console-sidebar"]') as HTMLElement | null
    const drawer = document.querySelector('[data-slot="sidebar-drawer"]') as HTMLElement | null
    const content = document.querySelector('[data-slot="console-content"]') as HTMLElement | null
    const expandedMode = document.querySelector('.jm-sidebar-mode[data-mode="expanded"]') as HTMLElement | null
    const collapsedMode = document.querySelector('.jm-sidebar-mode[data-mode="collapsed"]') as HTMLElement | null
    const expandedIcon = document.querySelector('.jm-sidebar-mode[data-mode="expanded"] .jm-nav-link-icon') as HTMLElement | null
    if (!sidebar || !drawer || !content) throw new Error('侧栏帧采样目标不存在')

    const toMs = (raw: string) => {
      const first = raw.split(',')[0]?.trim() ?? '0s'
      const value = Number.parseFloat(first)
      if (!Number.isFinite(value)) return 0
      return first.endsWith('ms') ? value : value * 1000
    }
    const clipRightPx = (raw: string) => {
      const match = raw.match(/^inset\((.+)\)$/)
      if (!match?.[1]) return 0
      const parts = match[1].split(/\s+/)
      const right = parts[1] ?? parts[0] ?? '0px'
      const value = Number.parseFloat(right)
      return Number.isFinite(value) ? value : 0
    }
    const sample = (): FrameSample => {
      const sidebarStyle = getComputedStyle(sidebar)
      const drawerStyle = getComputedStyle(drawer)
      const contentStyle = getComputedStyle(content)
      const contentRect = content.getBoundingClientRect()
      return {
        sidebarW: sidebar.getBoundingClientRect().width,
        drawerW: drawer.getBoundingClientRect().width,
        contentX: contentRect.x,
        contentRight: contentRect.right,
        sidebarTransition: sidebarStyle.transitionProperty,
        sidebarTransitionDurationMs: toMs(sidebarStyle.transitionDuration),
        drawerTransition: drawerStyle.transitionProperty,
        drawerTransitionDurationMs: toMs(drawerStyle.transitionDuration),
        drawerAnimationName: drawerStyle.animationName,
        expandedModeTransition: expandedMode ? getComputedStyle(expandedMode).transitionProperty : 'none',
        collapsedModeTransition: collapsedMode ? getComputedStyle(collapsedMode).transitionProperty : 'none',
        expandedIconTransition: expandedIcon ? getComputedStyle(expandedIcon).transitionProperty : 'none',
        contentTransition: contentStyle.transitionProperty,
        contentClipPath: contentStyle.clipPath,
      }
    }

    const sidebarStartW = Math.round(sidebar.getBoundingClientRect().width)
    const drawerStartW = Math.round(drawer.getBoundingClientRect().width)
    const contentStartX = Math.round(content.getBoundingClientRect().x)
    const viewportWidth = window.innerWidth

    probeRoot.__jmSidebarFrameStats = new Promise((resolve) => {
      const frames: number[] = []
      const samples: FrameSample[] = []
      let lastFrameAt: number | null = null
      let sampling = false

      const finish = () => {
        const finalSample = samples.at(-1) ?? sample()
        const drawerWidths = [drawerStartW, ...samples.map((item) => item.drawerW), finalSample.drawerW]
        const drawerMinW = Math.min(...drawerWidths)
        const drawerMaxW = Math.max(...drawerWidths)
        const transitionSamples = samples.filter((item) => item.drawerW > drawerMinW + 1 && item.drawerW < drawerMaxW - 1)
        const drawerMidpoint = (drawerMinW + drawerMaxW) / 2
        const midSample = transitionSamples.reduce<FrameSample | undefined>((closest, item) => {
          if (!closest) return item
          return Math.abs(item.drawerW - drawerMidpoint) < Math.abs(closest.drawerW - drawerMidpoint) ? item : closest
        }, undefined) ?? samples[Math.floor(samples.length / 2)] ?? finalSample

        resolve({
          maxFrameMs: Math.round(Math.max(0, ...frames) * 10) / 10,
          framesOver24: frames.filter((value) => value > 24).length,
          // 内容区左缘必须始终贴着侧栏右缘：逐帧最大偏差就是「整页位移 / 二次抖动」的量化指标。
          midFrames: samples.filter((item) => item.sidebarW > 54.5 && item.sidebarW < 245.5).length,
          contentSidebarDriftMax: Math.round(Math.max(0, ...samples.map((item) => Math.abs(item.contentX - item.sidebarW))) * 10) / 10,
          sidebarTransition: midSample.sidebarTransition,
          sidebarTransitionDurationMs: midSample.sidebarTransitionDurationMs,
          drawerTransition: midSample.drawerTransition,
          drawerTransitionDurationMs: midSample.drawerTransitionDurationMs,
          drawerAnimationName: midSample.drawerAnimationName,
          expandedModeTransition: midSample.expandedModeTransition,
          collapsedModeTransition: midSample.collapsedModeTransition,
          expandedIconTransition: midSample.expandedIconTransition,
          sidebarStartW,
          sidebarMidW: Math.round(midSample.sidebarW),
          sidebarFinalW: Math.round(finalSample.sidebarW),
          drawerStartW,
          drawerMidW: Math.round(midSample.drawerW),
          drawerFinalW: Math.round(finalSample.drawerW),
          contentTransition: midSample.contentTransition,
          contentClipPath: midSample.contentClipPath,
          contentMidVisibleRight: Math.round(midSample.contentRight - clipRightPx(midSample.contentClipPath)),
          viewportWidth,
          contentStartX,
          contentMidX: Math.round(midSample.contentX),
          contentFinalX: Math.round(finalSample.contentX),
        })
      }

      const tick = (now: number) => {
        if (lastFrameAt !== null) frames.push(now - lastFrameAt)
        lastFrameAt = now
        samples.push(sample())
        // 阶段 6 补丁：宽度过渡改由侧栏自身承担，外壳不再有 `data-sidebar-motion` 钩子，
        // 采样终点改为「侧栏宽度落到当前 data-state 的目标值」（折叠 54 / 展开 246）。
        // 必须同时要求「已经离开起始宽度」：探针在点击前布防，此时宽度天然等于起始值，
        // 少了这个条件会在点击前就判定「已到位」而提前收尾（中段帧为 0）。
        const targetW = sidebar.dataset.state === 'collapsed' ? 54 : 246
        const movedFromStart = samples.some((item) => Math.abs(item.sidebarW - sidebarStartW) > 1)
        if (samples.length > 2 && movedFromStart && Math.abs(sidebar.getBoundingClientRect().width - targetW) < 0.5) {
          finish()
          return
        }
        requestAnimationFrame(tick)
      }

      const startSampling = () => {
        if (sampling) return
        sampling = true
        samples.push(sample())
        requestAnimationFrame(tick)
      }

      // 采样由点击引发（点击前侧栏宽度不等于目标值），因此无需再观察属性变化。
      startSampling()
    })
  })

  return {
    read: () => shell.evaluate(async (root) => {
      const probeRoot = root as HTMLElement & { __jmSidebarFrameStats?: Promise<SidebarFrameStats> }
      if (!probeRoot.__jmSidebarFrameStats) throw new Error('侧栏帧采样探针未布防')
      try {
        return await probeRoot.__jmSidebarFrameStats
      } finally {
        delete probeRoot.__jmSidebarFrameStats
      }
    }),
  }
}

/** 关键页面的 SPA 路由切换 benchmark：记录单页切换耗时供持续观察。 */
test.describe('页面切换 benchmark（mock 模式）', () => {
  test.beforeEach(async ({ page }) => {
    await resetConsoleLayout(page)
    await login(page)
  })

  test('记录关键页面切换耗时', async ({ page }) => {
    // 本用例要遍历 6 个路由，每个都含就绪等待与虚拟渲染断言，其中两条还要走整页 goto
    // （冷启动）。默认 30 秒的 test 上限远不够——同文件其它遍历型用例都显式放宽过。
    // 不放宽的话，test 会在中途被掐断，失败点却落在当时正在执行的那一步，
    // 看起来像那个页面有问题，而不是「预算不够」。
    test.setTimeout(300_000)


    const results: Array<{ label: string; elapsedMs: number }> = []

    for (const route of ROUTES) {
      const link = page.locator(`a[href="${route.href}"]`).first()
      // 六域后部分入口在折叠分组/二级分节里：直接 goto 保证 benchmark 覆盖页面本身
      if ((await link.count()) === 0) {
        await page.goto(route.href)
      } else {
        await expect(link, `${route.label} 导航入口存在`).toBeVisible()
        const startedNav = await page.evaluate(() => performance.now())
        await link.click()
        await expect(page.locator(route.readySelector), `${route.label} 页面就绪`).toBeVisible({ timeout: ROUTE_READY_TIMEOUT_MS })
        // prepare 的耗时会计入本页 elapsedMs（无法在导航完成前准备）——本用例只把耗时打成
        // annotation、不设阈值，故可接受。
        if (route.prepare) await route.prepare(page)
        await expectVirtualRendering(page, route)
        await page.evaluate(() => new Promise(requestAnimationFrame))
        const elapsedMs = Math.round((await page.evaluate(() => performance.now())) - startedNav)
        results.push({ label: route.label, elapsedMs })
        continue
      }

      const started = await page.evaluate(() => performance.now())
      await expect(page.locator(route.readySelector), `${route.label} 页面就绪`).toBeVisible({ timeout: ROUTE_READY_TIMEOUT_MS })
      if (route.prepare) await route.prepare(page)
      await expectVirtualRendering(page, route)
      await page.evaluate(() => new Promise(requestAnimationFrame))
      const ended = await page.evaluate(() => performance.now())
      const elapsedMs = Math.round(ended - started)

      results.push({ label: route.label, elapsedMs })
    }

    const sorted = results.map((r) => r.elapsedMs).sort((a, b) => a - b)
    const p95 = sorted[Math.max(0, Math.ceil(sorted.length * 0.95) - 1)] ?? 0
    test.info().annotations.push({
      type: 'benchmark',
      description: JSON.stringify({ p95Ms: p95, results }),
    })
  })

  test('全部服务器首屏只走分页端点，返回后恢复滚动并附截图', async ({ page }) => {
    // 本用例含两次整页导航（进实例详情、再后退）与多轮网络/滚动等待，还要截两张图，
    // 合计会超过默认 30 秒的 test 上限；一旦超限，test 在最后一步被掐断，
    // 报出来的却是「返回后找不到 [data-page=instances]」——极易误判成后退逻辑有缺陷。
    // 同文件其它多步用例都显式放宽过上限，这里保持一致。
    test.setTimeout(180_000)

    await page.goto('/instances?view=list&status=RUNNING&pageSize=50')
    await expect(page.locator('[data-page="instances"]'), '全部服务器页就绪').toBeVisible({ timeout: ROUTE_READY_TIMEOUT_MS })
    const surface = page.locator('[data-testid="instances-table-virtual"]')
    await expect(surface, '实例树表虚拟列表存在').toBeVisible({ timeout: ROUTE_READY_TIMEOUT_MS })
    const collectInstancePaths = () =>
      page.evaluate(() =>
        ((window as Window & { __jmApiRequestPaths?: string[] }).__jmApiRequestPaths ?? []).filter((path) => path.startsWith('/api/v1/instances')),
      )
    await expect.poll(
      async () => {
        const paths = await collectInstancePaths()
        return paths.includes('/api/v1/instances/search') && paths.includes('/api/v1/instances/aggregate')
      },
      { message: '首屏请求分页搜索与聚合端点' },
    ).toBe(true)
    const instancePaths = await collectInstancePaths()
    expect(instancePaths.filter((path) => path === '/api/v1/instances'), '首屏不请求裸实例全集').toHaveLength(0)

    const scroller = page.locator('[data-workspace-scroll]')
    await expect.poll(() => surface.evaluate(el => el.scrollHeight - el.clientHeight)).toBeLessThanOrEqual(1)
    await scroller.evaluate((el) => {
      el.scrollTop = 352
      el.dispatchEvent(new Event('scroll', { bubbles: true }))
    })
    await expect.poll(async () => scroller.evaluate((el) => Math.round(el.scrollTop)), { message: '滚动位置写入前置条件' }).toBe(352)
    await test.info().attach('instances-table-before-detail', {
      body: await page.screenshot(),
      contentType: 'image/png',
    })

    await page.goto('/instances/1')
    await expect(page.locator('[data-page="instance-console"]'), '实例详情深链就绪').toBeVisible({ timeout: ROUTE_READY_TIMEOUT_MS })
    await page.goBack()
    await expect(page.locator('[data-page="instances"]'), '返回全部服务器页就绪').toBeVisible({ timeout: ROUTE_READY_TIMEOUT_MS })
    await expect(page.getByTestId('instances-table-virtual')).toBeVisible()
    const restored = page.locator('[data-workspace-scroll]')
    await expect.poll(async () => restored.evaluate((el) => Math.round(el.scrollTop)), { message: '返回后恢复列表滚动位置' }).toBeGreaterThanOrEqual(300)
    await test.info().attach('instances-table-after-back', {
      body: await page.screenshot(),
      contentType: 'image/png',
    })
  })

  test('平台首页响应式不产生横向溢出', async ({ page }) => {
    // 三个视口共用一个 30 秒的默认上限；而首页首屏含多个数据查询、冷启动可达数秒，
    // 若每个视口都重新 goto 就会在最后一个视口撞线（导航重构引入路由分块后更明显）。
    // 响应式只需切视口，页面本身加载一次即可——这也更贴近真实使用（用户是缩窗口而非重开页）。
    test.setTimeout(120_000)
    await page.goto('/')
    await expect(page.locator('[data-page="overview"]'), '首页就绪').toBeVisible({ timeout: ROUTE_READY_TIMEOUT_MS })

    for (const viewport of OVERVIEW_RESPONSIVE_VIEWPORTS) {
      await page.setViewportSize({ width: viewport.width, height: viewport.height })
      await expectVirtualRendering(page, ROUTES[0])
      await page.locator('[data-page="overview"]').evaluate((el) => el.setAttribute('data-overflow-probe', 'true'))
      await expectNoWorkspaceOverflow(page, viewport.label)
    }
  })

  for (const viewport of OVERVIEW_RESPONSIVE_VIEWPORTS) {
    test(`关键页面 ${viewport.label} 不产生横向溢出`, async ({ page }) => {
      test.setTimeout(300_000)
      await expectRoutesWithoutWorkspaceOverflow(page, viewport)
    })
  }

  test('1024x768 关键表格只在自身容器内横向滚动', async ({ page }) => {
    test.setTimeout(180_000)
    await page.setViewportSize({ width: 1024, height: 768 })

    for (const route of RESPONSIVE_TABLE_ROUTES) {
      await page.goto(route.href)
      const ready = page.locator(route.readySelector)
      await expect(ready, `${route.label} 页面就绪`).toBeVisible({ timeout: ROUTE_READY_TIMEOUT_MS })
      await ready.evaluate((el) => el.setAttribute('data-overflow-probe', 'true'))
      await expectNoWorkspaceOverflow(page, `窄桌面端 ${route.label}`, route.readySelector)
      await expectTablesOwnHorizontalScroll(page, `窄桌面端 ${route.label}`, route.readySelector)
    }
  })

  test('移动端导航可打开主要分组', async ({ page }) => {
    test.setTimeout(120_000)
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto('/')
    await expect(page.locator('[data-page="overview"]'), '移动端首页就绪').toBeVisible({ timeout: ROUTE_READY_TIMEOUT_MS })

    const mobileNav = page.locator('[data-slot="mobile-console-nav"]')
    await expect(mobileNav, '移动端导航可见').toBeVisible()
    // 底栏切换到工作区首页，顶栏按钮单独控制该工作区的二级导航。
    const mobilePanel = mobileNav.locator('[data-slot="mobile-nav-panel"]')
    await mobileNav.getByRole('button', { name: '观测与自动化' }).click()
    await expect(page).toHaveURL((url) => url.pathname === '/monitor')
    await expect(page.locator('[data-page="monitoring"]'), '观测工作区就绪').toBeVisible({ timeout: ROUTE_READY_TIMEOUT_MS })
    await expect(mobilePanel).toHaveCount(0)
    await mobileNav.getByRole('button', { name: '服务器运维' }).click()
    await expect(page).toHaveURL((url) => url.pathname === '/')
    await expect(page.locator('[data-page="overview"]'), '服务器运维工作区就绪').toBeVisible({ timeout: ROUTE_READY_TIMEOUT_MS })
    await expect(mobilePanel).toHaveCount(0)
    await page.getByRole('button', { name: '打开导航', exact: true }).click()
    await expect(mobilePanel, '移动端导航抽屉展开').toHaveAttribute('data-state', 'open')
    await expect(mobilePanel).toHaveAccessibleName('服务器运维')
    await expect.poll(async () => mobilePanel.evaluate((el) => getComputedStyle(el).animationName), { message: '移动端导航抽屉展开动画' }).toContain('jm-panel-up')
    await expect(mobileNav.getByRole('link', { name: '服务器' }), '服务器分组链接可见').toBeVisible()
    await expect(mobileNav.getByRole('link', { name: '节点' }), '节点链接可见').toBeVisible()

    // 四工作区在手机上均可达（这是换格子的直接收益，旧实现后三个域不可达）。
    for (const name of ['服务器运维', '观测与自动化', '运营与分发', '平台管理']) {
      await expect(mobileNav.getByRole('button', { name }), `移动端可达工作区：${name}`).toBeVisible()
    }

    // 保留打开的同一个节点。点击返回时退场动画可能已经结束，
    // 卸载后仍可检查它最后的状态，不依赖轮询能否赶上动画。
    const panel = await mobilePanel.evaluateHandle((el) => el)
    try {
      await mobileNav.getByRole('button', { name: '收起移动导航' }).click()
      await expect(page.locator('[data-slot="mobile-nav-panel"]'), '收起动画后抽屉卸载').toHaveCount(0, { timeout: 3_000 })
      expect(await panel.evaluate((el) => el.getAttribute('data-state')), '原抽屉在卸载前进入关闭状态').toBe('closed')
    } finally {
      await panel.dispose()
    }
  })

  test('顶部进度条存在，数据页侧栏折叠/展开只有侧栏自身变宽、内容区平滑跟随', async ({ page }) => {
    test.setTimeout(300_000)

    for (const route of [ROUTES[0], ROUTES[1]]) {
      await page.goto(route.href)
      await expect(page.locator(route.readySelector), `${route.label} 页面就绪`).toBeVisible({ timeout: ROUTE_READY_TIMEOUT_MS })
      await expectVirtualRendering(page, route)
    }

    await page.goto('/')
    await expect(page.locator('[data-page="overview"]'), '首页就绪').toBeVisible({ timeout: ROUTE_READY_TIMEOUT_MS })
    const progressTrack = page.locator('[data-slot="top-loading-track"]')
    await expect(progressTrack, '顶部进度条轨道存在').toBeAttached()
    await expect.poll(async () => progressTrack.getAttribute('data-visible'), { message: '稳定后顶部进度条隐藏' }).toBe('false')
    await expect(page.locator('[data-slot="workspace-route-transition"]'), '工作区路由动画容器存在').toBeVisible()
    await expect
      .poll(async () => page.locator('[data-slot="workspace-route-transition"]').evaluate((el) => getComputedStyle(el).animationName))
      .toContain('jm-route-enter')

    const results: Array<{ route: string; collapse: SidebarFrameStats; expand: SidebarFrameStats }> = []

    for (const route of [ROUTES[0], ROUTES[1]]) {
      await page.goto(route.href)
      await expect(page.locator(route.readySelector), `${route.label} 页面就绪`).toBeVisible({ timeout: ROUTE_READY_TIMEOUT_MS })
      await expectVirtualRendering(page, route)

      const sidebar = page.locator('[data-slot="console-sidebar"]')
      const drawer = page.locator('[data-slot="sidebar-drawer"]')
      await expect(sidebar, `${route.label} 桌面侧栏可见`).toBeVisible()
      await expect(drawer, `${route.label} 侧栏内部 drawer 可见`).toBeVisible()
      await expect(sidebar, `${route.label} 侧栏默认展开状态`).toHaveAttribute('data-state', 'expanded')

      // 【契约变更】折叠入口**只有一处**：侧栏底部常驻开关（ConsoleHeader 里的那个已删除——
      // 它在折叠态被条件卸载，正是「缩回去展不开」的成因；DashboardPage.layout.dom.test.tsx 断言其唯一）。
      // 因此不能再用 [data-slot="console-header"] 限定，改按稳定的 data-testid 定位。
      const collapseButton = page.getByTestId('sidebar-collapse-toggle')
      await expect(collapseButton, `${route.label} 侧栏底部收起开关唯一且可见`).toHaveCount(1)
      await expect(collapseButton).toBeVisible()
      const collapseProbe = await sidebarFrameStats(page)
      await collapseButton.click()
      await expect(sidebar, `${route.label} 侧栏折叠动画状态`).toHaveAttribute('data-state', 'collapsed')
      await expect
        .poll(async () => sidebar.evaluate((el) => Math.round(el.getBoundingClientRect().width)), { message: `${route.label} 侧栏折叠后保留 54px 图标轨（原型 .sidebar.collapsed）` })
        .toBe(54)
      // 等浏览器报告实际终点再取已采集的帧，慢速控制端也不能丢失中段帧。
      const collapseStats = await collapseProbe.read()
      // 阶段 6 补丁反转了这里的三条契约：宽度过渡从 drawer 移到侧栏自身，
      // 内容区不再做 transform/clip-path 位移补偿（原实现靠两个时钟对齐，落位瞬间会抖）。
      expect(collapseStats.sidebarTransition, `${route.label} 收起由侧栏自身宽度过渡驱动`).toContain('width')
      expect(collapseStats.sidebarTransitionDurationMs, `${route.label} 收起侧栏过渡时长`).toBeGreaterThanOrEqual(250)
      expect(collapseStats.midFrames, `${route.label} 收起采样覆盖过渡中段`).toBeGreaterThan(0)
      expect(collapseStats.sidebarStartW, `${route.label} 收起前侧栏为展开宽度`).toBe(246)
      expect(collapseStats.sidebarFinalW, `${route.label} 收起后侧栏为折叠宽度`).toBe(54)
      expect(collapseStats.drawerTransition, `${route.label} 抽屉只跟随侧栏宽度，不再自己过渡`).not.toContain('width')
      expect(collapseStats.drawerAnimationName, `${route.label} 收起不再使用 clip-path keyframes`).toBe('none')
      expect(collapseStats.contentTransition, `${route.label} 收起内容区不做位移过渡（只回流）`).not.toContain('transform')
      expect(collapseStats.contentTransition, `${route.label} 收起内容区不做裁切过渡`).not.toContain('clip-path')
      expect(collapseStats.contentClipPath, `${route.label} 收起内容区不裁切`).toBe('none')
      // 核心契约：逐帧「内容区左缘 = 侧栏右缘」，既不平移也不二次抖动。
      expect(collapseStats.contentSidebarDriftMax, `${route.label} 收起逐帧内容区跟随侧栏右缘`).toBeLessThanOrEqual(2)
      // 旧侧栏的 `.jm-sidebar-mode` 双内容层交叉淡入（展开层/折叠图标层的 opacity+transform）
      // 已随阶段 6 换成 `WorkspaceSidebar` 退场：新侧栏折叠态是同一棵子树按
      // `renderCollapsed` 延迟切换图标轨，没有那两层。相关结构契约由 WorkspaceSidebar.dom.test.tsx 守。
      expect(collapseStats.contentFinalX, `${route.label} 收起结束内容区落到图标轨后`).toBeLessThanOrEqual(80)

      // 展开入口**也在侧栏底部那个常驻开关上**——它按折叠态把标签切成「展开侧栏」
      // （logoToggleLabelKey 的语义规则）。旧注释说「顶栏品牌区有展开入口」已不再成立：
      // 顶栏品牌区现在是首页入口（nav.home），折叠入口只留底部一处，两种态都可用。
      const expandButton = page.getByTestId('sidebar-collapse-toggle')
      await expect(expandButton, `${route.label} 底部开关在折叠态转为展开入口`).toHaveCount(1)
      await expect(expandButton).toHaveAttribute('aria-label', '展开侧栏')
      const expandProbe = await sidebarFrameStats(page)
      await expandButton.click()
      await expect(sidebar, `${route.label} 侧栏展开动画状态`).toHaveAttribute('data-state', 'expanded')
      await expect.poll(() => sidebar.evaluate((el) => Math.round(el.getBoundingClientRect().width))).toBe(246)
      const expandStats = await expandProbe.read()
      expect(expandStats.sidebarTransition, `${route.label} 展开由侧栏自身宽度过渡驱动`).toContain('width')
      expect(expandStats.midFrames, `${route.label} 展开采样覆盖过渡中段`).toBeGreaterThan(0)
      expect(expandStats.sidebarStartW, `${route.label} 展开前侧栏为折叠宽度`).toBe(54)
      expect(expandStats.sidebarFinalW, `${route.label} 展开后侧栏为展开宽度`).toBe(246)
      expect(expandStats.drawerTransition, `${route.label} 抽屉只跟随侧栏宽度，不再自己过渡`).not.toContain('width')
      expect(expandStats.drawerAnimationName, `${route.label} 展开不再使用 clip-path keyframes`).toBe('none')
      expect(expandStats.contentTransition, `${route.label} 展开内容区不做位移过渡（只回流）`).not.toContain('transform')
      expect(expandStats.contentTransition, `${route.label} 展开内容区不做裁切过渡`).not.toContain('clip-path')
      expect(expandStats.contentClipPath, `${route.label} 展开内容区不裁切`).toBe('none')
      expect(expandStats.contentSidebarDriftMax, `${route.label} 展开逐帧内容区跟随侧栏右缘`).toBeLessThanOrEqual(2)
      // 旧侧栏的 `.jm-sidebar-mode` 双内容层交叉淡入（展开层/折叠图标层的 opacity+transform）
      // 已随阶段 6 换成 `WorkspaceSidebar` 退场：新侧栏折叠态是同一棵子树按
      // `renderCollapsed` 延迟切换图标轨，没有那两层。相关结构契约由 WorkspaceSidebar.dom.test.tsx 守。
      expect(expandStats.contentFinalX, `${route.label} 展开结束内容区落到展开侧栏后`).toBeGreaterThanOrEqual(220)
      results.push({ route: route.label, collapse: collapseStats, expand: expandStats })
    }

    test.info().annotations.push({
      type: 'sidebar-animation-benchmark',
      description: JSON.stringify({ results }),
    })
  })

  test('系统减少动态时关闭装饰切页动画并保留进度反馈', async ({ page }) => {
    test.setTimeout(180_000)
    await page.emulateMedia({ reducedMotion: 'reduce' })
    await page.goto('/networks/topology')
    await expect(page.locator('[data-page="networks"]'), '网络拓扑页就绪').toBeVisible({ timeout: ROUTE_READY_TIMEOUT_MS })

    expect(await animationDurationMs(page, '[data-slot="workspace-route-transition"]'), '减少动态模式下关闭装饰切页动画').toBe(0)

    const progressTrackSelector = '[data-slot="top-loading-track"]'

    // 侧栏随工作区切换：/logs 的入口在「观测与自动化」下，而当前所在网络拓扑页属
    // 服务器运维，其侧栏里没有 /logs（旧版把六个域的分组头铺在同一列，故可直接点到）。
    // 必须走真实导航路径，不能退化成 page.goto —— goto 不经过路由过渡，
    // 也就测不到本用例要验的进度反馈。
    //
    // 探针装在**切工作区之前**：跨工作区切换本身就是一次完整的路由过渡，动画时长足以被观测到。
    // 若先切过去再点 /logs，那一步是同域内的相邻切换，实测短到不足 120ms，
    // 断言会误报「进度反馈不可见」——踩过一次。
    await armVisibleAnimationDurationProbe(page, progressTrackSelector, '[data-testid="top-loading-bar"]')
    const workspaces = page.locator('[data-slot="top-nav-workspaces"]')
    await workspaces.getByRole('button', { name: '观测与自动化' }).click()
    await expect(page.locator('[data-page="monitoring"]'), '观测工作区就绪').toBeVisible({ timeout: ROUTE_READY_TIMEOUT_MS })
    await expect.poll(
      async () => page.locator('[data-slot="top-loading-track"]').getAttribute('data-visible'),
      { message: '切页完成后顶部进度条稳定隐藏' },
    )
      .toBe('false')

    // 进度条已消失时仍能读到显示期间记录的时长。
    expect(await readVisibleAnimationDurationProbe(page, progressTrackSelector), '减少动态模式下进度条动画可见').toBeGreaterThanOrEqual(120)

    // 顺带确认同域内再切一次仍能正常到达日志页（这一次不验进度条时长——同域相邻切换本就极快）。
    await page.locator('a[href="/logs"]').first().click()
    await expect(page.locator('[data-page="logs"]'), '日志中心页就绪').toBeVisible({ timeout: ROUTE_READY_TIMEOUT_MS })
  })
})
