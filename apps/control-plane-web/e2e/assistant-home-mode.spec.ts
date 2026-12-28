import { test, expect, type Page } from '@playwright/test'
import { login } from './helpers'

/** 
 *§6 AI 助手页千级数据摘要 · 真浏览器验收。
 *
 * 【架构变更说明】AI 助手已从「首页的一种模式」改为独立路由 `/assistant`：
 * 首页 `/` 固定为平台总览面板，不再有 `?home=` 模式分支与记忆机制。
 * 原「用例 A：深链/记忆」整套验收随机制一起删除；本文件只保留仍有价值的部分——
 *
 * - **千级数据摘要有界**是**网络 + DOM 双重**事实：请求参数（pageSize / range / 是否重复下发）
 *   只有真发请求才看得见；「不随 1200 实例膨胀」只有真 DOM 才数得出来。
 *   两者都不能靠「理论上更快/有界」推断——那是断言不了的东西。
 *
 * 本文件的上界与阈值全部来自实测，出处写在各自断言旁，不取整、不臆测。
 */

/** 
 * AI 首页总 DOM 节点数上界。
 *
 * 【这个数字怎么来的】实测值 **716**（`document.querySelectorAll('*').length`，
 * devmock 默认档 large = 1200 实例，Desktop Chrome 1280×720，
 * 右侧摘要区已全部落定：对话 / 可以这样问 / 需要关注 / 近期任务 / 集群水位 / 最近会话 共 6 个 panel）。
 *
 * 上界取 **2000 ≈ 2.8 倍**：
 * - 上限侧要容纳合理增长（多一条会话、多一个告警、文案变长、a11y 属性增补）；
 * - 下限侧必须**排掉「按实例数渲染」**：1200 个实例哪怕每行只 5 个节点也 ≥ 6000，远超 2000。
 *   所以这条上界同时是「不随实例数膨胀」的判据，不是随手填的大数。
 *
 * 它锚定的是**当前 devmock 的 1200 规模**：若默认档调到 small/medium，上界仍成立（更宽松），
 * 但「排掉按实例数渲染」的力度会变弱——届时改档应重测。
 */
const DOM_NODE_UPPER_BOUND = 2000

/** 
 * 摘要请求落定的超时：devmock large 规模首屏要下懒加载 chunk，给足。
 *
 * 从 30s 提到 45s 的依据（实测，非保守猜测）：两个用例串行跑时，
 * 后一个用例的**对照页 /nodes** 在 30s 内等不到 `h1`——同一时刻 vite 还在首屏
 * 预构建 + 千级 mock 数据在浏览器内生成，CPU 被前一个用例的残留查询占着。
 * 单独跑该用例 29.5s 就通过，说明不是产品慢，是并发环境下的就绪等待不够。
 * 这是**就绪等待**、不是被测属性，放宽它不会削弱任何断言。
 */
const READY_TIMEOUT = 45_000

/** 单个对照观察窗时长。 */
const WINDOW_MS = 30_000

/** 
 * 观察窗长度定为 **30s** 的依据。
 *
 * 本仓真实存在的轮询间隔：任务进度 2s（`ACTIVE_TASKS_REFETCH_MS`）、
 * 集群水位 10s（`useMetricOverview`）、实例/通知兜底 30s。
 * 30s 窗内：2s 轮询器 ≈15 次、10s 轮询器 ≈3 次、30s 轮询器 ≈1 次。
 * 因此「≤2 次」足以排掉 2s 与 10s 两类（它们会给 15 / 3 次），
 * 这正是「摘要区不许把既有 hook 的轮询带进来」要守住的东西。
 */
const POLLING_DELTA_UPPER_BOUND = 2

