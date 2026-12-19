# 功能规格：Magic UI 引入与动效体系

> 架构决策：[ADR-115](../../adr/115-motion-system-and-magicui.md)
>
> 状态：已实现　·　关联 PRD：FR-586　·　分支：feature/fr-586-magicui-motion

## 1. 背景与目标

用户明确要求给 JianManager 引入 Magic UI（magicui.design 的动效组件体系）做动效，让前端更好看。但动效不能是贴几个花哨组件——需要建立全站一致的动效 token 体系（时长/缓动/触发语义），否则每个页面各玩各的会变杂耍。本规格落地 Magic UI 引入 + 动效 token 体系 + 主要页面落地。属 P2。

## 2. 需求（要什么)

- **Magic UI 引入**：按 Magic UI 的源码集成分发模式（它不是 npm 包而是拷源码进项目的组件集，shadcn 同宗），选型引入适合管理平台调性的动效组件——候选池如 number-ticker（数字滚动）、animated-shiny-text、border-beam、ripple、particles 等；选型逐件论证「在管理平台场景是否合适」，禁止为了炫而炫。
- **动效 token 体系**：全站动效参数统一走 token（时长档位/缓动曲线/距离档位），进 packages/ui 的样式体系；reduced-motion 用户偏好必须全局尊重（`prefers-reduced-motion` 降级为无动效或瞬时）。
- **落地页**：主要页面（登录/实例总览/实例详情等，具体清单设计时定）落地动效——克制原则：数据展示辅助（如数字滚动、加载过渡、卡片入场）优先，装饰性动效克制。
- **性能**：动效不得引起长任务/掉帧——transform/opacity 合成层动效优先，禁止布局属性动画（width/height/top/left 直接动）。
- 范围内：Magic UI 选型引入、动效 token、reduced-motion 降级、主要页面落地、博物馆演示分区。
- 不做（范围外）：实例控制台重做（FR-584）、图表钻取（FR-587）、任何业务逻辑改动、移动端专项动效。

## 3. 设计（怎么做）

- Magic UI 组件进 packages/ui 的 `effects/` 或独立分区（进包前逐件过 ADR-103 判据——纯展示动效件天然符合，但带业务文案/数据语义的变体禁入）；源码集成而非 fork 魔改，便于上游追新。
- 动效 token 进 tailwind 主题扩展或 CSS 变量层，与 FR-585 的 token 体系对齐——若 FR-585 未落地，本 FR 只建动效域 token，不越权重整颜色/间距 token。
- reduced-motion：全局 hook 或媒体查询工具件进 packages/ui，所有动效件默认接入。
- 落地页逐页小步提交，每页一个 commit 单元，diff 可审。
- 架构决策（动效 token 档位定义、reduced-motion 策略）已记录于 `docs/adr/115-motion-system-and-magicui.md`。

## 4. 任务拆分

- [x] Magic UI 候选件选型清单：逐件「引入/不引入」论证。
- [x] 引入选定件进 packages/ui 动效分区 + 动效 token 体系。
- [x] reduced-motion 全局降级接入。
- [x] 博物馆动效演示分区。
- [x] 主要页面逐页落地（登录、总览、实例运行概览）。
- [x] 性能抽查：动效页掉帧/长任务检查（采集连续帧和真实浏览器截图）。
- [x] 文档同步：PRD 状态、ADR、CHANGELOG 已同步。

## 5. 验收标准

- 博物馆真机浏览验收：动效分区全部件正常演示，reduced-motion 开启时降级正确。
- 主要页面真机浏览验收：动效落地无视觉破损、无布局抖动。
- packages/ui 单测全绿，边界守门（不 import 应用层）不回退。
- 无硬编码动效参数散落——动效时长/缓动走 token（抽查）。
- 性能抽查：动效页面无明显掉帧（实测记录）。

## 6. 风险 / 待定

- Magic UI 部分件依赖 framer-motion——引入新依赖须按实现纪律论证（体积/必要性），能 CSS 实现的不用 JS 动画库。
- 动效在管理平台调性上过火的风险——选型与落地克制，评审时逐页可驳回。
- 与 FR-585 控件层重写的依赖关系：动效件落在统一后的控件体系上最顺，但本规格不硬依赖 FR-585 先合——若并行，动效件实现以「不依赖将被重写的控件内部结构」为约束。
