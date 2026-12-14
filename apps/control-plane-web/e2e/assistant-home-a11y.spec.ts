import { test, expect } from '@playwright/test'
import { login } from './helpers'

/**
 *§8 AI 助手页可访问性 · 真浏览器判定。
 *
 * 【架构变更说明】AI 助手已从「首页的一种模式」改为独立路由 `/assistant`。
 * 原「首屏不闪回」「两模式互不嵌套」两条验收随模式记忆机制一起删除；本文件保留两条
 * 与模式无关、仍有价值的真浏览器判定——
 * - 「键盘可达」依赖真实焦点顺序与 `:focus-visible`，jsdom 不做 tab 导航。
 * - 「移动端浮窗为全屏 sheet」要看真实视口尺寸下的布局与横向溢出。
 *
 * 等待策略统一用 `waitUntil: 'commit'`：本站首屏按路由分块下载 chunk，
 * 用默认 'load' 会在 mock service worker 接管导航时偶发 `net::ERR_ABORTED`（已在既有用例中踩过）。
 */

const READY_TIMEOUT = 45_000

test.describe('AI 助手页键盘可达性', () => {
  /** 
   * Tab 序列应覆盖：问候区 → 输入器 → 建议问题 → 摘要区 → 切换入口。
   *
   * 这里不逐项钉死 DOM 顺序（改版容易假失败），只锁两件真正影响可用性的事：
   * 1. **输入器能通过 Tab 到达**——若它在焦点链外，键盘用户根本没法提问；
   * 2. **切换入口能通过 Tab 到达**——否则键盘用户被困在 AI 模式里出不去。
   *
   * 同时断言焦点环可见性所需的条件（元素确实获得了焦点，而非只是存在）。
   */
  test('Tab 能到达输入器与首页切换入口', async ({ page }) => {
    // 60 次 Tab，每次一次 evaluate；默认 30s 不够
    test.setTimeout(120_000)
    await page.goto('/login', { waitUntil: 'commit' })
    await page.waitForTimeout(1500)
    await login(page)
    // AI 助手已是独立路由 /assistant：直接进入即可，不再有模式记忆需要清理。
    await page.goto('/assistant', { waitUntil: 'commit' })
    await expect(page.locator('[data-page="assistant-home"]'), 'AI 助手页应渲染').toBeVisible({ timeout: READY_TIMEOUT })

    /* 
      从**输入器本身**起算，而不是从页面顶部一路 Tab。
      原因（实测）：本站顶栏 + 侧边栏（含服务器列表）就吃掉上百个可聚焦元素，
      从顶部遍历根本走不到内容区——那测的是「全站 DOM 顺序」，不是 AI 首页内容区的可用性。
    */
    const input = page.locator('[data-page="assistant-home"] textarea').first()
    await expect(input, 'AI 首页应有输入器').toBeVisible({ timeout: READY_TIMEOUT })

    // 输入器可聚焦 = 键盘用户能提问
    await input.focus()
    const focusedTag = await page.evaluate(() => document.activeElement?.tagName.toLowerCase() ?? '')
    expect(focusedTag, '输入器必须可获得焦点（键盘用户靠它提问）').toBe('textarea')

    // 从输入器向后 Tab：应经过建议问题 → 摘要区（实测序列），即内容区内部顺序正常
    const reached: string[] = []
    for (let i = 0; i < 20; i++) {
      await page.keyboard.press('Tab')
      const desc = await page.evaluate(() => {
        const el = document.activeElement as HTMLElement | null
        if (!el) return 'none'
        const tag = el.tagName.toLowerCase()
        const label = el.getAttribute('aria-label') ?? el.textContent?.trim().slice(0, 24) ?? ''
        return `${tag}:${label}`
      })
      reached.push(desc)
    }
    expect(
      reached.some((r) => r.startsWith('button:') && r.includes('？')),
      `输入器之后应能 Tab 到建议问题，实际：${reached.join(' | ')}`,
    ).toBe(true)

    /* 
      「首页切换入口」不在输入器之后，而在 **PageHeader 的 actions** 里（页面顶部）。
      这与 spec §8 原文「Tab 顺序为 问候 → 输入 → 建议 → 摘要 → 切换入口」不一致：
      实现把页面级操作放在了页头，Tab 顺序上它出现在内容区**之前**。

      这里按**实际实现**断言「切换入口可键盘访问」，而不是按原文断言顺序——
      顺序差异已记入 spec §8.1「已知偏差」，是否调整布局由产品决定，
      不该由一条测试反向锁定产品结构。
    */
    // 用 href 定位而不是角色名：按钮内嵌了 ArrowRight 图标，可访问名可能被图标影响。
    // 限定在 [data-page="assistant-home"] 内——侧栏「平台首页」也是 a[href="/"]，
    // 不限定会命中侧栏那条而非页头动作区的「返回首页」。
    const switchEntry = page.locator('[data-page="assistant-home"] a[href="/"]').first()
    await expect(switchEntry, 'AI 助手页应有返回首页的入口').toBeVisible({ timeout: READY_TIMEOUT })
    await switchEntry.focus()
    const switchFocused = await page.evaluate(() => {
      const el = document.activeElement as HTMLElement | null
      if (!el) return null
      const r = el.getBoundingClientRect()
      return { tag: el.tagName.toLowerCase(), text: el.textContent?.trim() ?? '', w: r.width, h: r.height }
    })
    expect(switchFocused?.text ?? '', '返回首页入口必须可获得焦点（键盘用户靠它回到总览）').toContain('返回首页')
    expect(
      (switchFocused?.w ?? 0) > 0 && (switchFocused?.h ?? 0) > 0,
      '切换入口应有可见尺寸（焦点环不可见的元素等于不可达）',
    ).toBe(true)
  })
})

