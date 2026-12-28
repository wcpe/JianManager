import { test, expect, type Page, type Download } from '@playwright/test'
import { text } from 'node:stream/consumers'
import { resolve } from 'node:path'
import { devMockModuleURL, login } from './helpers'

const evidenceRoot = process.env.PANEL_BROWSER_EVIDENCE_DIR ?? resolve(process.cwd(), '../../.tmp/vl-six-fix-31cf5b3d')
const dbModulePath = devMockModuleURL('db/index.ts')
const injectModulePath = devMockModuleURL('inject.ts')

async function downloadRows(download: Download, name: string): Promise<Record<string, unknown>[]> {
  // 只在明确要求留存证据时复制附件。直接从下载流解码，按每条 NDJSON 记录比较。
  if (process.env.PANEL_BROWSER_EVIDENCE_DIR) await download.saveAs(resolve(evidenceRoot, 'panel-' + name + '.ndjson'))
  const rows = await text(await download.createReadStream())
  return rows.split('\n').filter(Boolean).map((line) => JSON.parse(line) as Record<string, unknown>)
}

async function exportFromMenu(page: Page, label: string) {
  // 提示在动画或自动关闭中可能随时卸载。只等待真实导出入口可操作。
  await page.getByTestId('logs-export-trigger').click()
  await page.getByRole('menuitem', { name: label, exact: true }).click()
}
async function downloadFromMenu(page: Page, label: string, name: string) {
  const [download] = await Promise.all([page.waitForEvent('download'), exportFromMenu(page, label)])
  return downloadRows(download, name)
}

/**
 * 日志中心增强 · 单机（Playwright + mock 模式）验收。
 * 覆盖：实时跟随、时间范围、级别过滤、搜索、导出（范围/格式）、分页。
 * （级别配色/时间预设/导出范围/虚拟窗口逻辑由 logs-filters.test.ts 单测覆盖）
 * 本批证据仅落项目根 .tmp/vl-six-fix-31cf5b3d/panel-*。
 *
 * 默认时间范围的断言走**请求参数**而非下拉显示文案：文案受 i18n 与默认值漂移影响，
 * 断言窗口宽度（== 默认预设跨度）＋ 上界≈now 才锁得住「默认最近 1 小时」这一开发版策略。
 * 快首屏仍使用有界窗口；需要更短时间范围可由筛选器主动选择。
 *
 * 观测的是实例页签的 `/api/v1/logs/federation`：实例 API 始终发送
 * `view=node_instance` 和 `source=instance`，查询服务不可用时不回退经典 `/logs`。
 * 平台/节点文件日志通过各自页签读取独立文件窗口，全部日志由融合工作台承载。
 */

/** 默认时间窗跨度：1 小时（与 LogsPage 的 `useState<TimeRangePreset>('1h')` 对齐）。 */
const DEFAULT_WINDOW_MS = 60 * 60 * 1000
/** 
 * 上界与挂钟的容差（NEW-4，2026-10-12 收紧）。
 *
 * 语义是「仅覆盖挂载/网络往返」——实际实现里上界锚点就是 `Date.now()`，偏差应在毫秒级。
 * 原先取 10min（＝窗宽的 2/3，见 `DEFAULT_WINDOW_MS`）过宽：若某天默认窗变成「历史窗口」
 * （例如 `[now-24h, now-15m]`，窗宽仍可能恰好 15min），上界落后 9 分钟也照样通过 ⇒ 漏检。
 * 收紧到 60s：仍远大于挂载往返（实测该 spec 从打开到断言为秒级），但能拦住「上界明显偏离
 * 当前时刻」的形态。窗宽本身由 `DEFAULT_WINDOW_MS` 的精确等值断言单独锁定，不依赖本容差。
 */
const TO_TOLERANCE_MS = 60 * 1000

function watchAPIRequests(page: Page): string[] {
  const seen: string[] = []
  page.on('request', (request) => {
    const url = request.url()
    if (url.includes('/api/v1/')) seen.push(url)
  })
  return seen
}

/** 从已记录的请求里取某路径最后一次下发的查询参数。 */
function lastParams(seen: string[], path: string): URLSearchParams | null {
  const matched = seen.filter((url) => new URL(url).pathname === path)
  const last = matched.at(-1)
  return last ? new URL(last).searchParams : null
}

