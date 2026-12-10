# ADR-114：动效体系与 Magic UI 源码集成

> 日期：2026-12-10　·　状态：已决策　·　关联 FR-586

## 背景

用户要求引入 Magic UI 做动效让前端更好看。两个关键约束：动效不能各页面各玩各的（需要统一 token 与降级语义），且 Magic UI 不是 npm 包而是源码集成分发的组件集（与 shadcn 同宗）。

## 决策

1. **源码集成进 packages/ui 的 effects/ 分区**，非 fork 魔改：逐件记录与上游差异及理由（cn 路径、token 化、无障碍降级），便于上游追新。
2. **引入 motion 依赖**（motion.dev，framer-motion 后继）：三件选型（NumberTicker/BlurFade/BorderBeam）全部依赖它。论证：spring 物理曲线是该美学升级的核心诉求，手写 rAF 插值复刻 spring 属于重造轮子且质量不可比；motion 按需引入 tree-shake 后体积可接受（管理平台 SPA 本就大 bundle，且加载是一次性的）。
3. **JS 动效参数走 lib/motion-tokens 镜像**：motion 只收数字秒读不了 CSS 变量，故以唯一镜像文件对齐 theme-map.css 的 --motion-duration-* token，禁止组件散落定值。
4. **reduced-motion 是无障碍硬要求**：统一 useReducedMotion hook（useSyncExternalStore 实现），JS 动效件逐件定义降级契约——NumberTicker 首帧落终值、BlurFade 瞬时呈现、BorderBeam（持续循环动效）整体不渲染。
5. **选型克制**：NumberTicker（数据展示辅助）、BlurFade（入场过渡）、BorderBeam（门面页单点装饰）引入；particles/ripples/animated-shiny-text 等纯装饰件不引入——管理平台调性，装饰性动效过火即杂耍。
6. **NumberTicker 首帧渲染 startValue**（对上游的行为增强）：消灭空帧闪烁，且覆盖 value===startValue 时 spring 无 change 事件导致永远空白的死角。

## 被否的备选

- 纯 CSS 动效手写等价物：spring 物理无法用 CSS 贝塞尔精确表达，且数字滚动本就需 JS——伪需求驱动的减依赖。
- framer-motion 而非 motion：同一团队的同一库，motion 是现役名字，引旧名是引技术债。
- 全套引入 Magic UI 组件池：装饰件在管理平台过火，违背克制原则。

## 后果

- packages/ui 新增 effects/ 分区与 motion 依赖；进包判据不受影响（三件皆纯展示无业务语义）。
- 测试环境需 jsdom pretendToBeVisual（rAF）+ IntersectionObserver/matchMedia 垫片——已沉淀进应用测试 setup 并注释论证。
- 落地页逐页小步：登录（BlurFade+BorderBeam）、实例总览统计卡（NumberTicker）、实例运行概览（players/tps 滚动）；其余页面后续按需，禁止无差别全站贴。