test.describe('移动端 390px', () => {
  /** 
   * 390×844（iPhone 12/13/14 逻辑分辨率）下，AI 浮窗应可用：能打开、能输入、不横向溢出。
   *
   * 【2026-10-27 已按产品决策改为真全屏 sheet】
   * 此前实现是固定尺寸浮层（`h-[min(38rem,calc(100vh-6rem))]`），390px 下高度只有 72%，
   * 底部会露出页面内容、容易误触下层操作。经确认改为窄屏全屏 sheet：
   * `max-sm:inset-0 h-full w-full rounded-none`（见 AssistantDock.tsx）。
   *
   * 本用例因此断言**真正铺满视口**，而不是「接近全屏」——阈值卡在 99%，
   * 差 1% 是给亚像素取整留的余量。
   */
  test('390px 下浮窗为全屏 sheet，可输入且不横向溢出', async ({ page }) => {
    test.setTimeout(120_000)
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto('/login', { waitUntil: 'commit' })
    await page.waitForTimeout(1500)
    await login(page)

    // 打开浮窗
    await page.getByRole('button', { name: '打开 AI 助手' }).click()
    const dock = page.getByRole('complementary', { name: 'AI 助手' })
    await expect(dock, '390px 下应能打开 AI 浮窗').toBeVisible({ timeout: READY_TIMEOUT })

    // 尺寸：应占据视口绝大部分（浮层形态下也需足够大的可读区域）
    const box = await dock.boundingBox()
    expect(box, '浮窗应有可测量的包围盒').not.toBeNull()
    // 全屏 sheet：宽高都应铺满视口（阈值 99%，余下 1% 给亚像素取整）
    expect(
      box!.width / 390,
      `全屏 sheet 宽度应铺满视口（实际 ${Math.round((box!.width / 390) * 100)}%）`,
    ).toBeGreaterThanOrEqual(0.99)
    expect(
      box!.height / 844,
      `全屏 sheet 高度应铺满视口（实际 ${Math.round((box!.height / 844) * 100)}%）`,
    ).toBeGreaterThanOrEqual(0.99)

    // 输入器可用
    const input = dock.locator('textarea').first()
    await expect(input, '窄屏下输入器应可见').toBeVisible({ timeout: READY_TIMEOUT })
    await input.fill('窄屏可用性检查')
    await expect(input).toHaveValue('窄屏可用性检查')

    // 关掉浮窗再验页面单栏顺序：浮层是全屏 sheet，开着会盖住整个页面
    const closeBtn = dock.getByRole('button', { name: '关闭' })
    if (await closeBtn.count()) await closeBtn.click()
    await expect(dock).toHaveCount(0)

    // 后半段验的是 AI 助手**页面**的单栏顺序：登录落地是总览首页 `/`，
    // 须先导航到独立路由 /assistant（AI 助手页已不在首页）。
    await page.goto('/assistant', { waitUntil: 'commit' })
    await expect(
      page.locator('[data-page="assistant-home"]'),
      'AI 助手页 /assistant 应渲染',
    ).toBeVisible({ timeout: READY_TIMEOUT })

    // 窄屏单栏顺序（spec §8「窄屏单栏顺序正确」）：问候 → 输入 → 建议 → 摘要
    // 用各区块的 getBoundingClientRect().top 递进来断言，而不是数 DOM 顺序——
    // DOM 顺序可能与视觉顺序差一屏（右侧栏在窄屏被堆到下方时尤其容易）。
    const order = await page.evaluate(() => {
      const root = document.querySelector('[data-page="assistant-home"]')
      const find = (text: string) => {
        const el = [...(root?.querySelectorAll('*') || [])]
          .find(e => e.children.length === 0 && e.textContent?.trim() === text)
        return el ? Math.round(el.getBoundingClientRect().top) : -1
      }
      // 问候语按时间段三档（AssistantHomePage.tsx：morning/afternoon/其余→evening）。
      // 【旧写法错在哪】它枚举的是「上午好」——不存在这一档，真源是「早上好」
      // （i18n `assistant.greet_morning`），于是上午时段跑必挂，与本用例要验的顺序无关。
      // 这里只断言「三档中任一出现」，与时段解耦；具体取哪档由页面自己按本地时钟决定。
      const rootText = document.querySelector('[data-page="assistant-home"]')?.textContent ?? ''
      return {
        greeting: ['早上好', '下午好', '晚上好'].some((g) => rootText.includes(g)),
        chat: find('对话'),
        suggest: find('可以这样问'),
        alerts: find('需要关注'),
        tasks: find('近期任务'),
      }
    })
    expect(order.greeting, '窄屏应显示问候语').toBe(true)
    const seq = [
      ['对话', order.chat],
      ['可以这样问', order.suggest],
      ['需要关注', order.alerts],
      ['近期任务', order.tasks],
    ].filter(([, y]) => y >= 0) as Array<[string, number]>
    expect(seq.length, '至少应找到对话/建议/摘要三类区块用于判断顺序').toBeGreaterThanOrEqual(2)
    for (let i = 1; i < seq.length; i++) {
      expect(
        seq[i][1],
        `窄屏单栏顺序应为 对话 → 建议 → 摘要，但「${seq[i][0]}」(${seq[i][1]}px) 不应在「${seq[i-1][0]}」(${seq[i-1][1]}px) 之上`,
      ).toBeGreaterThanOrEqual(seq[i - 1][1])
    }

    // 不横向溢出：文档宽度不得超视口（浮层贴边时最容易踩到）
    const overflow = await page.evaluate(() => ({
      docWidth: document.documentElement.scrollWidth,
      viewport: window.innerWidth,
    }))
    expect(
      overflow.docWidth,
      `页面不应出现横向滚动（文档宽 ${overflow.docWidth} vs 视口 ${overflow.viewport}）`,
    ).toBeLessThanOrEqual(overflow.viewport + 1)
  })
})

