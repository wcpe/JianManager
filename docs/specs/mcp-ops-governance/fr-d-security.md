# FR-D：MCP 配置、文件、插件与密钥安全面（FR-612）

> 状态：🔨 开发中　·　关联 PRD：FR-612　·　依赖：FR-600 / FR-601 / FR-611
>
> 本规格只收口 MCP 的配置、文件、插件和密钥安全边界；不改写 GitOps FR-602～FR-610，也不把本文的开发规格视为已交付或已部署。

## 1. 目标与范围

FR-612 将四类 MCP 资源纳入同一套服务端 action/capability/resource catalog、调用者 subject、RBAC 与 Agent Token scope 收敛链路：

- **config**：配置发现、读取、结构化/文本写入、跨文件校验、版本、差异和回滚。
- **file**：受控目录列出、文本读取、写入、重命名、权限调整、删除、版本、差异、回滚及大文件传输票据。
- **plugin**：插件元数据列出、从受控制品部署、启用/禁用和删除；只能作用于受控插件目录，不扩展为任意节点路径操作。
- **secret**：只读元数据、可用性与版本查询，以及受审批和一次性消费保护的明文揭示；普通列表、任务、告警、审计和工具目录永不返回明文。

FR-612 复用 CP 现有 service，不经 HTTP 回环、不让 Worker/Bot 直读 CP 数据库，不新增任意路径读取入口。现有 FR-397 流式传输票据、FR-490～493 审批、FR-600/601 catalog 和 FR-611 脱敏/固定错误语义继续有效；本规格只补充四类资源的统一安全契约。

## 2. Action、能力与请求契约

### 2.1 能力与资源映射

| 资源域 | 只读能力 | 写/危险能力 | 资源边界 | 代表 action |
|---|---|---|---|---|
| config | `config.read` | `config.write`、`config.rollback` | 实例 + 受控配置相对路径 | `config_discover`、`config_read`、`config_write_text`、`config_write_fields`、`config_cross_check`、`config_versions`、`config_diff`、`config_rollback` |
| file | `file.read` | `file.write`、`file.destructive`、`instance.content` | 实例 + 受控工作目录相对路径 | `file_list`、`file_read_text`、`file_write_text`、`file_rename`、`file_chmod`、`file_delete`、`file_versions`、`file_diff`、`file_rollback`、`file_issue_transfer_ticket` |
| plugin | `plugin.read` | `plugin.write`、`plugin.destructive` | 实例 + 受控 `plugins/` 目录 + 制品 ID | `plugin_list`、`plugin_deploy_from_asset`、`plugin_toggle`、`plugin_delete` |
| secret | `secret.metadata` | `secret.reveal` | 由 CP 解析的密钥引用；不得由调用方提交任意文件路径 | `secret_metadata_list`、`secret_reveal`、`secret_reveal_consume`（本 FR 登记的候选 action） |

`tools/list` 只展示当前 Token 能力与潜在 scope 均满足的 action；`tools/call` 即使 action 未出现在列表中也必须再次做最终授权。V1 Token 不因 FR-612 新增能力获得权限，未知能力和未登记 action 默认拒绝。secret 明文 action 还必须是 Agent Token 专属主体，不能由人类 JWT、助手委托或普通 HTTP 入口代替。

### 2.2 通用请求字段

所有写类请求都带可信目标和幂等/并发字段，字段缺失或组合不合法在执行前拒绝：

```json
{
  "instanceId": 101,
  "path": "plugins/example/config.yml",
  "expectedRevision": 7,
  "expectedSha256": "<摘要>",
  "idempotencyKey": "<调用方幂等键>",
  "reason": "<固定长度原因>"
}
```

- `instanceId` 必须由 CP 解析并通过用户 RBAC 与 Agent Token scope；不得信任客户端附带的 `nodeId`、工作目录或绝对路径。
- `path` 只能是受控根下的相对路径，拒绝前导 `/`、`..`、符号链接逃逸、设备文件和目录/文件类型不匹配；插件 action 只能命中受控插件目录。
- `expectedRevision`、`expectedSha256` 至少提供一个适用的 CAS 条件；没有可验证的当前版本时，服务端必须拒绝写入，不能把「未提供基线」解释为强制覆盖。
- `idempotencyKey` 只用于同一主体、同一 action、同一目标和同一参数的重复受理；参数或主体变化不得复用旧结果。
- `reason` 进入审计摘要但不得包含密钥值、完整正文、Token、Cookie 或任意凭据。

### 2.3 具体请求