test('日志中心 实时跟随 + 时间范围 + 级别过滤 + 导出 + 分页', async ({ page }) => {
  const seen = watchAPIRequests(page)
  await login(page)
  await page.goto('/logs')

  await expect(page.getByRole('heading', { name: '日志中心' })).toBeVisible()
  await expect(page.getByRole('tablist', { name: '日志视图' }).getByRole('tab')).toHaveText(['平台日志', '节点日志', '实例日志', '全部日志'])
  await expect(page.getByRole('tab', { name: '实例日志', exact: true })).toHaveAttribute('aria-selected', 'true')
  // 「实时跟随」必须 exact：页头 help 问号的 aria-label 里也含这四个字（真源在 LogsPageView 的 description），
  // 散写会命中两个按钮 → strict mode violation。
  await expect(page.getByRole('button', { name: '实时跟随', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: '导出', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: '错误', exact: true })).toBeVisible()
  await expect(page.getByPlaceholder('搜索日志内容…')).toBeVisible()

  // 时间范围为 Radix Select（combobox）：断言**控件存在** + **下发参数**，
  // 不对默认选项的显示文案做断言（文案随 i18n / 默认值漂移即假红）。
  const rangeSelect = page.getByTestId('logs-range-select')
  await expect(rangeSelect).toBeVisible()

  // 等待联邦端点被请求到：断言 `lastParams` **本身**非空 —— 旧写法 `?.get('from')` 在无匹配
  // 请求时返回 undefined，而 `expect(undefined).not.toBeNull()` 会误通过，随后由空串解析出的
  // NaN 让失败信息失去指向性。
  await expect
    .poll(async () => lastParams(seen, '/api/v1/logs/federation'))
    .not.toBeNull()
  const logsParams = lastParams(seen, '/api/v1/logs/federation')!
  expect(logsParams.get('view')).toBe('node_instance')
  expect(logsParams.get('source')).toBe('instance')
  const fromMs = new Date(logsParams.get('from') ?? '').getTime()
  const toMs = new Date(logsParams.get('to') ?? '').getTime()
  // 窗宽是默认预设的直接函数（不受断言时刻影响）：默认窗改成 24h/全部时间即红。
  expect(toMs - fromMs, '默认时间窗跨度').toBe(DEFAULT_WINDOW_MS)
  // 上界≈now ⇒ 窗口确实是「最近 1 小时」，而非任意一段 1 小时宽的区间。
  expect(Math.abs(toMs - Date.now()), '默认时间窗上界贴近当前时刻').toBeLessThan(TO_TOLERANCE_MS)

  // 手动切到「全部时间」：筛选器可用，且下发的参数里不再带时间上/下界（走参数而非文案）。
  await rangeSelect.click()
  await page.getByRole('option', { name: '全部时间' }).click()
  await expect
    .poll(async () => {
      const params = lastParams(seen, '/api/v1/logs/federation')
      return params ? `${params.get('from') ?? 'null'}|${params.get('to') ?? 'null'}` : ''
    })
    .toBe('null|null')

  await expect(page.getByRole('button', { name: '下一页' })).toBeVisible()

  if (process.env.PANEL_BROWSER_EVIDENCE_DIR) await page.screenshot({ path: resolve(evidenceRoot, 'panel-logs-smoke.png'), fullPage: true })
})