test.describe('明暗主题走查', () => {
  /** 
   * 明/暗主题各走一遍（spec §8「宽屏/窄屏、明/暗主题各走一遍」）。
   *
   * 【为什么不点「切换主题」按钮】该入口来自 `@jianmanager/ui` 包，不在本仓源码里，
   * 且它的可访问名与内部状态机不属于的范围。这里改用**直接给 `html` 加/去
   * `dark` class** 来切主题——那是主题系统对外暴露的唯一契约（所有 token 都挂在它下面），
   * 足以验证「暗色下 AI 首页仍可读、不白屏、不丢内容」这个真正要守的东西。
   */
  test('AI 首页在明/暗主题下都可读且内容不丢', async ({ page }) => {
    test.setTimeout(120_000)
    await page.goto('/login', { waitUntil: 'commit' })
    await page.waitForTimeout(1500)
    await login(page)
    await page.evaluate(() => localStorage.removeItem('console.homeMode'))
    await page.goto('/assistant', { waitUntil: 'commit' })
    await expect(page.locator('[data-page="assistant-home"]')).toBeVisible({ timeout: READY_TIMEOUT })

    const readTheme = async () =>
      page.evaluate(() => {
        const root = document.querySelector('[data-page="assistant-home"]') as HTMLElement | null
        const h1 = root?.querySelector('h1')
        const cs = getComputedStyle(document.body)
        return {
          cls: document.documentElement.className,
          bodyBg: cs.backgroundColor,
          h1Color: h1 ? getComputedStyle(h1).color : '',
          textLen: root?.innerText?.length ?? 0,
          hasInput: !!root?.querySelector('textarea'),
        }
      })

    const light = await readTheme()

    await page.evaluate(() => document.documentElement.classList.add('dark'))
    await page.waitForTimeout(600)
    const dark = await readTheme()

    // 主题确实切换了（token 生效）
    expect(dark.cls, '应切到 dark 主题').toContain('dark')
    expect(dark.bodyBg, '暗色下 body 背景应与亮色不同，否则 token 没生效').not.toBe(light.bodyBg)
    expect(dark.h1Color, '暗色下标题颜色应与亮色不同').not.toBe(light.h1Color)

    // 内容不丢、输入器仍在（不是白屏/黑屏一片）
    expect(dark.textLen, '暗色下 AI 首页文字量应与亮色相当').toBeGreaterThan(light.textLen * 0.8)
    expect(dark.hasInput, '暗色下输入器仍应在').toBe(true)

    // 还原，避免影响其它用例
    await page.evaluate(() => document.documentElement.classList.remove('dark'))
  })
})