| action | 请求要点 | 成功输出 | 失败边界 |
|---|---|---|---|
| `config_read` / `config_diff` | `instanceId`、配置相对 `path`、可选版本 ID | 脱敏正文/差异、版本与 `redacted=true` | 二进制、超预算、非法路径或遮盖后不可安全回写均固定拒绝/降级 |
| `config_write_text` / `config_write_fields` | 内容或字段补丁 + `expectedRevision`/`expectedSha256` + `reason` | 新版本 ID、摘要、是否生效；不返回未脱敏正文 | CAS 冲突、格式/跨文件校验失败、节点离线均零副作用 |
| `config_rollback` | 目标版本 + 当前基线 CAS + 精确确认字段 | 新回滚版本与摘要 | 目标版本不属于实例、基线漂移或确认不符时拒绝 |
| `file_read_text` / `file_diff` | 实例与相对路径，可选窗口/版本 | 脱敏文本/差异和原始大小 | 二进制、超 512 KiB 文本或敏感输出超预算不得透传 |
| `file_write_text` / `file_rename` / `file_chmod` | 路径操作 + CAS + `reason` | 新版本/新路径/权限摘要 | 目标类型、路径、CAS 或受控目录校验失败时零副作用 |
| `file_delete` | 相对路径 + `confirmPath` + CAS + `reason` | 删除任务/版本摘要 | 精确确认、scope、CAS 任一不符即拒绝，不递归清理运行目录 |
| `file_issue_transfer_ticket` | `id`、`direction`、`path`，复用 FR-397 | 仅成功后返回一次性票据结果 | 票据不带任意路径/实例参数；消费时重验 Token、scope、方向与一次性状态 |
| `plugin_deploy_from_asset` | `instanceId`、受控插件目录、`assetId`、覆盖策略、期望摘要 | 制品 ID、实际摘要、版本/生效状态 | 制品不存在、目录越界、摘要不符或覆盖 CAS 失败不得替换现有文件 |
| `plugin_toggle` | 插件标识、目标状态、当前版本/摘要 CAS | 新状态和审计摘要 | 不允许改名绕过目录；状态已漂移时拒绝 |
| `plugin_delete` | 插件标识 + `confirmName`/路径确认 + CAS | 删除摘要 | 运行态限制、精确确认或 CAS 失败均不执行 |
| `secret_metadata_list` | scope 内的引用/类型/可用性筛选 | `ref`、类型、版本、可用性、更新时间 | 只返回 metadata，不返回引用对应值或环境变量名之外的秘密内容 |
| `secret_reveal` | `secretRef`、用途、期望版本、精确确认与 `idempotencyKey` | 一次性 `revealId`、短 TTL 和消费说明；不在普通响应放明文 | 非 Agent 主体、无 `secret.reveal`、未审批/确认、版本漂移均拒绝 |
| `secret_reveal_consume` | 一次性 `revealId`，仅原 Token 主体 | 单次明文值；消费后立即失效 | 过期、重复、Token 变化、scope 变化或主体不符统一返回 403 |

## 3. CAS、审批与执行语义

### 3.1 CAS 与零副作用

- 服务端在同一锁/事务边界内重新读取目标版本、摘要、归属和受控路径，比较 `expectedRevision`/`expectedSha256` 后才允许写入、重命名、权限改变、删除、插件替换或密钥揭示。
- CAS 不匹配统一返回 `409 CAS_CONFLICT`，可带当前版本 ID、当前摘要和安全摘要，但不得返回冲突正文或秘密值；失败不得创建新版本、写入临时目标、消费票据或产生 Worker 副作用。
- 写入使用临时对象、完整性校验和原子替换；中断时目标文件保持旧版本，临时对象不可被后续请求当作成功版本。
- 版本、差异和审计只记录摘要、大小、版本号、操作者、时间、结果码和安全原因。遮盖副本禁止直接回写，必须显式提交新内容并提供新的 CAS 基线。

### 3.2 审批与危险确认

- `config.read`、`file.read`、`plugin.read` 与 `secret.metadata` 是只读动作，不因 FR-612 自动升级为生产审批；仍必须通过认证、scope、能力、路径和输出投影。
- 配置/文件/插件写入、回滚、传输票据、插件禁用/删除和 `secret_reveal` 的审批模式由 `AgentActionDescriptor` 登记。生产模式高危动作必须先进入平台审批；审批服务不可用时失败关闭。
- 开发模式只跳过审批出票，不跳过主体、RBAC、scope、能力、参数、CAS、精确确认和审计。待审批、驳回、撤回、过期状态不得写入实例、插件或文件。
- `file_delete`、`plugin_delete`、配置/文件回滚和 `secret_reveal` 需要服务端生成的精确确认字段。调用方提交的「我确认」布尔值不能替代路径、名称、版本或密钥引用的精确核对。
- 审批冻结动作、目标、CAS 基线和确认要求；执行器在当前目标上再次复验。审批详情、任务、告警和助手输出只显示固定摘要，不显示冻结正文、票据正文或秘密值。