/** 每条有限流程独立建同样的161+2事件夹具，不靠延长全局超时塞进所有交互。 */
async function prepareBrowserLogs(page: Page) {
  const seen = watchAPIRequests(page)
  await login(page)
  await page.goto('/logs')
  await expect(page.getByRole('heading', { name: '日志中心' })).toBeVisible()
  await expect(page.getByRole('tab', { name: '实例日志', exact: true })).toHaveAttribute('aria-selected', 'true')
  const base = Math.floor(Date.now() / 1000) * 1000 - 1000
  const rows = Array.from({ length: 163 }, (_, index) => ({
    id: 10000 + index, event_id: `browser-event-${index}`, canonical_content_hash: `browser-hash-${index}`,
    source: 'instance', level: 'info', instanceId: 1, instanceUuid: 'instance-1', nodeId: 1,
    message: `浏览器六项-${index}`, time: new Date(base - (index < 161 ? index * 1000 : (16 * 60 + index - 161) * 1000)).toISOString(),
    ingest_position: String(9007199254740993n + BigInt(index)), fields: { original: `原始附件-${index}` },
  }))
  await page.evaluate(async ({ path, rows }) => {
    const { db } = await import(path)
    const logs = db('logs')
    for (const row of logs.list()) logs.remove(row.id)
    for (const row of rows) logs.insert(row)
  }, { path: dbModulePath, rows })
  // 默认最近一小时。改为最近 15 分钟，直接刷新夹具的锚点。
  await page.getByTestId('logs-range-select').click()
  await page.getByRole('option', { name: '最近 15 分钟', exact: true }).click()
  await expect(page.getByText('浏览器六项-0', { exact: true })).toBeVisible()
  await expect(page.getByTestId('log-row')).toHaveCount(100)
  return { rows, seen }
}

test('日志导出保留当前页和跨页附件的完整记录', async ({ page }) => {
  const { rows } = await prepareBrowserLogs(page)
  expect(await downloadFromMenu(page, '导出当前页', 'browser-current-page-1')).toEqual(rows.slice(0, 100))
  await page.getByRole('button', { name: '下一页' }).click()
  await expect(page.getByText('浏览器六项-100', { exact: true })).toBeVisible()
  expect(await downloadFromMenu(page, '导出当前页', 'browser-current-page-2')).toEqual(rows.slice(100, 161))
})

test('日志全部匹配导出覆盖完整窗口', async ({ page }) => {
  const { rows } = await prepareBrowserLogs(page)
  expect(await downloadFromMenu(page, '导出全部匹配', 'browser-all-matches')).toEqual(rows.slice(0, 161))
})

test('日志翻页移窗后按新窗口导出全部匹配', async ({ page }) => {
  const { rows } = await prepareBrowserLogs(page)
  await page.getByRole('button', { name: '下一页' }).click()
  await expect(page.getByText('浏览器六项-100', { exact: true })).toBeVisible()
  await page.getByRole('button', { name: '下一页' }).click()
  await expect(page.getByText('浏览器六项-161', { exact: true })).toBeVisible()
  expect(await downloadFromMenu(page, '导出全部匹配', 'browser-shifted-window')).toEqual(rows.slice(161))
})

test('日志 UTC 自选范围不沿用旧视图', async ({ page }) => {
  const { rows, seen } = await prepareBrowserLogs(page)
  await exportFromMenu(page, '导出所选时间段')
  const dialog = page.getByRole('dialog', { name: '选择导出时间段' })
  await expect(dialog).toBeVisible()
  await page.getByLabel('开始时间（UTC）').fill(rows[41].time.slice(0, 19))
  await page.getByLabel('结束时间（UTC）').fill(rows[40].time.slice(0, 19))
  if (process.env.PANEL_BROWSER_EVIDENCE_DIR) await page.screenshot({ path: resolve(evidenceRoot, 'panel-browser-range-dialog.png'), fullPage: true })
  const [rangeDownload] = await Promise.all([page.waitForEvent('download'), page.getByRole('button', { name: '导出该时间段' }).click()])
  const selected = await downloadRows(rangeDownload, 'browser-selected-range')
  // 精确附件保持全字段相等；from 边界包含，恰好等于 to 的事件必须排除。
  expect(selected).toEqual([rows[41]])
  expect(selected).toHaveLength(1)
  expect(selected.map((row) => row.event_id)).toEqual(['browser-event-41'])
  const rangeParams = lastParams(seen, '/api/v1/logs/federation/export')!
  expect(rangeParams.get('from')).toBe(rows[41].time)
  expect(rangeParams.get('to')).toBe(rows[40].time)
  expect(rangeParams.has('viewId')).toBe(false)
  expect(rangeParams.has('cursor')).toBe(false)
})