/* 
  【未覆盖：换用户后首页不残留上一个用户的会话】

  这条**不在本文件实现**，原因是环境限制而非取舍：
  `packages/devmock/src/handlers/domains/assistant.ts` 里的 `conversations` 是一个
  **全局数组，不按 ownerId 隔离**（该文件内没有任何 ownerId/userId 过滤）。因此
  换个账号登录后仍能看到同一批会话——用 mock 写这条断言只会得到假红。

  真实后端是按 `owner_id` 收敛的，且已被后端用例覆盖：
  `TestAssistantChat_CrossOwnerInvisible`（service 层，六条读写路径）
  + `TestAssistantChatCrossUserAccessIs404` / `TestAssistantChatCrossUserRunAccessIs404`
  （路由层，含事件补读与 SSE）。
  前端「换用户不残留」要真验，需接真实后端；已在 spec §8.2 记录。
*/


/* 
  【未覆盖：未配置任何模型时的降级】

  这条**不在本文件实现**，因为 devmock 造不出这个初态，试过三条路都不行：

  1. `page.route` 覆盖 `/assistant/models` 返回 `[]` —— **无效**：本站 mock 走 MSW
     Service Worker，在浏览器侧就截断了，Playwright 的网络层看不到这个请求（实测仍显示供应商）。
  2. 用管理接口把模型逐个 `enabled=false` —— 停用**成功**（复验 `availableAfter === 0`），
     但页面仍显示旧供应商：模型列表命中 React Query 缓存，SPA 内不重新请求。
  3. 停用后 `page.reload()` —— **停用被冲掉**：devmock 是内存假后端，刷新即重置
     （见 `src/main.tsx` 的 `enableMocking` 注释）。

  三者互斥，形成一个死结。要真验需要：给 devmock 加一个「初始无模型」的运行时档位，
  或接真实 CP（空库天然无模型）。留给真实环境。
*/

test.describe('读屏播报语义（可访问性树）', () => {
  /** 
   * 读屏播报的**实际播报行为**只能在真机辅助技术下验证（VoiceOver/NVDA），
   * 无头浏览器做不到。但这里能做一件比单测更接近事实的事：
   * 取消息区的 **ARIA 快照**，断言它在可访问性树里确实是「live region（polite）」，
   * 且内容作为它的子树可被遍历到。
   *
   * 屏幕阅读器正是依赖这棵树决定「要不要播报、什么时候播报」：
   *  - `role=log` + `aria-live=polite` → 追加内容时排队播报，不打断当前朗读；
   *  - 若退化成 `assertive`，每次 text_delta 都会打断用户，正是验收要防的刷屏。
   *
   * 边界如实标注：这证明**语义正确**，不证明某款屏幕阅读器的具体播报粒度。
   */
  test('消息区在可访问性树中是 polite 的 live region', async ({ page }) => {
    test.setTimeout(120_000)
    await page.goto('/login', { waitUntil: 'commit' })
    await page.waitForTimeout(1500)
    await login(page)
    await page.evaluate(() => localStorage.removeItem('console.homeMode'))
    await page.goto('/assistant', { waitUntil: 'commit' })
    await expect(page.locator('[data-page="assistant-home"]')).toBeVisible({ timeout: READY_TIMEOUT })

    const log = page.locator('[role="log"]').first()
    await expect(log, '消息流应有 role=log').toBeVisible({ timeout: READY_TIMEOUT })

    // ARIA 快照：拿到的是可访问性树里的真实形态（含 role 与可访问名）
    const snapshot = await log.ariaSnapshot()
    expect(snapshot, '快照应显示为 log 容器').toMatch(/log/i)

    // 关键属性：polite 而非 assertive
    const live = await log.getAttribute('aria-live')
    expect(live, 'aria-live 必须是 polite（assertive 会逐条打断）').toBe('polite')
    expect(live, '不得为 assertive').not.toBe('assertive')

    const label = await log.getAttribute('aria-label')
    expect(label, 'live region 需要可访问名，否则播报时用户不知道这是哪块').toBeTruthy()
  })
})