### 3.3 一次性 secret reveal

- `secret_metadata_list` 永不返回明文；`secret_reveal` 只能针对 CP 已登记的引用，禁止把文件路径、环境变量值、任意 URL 或自定义 JSON 当作秘密来源。
- `secret_reveal` 成功后只签发短 TTL、单 Token 绑定的 `revealId`。明文只在 `secret_reveal_consume` 的一次成功消费中出现，消费即失效；重复消费、过期消费、主体变化和 Token 吊销统一 403。
- 明文不得写入数据库、审批票据 `result`、任务结果、告警、审计正文、普通 MCP 响应、日志、错误堆栈、缓存或前端持久化状态。审计只记录引用 ID、版本摘要、审批/确认结果和固定结果码。
- reveal 失败不返回值，也不泄露「不存在」「无权限」「版本不符」之间的差异；未配置安全密钥或隔离数据面时该能力保持关闭。

## 4. 输出投影与固定错误

所有普通 MCP 输出都经过资源域投影：

- config/file 文本、结构化字段、diff、版本说明和校验信息中的常见凭据统一使用 `[REDACTED]`；返回 `redacted=true` 和原始大小，不承诺语法可回写。
- plugin 只返回制品/插件标识、版本、摘要、状态、目录相对名和可用性；不返回工作目录、启动命令、环境、加载堆栈或插件配置明文。
- secret 只允许 metadata 或一次性 reveal 消费返回值；任何普通列表、聚合、审计、任务、告警和错误响应均不得包含明文。
- 失败不透传底层 Worker、数据库、文件系统或探针异常；MCP 策略拒绝继续返回 HTTP 200 + `result.isError=true`，HTTP 层鉴权失败保持既有 401/403。

统一错误码：`400 INVALID_REQUEST`、`401 UNAUTHORIZED`、`403 FORBIDDEN`、`403 TICKET_INVALID`、`409 CAS_CONFLICT`、`409 APPROVAL_REQUIRED`（仅受理层可见）、`413 PAYLOAD_TOO_LARGE`、`422 PATH_NOT_ALLOWED`、`422 CONTENT_REDACTED`、`503 APPROVAL_UNAVAILABLE` 或固定 `INTERNAL_ERROR`。错误正文不得推断资源存在性或泄露内部路径。

## 5. 验收标准与边界

### 5.1 必须通过的门禁

1. 四类资源的 action、capability、resource、风险级别、审批模式和输出分类均在 catalog 登记；RBAC 与 Agent Token scope 反向映射有允许/拒绝测试，V1 Token 不因新增能力增权。
2. config/file/plugin 的写入、重命名、权限改变、删除、回滚和制品替换分别覆盖成功、CAS 冲突、路径越界、目标漂移、重复幂等和中断恢复；冲突与拒绝路径均证明零副作用。
3. 开发模式直执与生产模式待审/驳回/撤回/过期逐项验证；开发模式仍执行能力、scope、CAS、精确确认与审计，审批服务缺失时生产失败关闭。
4. `file_issue_transfer_ticket` 继续满足 FR-397 的五分钟一次性票据、Token/实例/方向/路径绑定和消费时重验；额外 query 或客户端伪造实例/路径不能改变授权上下文。
5. `secret_metadata_list` 不出现明文；`secret_reveal` 必须经过审批/确认（开发模式仅跳过出票），`secret_reveal_consume` 只能由原 Token 成功一次，重复/过期/越权均失败；明文不落任何普通持久化或日志面。
6. 真实隔离环境至少完成配置读写/回滚、文件票据、插件部署/切换/删除和 secret metadata/reveal 的正负例；证据只保存版本、摘要、固定结果码和门禁结论，不保存正文、票据或明文。

### 5.2 明确不在本 FR 的范围

- 不实现 GitOps 工作区、发布看板、整版配置/制品发布、漂移收敛、回退编排或其审批语义；这些仍由 FR-602～FR-610 的既有规格负责。
- 不开放任意节点绝对路径、任意 Shell/控制台命令、原始探针执行、数据库写入、用户/组/RBAC/Agent Token 管理或密钥库导出。
- 不把遮盖文本当作原文备份，不承诺任意格式秘密识别，不因开发模式而放宽生产数据面或三进程边界。
- 本文的 action 名称、能力和接口在代码落地前是开发契约；未有实现与回归证据的条目不得在 PRD 标为已交付，也不得据此宣称线上部署或生产验收完成。