/** 
 * 【为什么要做「对照页」测量，而不是直接要求计数为 0】
 *
 * 实测发现 mock 运行时存在一个**与无关的全站噪声源**：SSE 流（`/instances/events`）
 * 被服务端每 ~5s 关闭一次，客户端按设计自动重连（`api/events.ts`），重连会用
 * `invalidateQueries({queryKey:['instances']})` 失效缓存并伴随一次权限重载，
 * 于是**同一毫秒内**成片端点一起重取（实测 41036ms 一次、46272ms 一次，
 * 波及 nodes / topology / instance-groups / notifications / metrics / tasks 等十余个端点），
 * 首页的私有查询（alerts / conversations / crashed / overview）也会被顺带重取（42255ms、47287ms）。
 *
 * 因此「静置 30s 内某端点计数必须为 0」在该环境下不成立——它会被噪声随机打破，
 * 假红恰恰掩盖真正的结论。可判定的形式是**对照**：
 * 同样时长、同样噪声下，比较「有首页摘要的 /」与「没有首页摘要的 /nodes」，
 * 两者都同幅承受噪声与顶栏轮询，**差值**才等于首页自己多加的轮询。
 */
const CONTROL_PATH = '/nodes'

/** 观察期收集到的请求签名（只在监听器里记录，断言都放在测试体里，避免回调里的失败被吞掉）。 */
interface WatchedRequests {
  /** `/metrics/overview` 的完整 search（含前导 `?`），按发生顺序。 */
  overviewSearches: string[]
  /** `/instances/search` 的查询参数，按发生顺序。 */
  instanceSearches: URLSearchParams[]
  /** 裸数组端点 `GET /instances`（= 一次拉回 1200 条的那个），出现即记录。 */
  bareInstanceListSearches: string[]
  /** 首页私有摘要端点的发生次数（只计数）。 */
  alertEvents: number
  assistantConversations: number
  /** 已知的「一定会轮询」对照端点：存在活跃任务时 2s 一拍。 */
  tasksWithLimit5: number
}

/** 
 * 挂 `/api/v1` 请求监听器。
 *
 * 必须在 `goto` **之前**调用：首页摘要在挂载当刻就发请求，晚挂监听会漏掉首批。
 * 只按 pathname 精确匹配——`/alerts/events/unread-count`、`/metrics/series/batch`
 * 分别是顶栏未读数与趋势图，路径不同，不会污染这里的计数。
 */
function watchRequests(page: Page, seen: WatchedRequests): void {
  page.on('request', (req) => {
    const url = new URL(req.url())
    if (!url.pathname.startsWith('/api/v1/')) return
    switch (url.pathname) {
      case '/api/v1/metrics/overview':
        seen.overviewSearches.push(url.search)
        break
      case '/api/v1/instances/search':
        seen.instanceSearches.push(url.searchParams)
        break
      case '/api/v1/instances':
        seen.bareInstanceListSearches.push(url.search)
        break
      case '/api/v1/alerts/events':
        seen.alertEvents += 1
        break
      case '/api/v1/assistant/conversations':
        seen.assistantConversations += 1
        break
      case '/api/v1/tasks':
        // 首页「近期任务」用的是 limit=5；顶栏用的是 limit=100（`useTasks()` 默认）。
        if (url.searchParams.get('limit') === '5') seen.tasksWithLimit5 += 1
        break
      default:
        break
    }
  })
}

function emptyWatched(): WatchedRequests {
  return {
    overviewSearches: [],
    instanceSearches: [],
    bareInstanceListSearches: [],
    alertEvents: 0,
    assistantConversations: 0,
    tasksWithLimit5: 0,
  }
}

/** 
 * 记录「全库实例总数」，用于证明数据集确实是千级。
 *
 * 来源是页面**自己**发出的 `GET /instances/aggregate` 响应里的 `total`：
 * 该端点由顶栏无条件调用（`ConsoleHeader` 的 `useInstanceAggregate()`），
 * 且 `total` 是全库计数、与任何分页窗口无关。
 *
 * 刻意不用额外的 `fetch` 探针：那会引入「mock 尚未接管 → Failed to fetch」
 * 这类与本用例无关的失败面（连续跑的第二次实测踩到过）。
 */
