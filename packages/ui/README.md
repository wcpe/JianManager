# @jianmanager/ui — 控件原语统一层

设计系统包：只装**无业务语义的展示原语**（ADR-103 红线）。

## 进包判据（硬约束，测试守门）

一个控件能进/留在本包，须逐条通过：

1. 纯展示、无业务语义；或在 ≥2 处复用且无业务语义；
2. 不 import 应用层别名（`@/api`、`@/lib`、`@/components`）；
3. 不依赖业务耦合运行时：react-router、@tanstack/react-query、sonner 等。

边界由 `src/test/boundary-guard.test.ts` 静态扫描实证，禁止人审代替。
历史教训（ADR-103）：曾把 299 个业务视图+231 个业务 lib 迁进包又全部退回——业务组件一律留在
`apps/control-plane-web/src/components/`，双向搬家都按判据，不搞单向迁移。

## 统一规范（FR-585 审计结论沉淀）

- **API 风格**：React 19 形态——不使用 forwardRef，ref 经 props 透传；className 一律经 `cn()` 合并；
  受控/非受控与 radix 惯例对齐；disabled/size/variant 命名全站一致（sm/md/lg 方言，SizeProvider 体系）。
- **语义 token**：颜色/间距/字号/圆角全部走 token；禁硬编码色值（`#xxx`）与原生调色板类
  （`bg-red-500` 等）——守门测试覆盖，文档示例除外。
- **交互态**：焦点环/悬停/按压/禁用态统一取 `lib/focus-ring` 与 `lib/interaction-overlay` 的常量，
  组件只表达「用哪一种」，不各自拼类名。
- **导出**：新增控件登记 `src/index.ts` 导出清单，命名与文件一致；行为变化同步测试与博物馆分区。

## 升级依赖纪律

radix-ui/lucide/recharts 等升级后必须跑全量单测 + 博物馆分区对照：
交互语义可能在上游 minor 版本变化（实例：radix-ui 1.8 dismissable-layer 把左键 outside 按下
改为延迟到 click 后经 microtask 分发，测试须先让出微任务再断言）。
