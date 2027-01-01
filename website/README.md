# JianManager 文档站

[在线手册](https://jianmanager.wcpe.top/) 使用 Docusaurus 3.10.2，导航与站点收录列表共用 [guides.json](guides.json)。站点直接读取 [仓库文档](../docs/)，图标和首页预览分别复用管理台的 [品牌标识](../apps/control-plane-web/public/brand/jianmanager-mark.svg) 和 [模拟数据截图](../docs/screenshots/dashboard.jpg)。

## 在本地检查

使用 Node.js 22.13 或更高版本和 Corepack。站点是独立的 pnpm 工作区，在仓库根目录执行以下命令。

```bash
cd website
corepack enable
pnpm install --frozen-lockfile
pnpm check
pnpm serve
```

日常编辑用 `pnpm start`。本地中文索引在生产构建时生成，请用 `pnpm serve` 预览搜索，输入“节点”“备份”或“日志”并打开结果。`pnpm check` 会检查 TypeScript、构建页面、检查断链与锚点、对比页面和索引范围，并用 Lunr 实际查询中文词条。

生产构建用 `pnpm build`。插件提取文档正文、标题和锚点，[标题索引脚本](scripts/index-headings.mjs) 保留中文分词并补录完整标题，避免“导播台”“配置交付”等名称被拆开后搜不到。`pnpm check` 还会比对浏览器读取的版本化索引，按页面索引中的名称检索并检查前五项是否包含对应章节。升级搜索插件时同步核对字段权重、查询和产物文件名。

## 增加页面

1. 查阅 [文档地图](../docs/README.md) 并优先更新现有主题。新主题在 `docs/wiki/` 下使用小写短横线文件名和一级标题，操作页面用二级标题。每个主题都要有可复核的步骤与结果。
2. 在 `guides.json` 的目标分组登记相对于 `docs/` 的文件名，去掉 `.md`，例如 `wiki/nodes`。跨层链接用 `[部署指南](../DEPLOY.md)`。目录与收录列表需要一一对应。
3. 将管理台路由同步到 [页面索引](../docs/wiki/pages.md)，路径使用行内代码，页面名链接到所在手册的具体章节。改动 [公开页面](../apps/control-plane-web/src/App.tsx) 或 [工作区](../apps/control-plane-web/src/components/console/Workspace.tsx) 时，检查参数路由、独立工作台与兼容跳转。实例控制台的页签键写在 [页签速查表](../docs/wiki/console.md) 中。
4. 开发规格、API、决策记录等资料仍在 GitHub 阅读。构建前 [链接处理器](src/remark/repository-links.ts) 会核对仓库目标是否存在，再转换引用。请勿把配置、日志或令牌放进静态目录。

## 检查和部署

- 面向 `master` 的 PR 运行 [Docs Sync](../.github/workflows/docs-sync.yml)，只读构建并保留 `docs-site` 预览产物 7 天。
- `master` 上的文档、品牌图标、站点和工作流变化触发 [Deploy Docs](../.github/workflows/deploy-docs.yml)。也可从 `master` 手动触发。它在当前提交重新运行同一构建检查，仅发布作业获得 Pages 写入与 OIDC 权限。
- GitHub Pages 使用 GitHub Actions 作为发布源，`github-pages` 环境只允许 `master`。域名在仓库 Pages 设置中绑定，DNS 的 `jianmanager` 记录指向 `wcpe.github.io`，启用 HTTPS。[static/CNAME](static/CNAME) 用于生成站点绝对链接，变更域名时同步调整 [Pages 设置](https://docs.github.com/en/pages/configuring-a-custom-domain-for-your-github-pages-site/managing-a-custom-domain-for-your-github-pages-site)。
- 发布完成后核对首页、文档直达链接和中文检索。需要回退内容时，在修复 PR 中还原相应源文件，按同一流程重新发布。