test('取消待处理的日志导出后不下载且入口可用', async ({ page }) => {
  await prepareBrowserLogs(page)
  const release = await page.evaluateHandle(async (path) => {
    const { mockInject } = await import(path)
    let finish!: () => void
    const until = new Promise<void>((resolve) => { finish = resolve })
    mockInject('post', '/logs/federation/export', { kind: 'wait', until, then: { kind: 'status', status: 403 } })
    return finish
  }, injectModulePath)
  const downloaded: Download[] = []
  page.on('download', (download) => downloaded.push(download))
  try {
    await Promise.all([
      page.waitForRequest((req) => req.method() === 'POST' && new URL(req.url()).pathname === '/api/v1/logs/federation/export'),
      exportFromMenu(page, '导出全部匹配'),
    ])
    await page.getByRole('button', { name: '取消', exact: true }).click()
    await expect(page.getByTestId('logs-export-trigger')).toBeEnabled()
  } finally {
    await release.evaluate((finish) => finish())
    await release.dispose()
  }
  await expect(page.getByRole('button', { name: '取消', exact: true })).toHaveCount(0)
  expect(downloaded).toHaveLength(0)
  if (process.env.PANEL_BROWSER_EVIDENCE_DIR) {
    await page.setViewportSize({ width: 1280, height: 720 })
    await page.screenshot({ path: resolve(evidenceRoot, 'panel-browser-logs-1280.png'), fullPage: true })
  }
})

/*
  【已删除】原「真实浏览器迁移首击/取消零POST，固定UTC日确认恰好一次」用例。

  它测的是「迁移分区」（HOT → COLD）这条链路。该功能已随冷热双层废除整块移除：
  后端 `internal/worker/logs/vlsup/cmdline.go` 明写 2026-10-29 起只剩唯一
  `NamespaceHot`，`LogRuntimeStatus` 只遍历 `[]vlsup.Namespace{NamespaceHot}`，
  迁移要求 `target_tier=cold` 而 cold 层不存在 —— 迁移已无业务语义。
  CP 侧对应路由 `POST /nodes/:id/log-runtime/migrate` 也已删除。
  留着这条用例等于给不存在的入口写断言。
*/

test('六项修复：英文深色与窄视口下导出对话框仍可操作', async ({ page }) => {
  await login(page)
  await page.evaluate(() => { localStorage.setItem('language', 'en'); localStorage.setItem('theme', 'dark') })
  await page.goto('/logs')
  await expect(page.getByRole('heading', { name: 'Log Center' })).toBeVisible()
  await expect(page.getByRole('tab', { name: 'Instance Logs', exact: true })).toHaveAttribute('aria-selected', 'true')
  await page.setViewportSize({ width: 390, height: 844 })
  await expect(page.getByTestId('logs-export-trigger')).toBeEnabled()
  await exportFromMenu(page, 'Export selected range')
  const range = page.getByRole('dialog', { name: 'Choose export time range' })
  await expect(range).toBeVisible()
  await expect(page.getByLabel('Start time (UTC)')).toBeVisible()
  const bounds = await range.boundingBox()
  expect(bounds!.width).toBeLessThanOrEqual(390)
  expect(bounds!.height).toBeLessThanOrEqual(844)
  await expect(page.getByRole('button', { name: 'Export this time range', exact: true })).toBeVisible()
  if (process.env.PANEL_BROWSER_EVIDENCE_DIR) await page.screenshot({ path: resolve(evidenceRoot, 'panel-browser-en-dark-range-390.png'), fullPage: true })
  await page.keyboard.press('Escape')
  await expect(range).not.toBeVisible()
  /*
    【原先这里还测了迁移对话框，已删除】迁移分区功能随冷热双层废除整块移除
    （见上方被删用例的说明）。本用例保留的部分仍有效：导出时间范围对话框
    在英文 + 深色 + 390px 窄视口下宽度与高度都不溢出。
  */
})

test('实例日志无反馈时不预留空白状态区域', async ({ page }) => {
  await prepareBrowserLogs(page)
  const feedback = page.getByTestId('logs-coverage-slot')
  await expect(feedback).toHaveText('')
  await expect(feedback).toBeHidden()
  const gap = await page.evaluate(() => {
    const toolbar = document.querySelector('[data-testid="logs-toolbar"]')!.getBoundingClientRect()
    const viewport = document.querySelector('[data-log-viewport]')!.getBoundingClientRect()
    return viewport.top - toolbar.bottom
  })
  expect(gap, '没有提示时日志面板应紧接筛选栏').toBeLessThanOrEqual(20)
})