function recordDatasetTotal(page: Page, sink: { total: number }): void {
  page.on('response', (res) => {
    const url = new URL(res.url())
    if (url.pathname !== '/api/v1/instances/aggregate') return
    if (url.search) return
    void res
      .json()
      .then((body: { total?: number }) => {
        if (typeof body.total === 'number') sink.total = body.total
      })
      .catch(() => {
        // 响应体不可解析时保持 -1；断言会明确失败，而不是静默通过。
      })
  })
}

test.describe('AI 助手页摘要', () => {
  /**
   * 1200 实例规模下 AI 助手页摘要区**有界且不轮询**（Network + DOM 双重实测）。
   *
   * 守的是 spec §6（摘要取数一律有界、不轮询）与 §5.1（右栏各区块最多 5 条）。
   */
  test('千级实例下 AI 助手页摘要区有界：DOM 不随实例数膨胀、摘要请求有界且不轮询', async ({ page }) => {
    // 保留首屏构建与慢速浏览器的预算，观察窗由页面时钟推进。
    test.setTimeout(240_000)

    const seen = emptyWatched()
    // 监听必须在 goto 之前挂上，否则漏掉挂载当刻的首批请求。
    watchRequests(page, seen)
    // 数据集规模从页面自己的聚合响应里读（见 recordDatasetTotal 注释）。
    const dataset = { total: -1 }
    recordDatasetTotal(page, dataset)

    await login(page)
    // 在加载应用前安装时钟。逐个触发到期的定时器，避免一次跳过多次轮询。
    await page.clock.install()
    await page.goto('/assistant')
    const home = page.locator('[data-page="assistant-home"]')
    await expect(home, '应进入 AI 助手独立页 /assistant').toBeVisible({ timeout: READY_TIMEOUT })
    // 「集群水位」只在 /metrics/overview 返回 totals 后才渲染：等它出现，
    // 说明网络侧首批已发完，下面的参数断言与对照测量才有意义。
    await expect(home.getByText('集群水位'), '集群水位区块应在概览返回后渲染').toBeVisible({ timeout: READY_TIMEOUT })

    // ── 前置条件：数据集确实是千级 ──
    // 否则「DOM 不膨胀」会在一份几十条的小数据集上轻松通过，什么也证明不了。
    await expect
      .poll(() => dataset.total, {
        message: '应能观察到 /instances/aggregate 返回的全库实例总数（前置条件取数）',
        timeout: READY_TIMEOUT,
      })
      .toBeGreaterThanOrEqual(1000)
    const datasetTotal = dataset.total

    // ── Network ①：异常实例摘要走服务端搜索，窗口只有 5 条 ──
    // 首页私有签名是 status=CRASHED & page=1 & pageSize=5；顶栏同端点用的是
    // status=CRASHED & pageSize=8（无 page 参数），签名不同，计数不会被顶栏混淆。
    const homeCrashSearch = (p: URLSearchParams) =>
      p.get('status') === 'CRASHED' && p.get('page') === '1' && p.get('pageSize') === '5'
    await expect
      .poll(() => seen.instanceSearches.filter(homeCrashSearch).length, {
        message: '首页「需要关注」应经 /instances/search 取 status=CRASHED&page=1&pageSize=5（只取 5 条）',
        timeout: READY_TIMEOUT,
      })
      .toBeGreaterThan(0)

    // ── Network ②：绝不请求裸数组 GET /instances（那是 1200 条全量）──
    expect(
      seen.bareInstanceListSearches,
      'AI 首页不应请求裸数组 GET /instances：一次拉回全部 1200 条正是本页要避免的全量渲染来源',
    ).toEqual([])

    // ── Network ③：集群水位只带 range=24h（只取 totals，不画趋势图）──
    await expect
      .poll(() => seen.overviewSearches.length, {
        message: '首页「集群水位」应请求 /metrics/overview',
        timeout: READY_TIMEOUT,
      })
      .toBeGreaterThan(0)
    expect(
      [...new Set(seen.overviewSearches)],
      '/metrics/overview 只应带 range=24h（不带 resolution 等额外参数）',
    ).toEqual(['?range=24h'])

    // ── DOM：量纲上的有界 ──
    const dom = await page.evaluate(() => ({
      /** 整页节点总数（对实例数最敏感的那个指标）。 */
      totalNodes: document.querySelectorAll('*').length,
      /** AI 首页树内的节点数，把「外壳」与「页面」分开看。 */
      homeNodes: document.querySelectorAll('[data-page="assistant-home"] *').length,
      /** 「需要关注」里的异常实例链接（每条一个 /instances/:id）。 */
      instanceLinks: document.querySelectorAll('[data-page="assistant-home"] a[href^="/instances/"]').length,
      /** 实例行/卡片候选选择器的合计数：超链接、表格行、带实例标记的元素。 */
      instanceRows: document.querySelectorAll(
        '[data-page="assistant-home"] a[href^="/instances/"], [data-page="assistant-home"] tr, [data-page="assistant-home"] [data-instance-id], [data-page="assistant-home"] [data-slot="instance-card"]',
      ).length,
    }))
    expect(
      dom.totalNodes,
      `AI 首页 DOM 节点数应远低于「按 1200 实例渲染」的量级（实测 716，上界 ${DOM_NODE_UPPER_BOUND}）`,
    ).toBeLessThan(DOM_NODE_UPPER_BOUND)
    expect(dom.instanceLinks, '「需要关注」里异常实例条目最多 5 条（请求窗口 pageSize=5）').toBeLessThanOrEqual(5)
    expect(dom.instanceRows, '页面上不应出现 100+ 个实例行/卡片（那就是把千级实例全渲染了）').toBeLessThan(100)

    // ── 观察窗 1（首页）：统计各端点增量 ──
    const homeMark = { ...seen, overviewSearches: [...seen.overviewSearches] }
    await page.clock.runFor(WINDOW_MS)
    const homeDelta = {
      overview: seen.overviewSearches.length - homeMark.overviewSearches.length,
      alerts: seen.alertEvents - homeMark.alertEvents,
      conversations: seen.assistantConversations - homeMark.assistantConversations,
      tasksLimit5: seen.tasksWithLimit5 - homeMark.tasksWithLimit5,
    }

    /* 
      ── 关于「近期任务」为什么不再轮询 ──

      本用例最初把 `/tasks?limit=5` 当**灵敏度对照**：它当时复用 `useTasks`，
      只要存在非终态任务就 2s 重取，30s 窗口内能数到 13～14 次，
      正好证明「这个观察窗确实能看见轮询」，从而让「其余端点安静」有意义。

      但那个轮询本身就是缺陷：首页是常开页，长期任务期间等于每 2s 一次全平台任务查询，
      与本文件另两处摘要（异常实例、集群水位）的取舍理由相悖，也违背 spec §6「摘要不轮询」。
      修复后「近期任务」改为私有 key 直调、不设 interval，这条对照随之失去参照物——
      它变红是**预期内的**，不是回归。

      灵敏度改由下面的「对照窗」承担：`/nodes` 上没有首页摘要，但同样挂着顶栏的
      10s `/metrics/overview` 轮询，断言 `controlDelta >= 1` 即证明观察窗有效。
      也就是说，这里不需要再有一条「必须有轮询」的断言，只需要确保
      **首页自己比对照页多出来的部分 ≈0**。
    */
    expect(
      homeDelta.tasksLimit5,
      `「近期任务」(/tasks?limit=5) 也不得周期重取：它此前复用 useTasks（有在途任务时 2s 一拍），` +
        `修复后应为私有 key 直调。窗口内 ${WINDOW_MS / 1000}s 出现 ~15 次即说明轮询被接回来了`,
    ).toBeLessThanOrEqual(POLLING_DELTA_UPPER_BOUND)

    expect(
      homeDelta.alerts,
      `「需要关注」的告警摘要（/alerts/events?pageSize=5）在 ${WINDOW_MS / 1000}s 内不应周期性重取` +
        `（2s 轮询器会给 ~15 次、10s 给 ~3 次，噪声最多 2 次）`,
    ).toBeLessThanOrEqual(POLLING_DELTA_UPPER_BOUND)
    expect(
      homeDelta.conversations,
      `「最近会话」（/assistant/conversations）在 ${WINDOW_MS / 1000}s 内不应周期性重取` +
        `（2s 轮询器会给 ~15 次、10s 给 ~3 次，噪声最多 2 次）`,
    ).toBeLessThanOrEqual(POLLING_DELTA_UPPER_BOUND)

    /* 
      ── 观察窗 2（对照页 /nodes，同样 30s）──
      /nodes 没有任何首页摘要查询，但同样挂着顶栏（10s 轮询 /metrics/overview）并承受同一套噪声。
      于是「首页窗 − 对照窗」只剩下首页自己多加的那部分轮询：没有轮询时差值 ≈0，
      若首页给 /metrics/overview 也接了 10s 轮询，差值会到 ~3（=30s/10s）。
    */
    const controlStart = seen.overviewSearches.length
    await page.goto(CONTROL_PATH)
    await expect(
      page.getByRole('heading', { level: 1 }),
      `对照页 ${CONTROL_PATH} 应正常渲染（否则对照窗测的不是同一套外壳）`,
    ).toBeVisible({ timeout: READY_TIMEOUT })
    // 以同一页面首次概览请求作为计时起点，避免把首屏请求误算成轮询。
    await expect.poll(() => seen.overviewSearches.length, { timeout: READY_TIMEOUT }).toBeGreaterThan(controlStart)
    const controlMark = seen.overviewSearches.length
    await page.clock.runFor(WINDOW_MS)
    const controlDelta = seen.overviewSearches.length - controlMark

    expect(
      controlDelta,
      `对照页 ${CONTROL_PATH} 在 ${WINDOW_MS / 1000}s 内应观察到顶栏的 /metrics/overview 轮询（≥1 次）；` +
        '若为 0，说明对照窗没测到任何东西，下面的差值比较无效',
    ).toBeGreaterThanOrEqual(1)
    expect(
      homeDelta.overview - controlDelta,
      `首页比对照页多出的 /metrics/overview 请求数应 ≈0（首页自己不得再接一个 10s 轮询；` +
        `差值达到 ~3 就说明首页把轮询接回来了）。实测首页 ${homeDelta.overview} 次 / 对照 ${controlDelta} 次`,
    ).toBeLessThanOrEqual(POLLING_DELTA_UPPER_BOUND)

    // 观测值留痕：失败时这几行直接说明「当时的规模与计数」，省掉复现成本。
    console.log(
      `DOM total=${dom.totalNodes} home=${dom.homeNodes} instanceLinks=${dom.instanceLinks} ` +
        `rows=${dom.instanceRows} datasetTotal=${datasetTotal} | ` +
        `home${WINDOW_MS / 1000}s=${JSON.stringify(homeDelta)} control${WINDOW_MS / 1000}s(overview)=${controlDelta} ` +
        `(controlStart=${controlStart})`,
    )

    // 回到 AI 助手页截图存档（对照页已无意义，截的是被测页面）。
    await page.goto('/assistant')
    await expect(home, 'AI 助手页应可再次进入（截图存档用）').toBeVisible({ timeout: READY_TIMEOUT })
    await page.screenshot({ path: '../.tmp/acceptanceassistant-home-large-1200.png', fullPage: false })
  })
})
