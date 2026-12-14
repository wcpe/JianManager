# 服务端制品版本接口契约 · FR-589

管理接口前缀 `/api/v1`，要求 `IsPlatformAdmin`。沿用资产上传接口。登记不接收文件路径和远程地址。时间类型为 RFC3339 字符串。

| 方法与路径 | 请求 | 成功响应 |
|---|---|---|
| GET `/artifact-catalog` | 可选查询 `type`、`keyword`、`state`、`page`、`pageSize` | 200 `{items: Entry[], total: number, page: number, pageSize: number}` |
| POST `/artifact-catalog` | `Register` | 首次 201 `Entry`，同内容重试 200 `Entry` |
| GET `/artifact-catalog/assets/:id` | 路径为资产 ID，无正文 | 200 `{assetId: number, versions: Entry[], references: References}` |
| DELETE `/assets/:id` | 已有删除接口及权限，无新增参数 | 沿用成功契约，存在登记引用时沿用资产占用错误，增加可识别的原因 |

- `Register` 含 `assetId: number`、`type: 'core'|'plugin'`、`packageKey: string`、`sourceKey: string`、`version: string`、`sha256: string`。两个键为小写字母数字起始，可带点、横线、下划线，各 1～64 字符。版本 1～128 个可打印 ASCII 字符，禁止首尾空白，按区分大小写的原文标识。摘要为 64 位十六进制，统一转小写。
- `Entry` 在 Register 上增加 `id: number|null`、`assetName: string`、`filename: string`、`size: number`、`state: 'pending'|'registered'|'unavailable'`、`referenceCount: number`、`createdAt: string`。未整理项 `id` 为 null，未知身份留空。查询按类型、包名、来源、版本或原资产名过滤。页码从 1 起，默认每页 20，最多 100，排序需稳定。
- `References` 为 `{legacyRefCount: number, currentBindings: number, rollbackBindings: number, catalogVersions: number}`，分项含义各自独立，避免把同一关系重复解读为多台实例。状态、引用、摘要可追溯，列表不返回内部路径及来源凭证。
- 错误体 `{error: string, message?: string}`。401 平台未登录，403 `FORBIDDEN`，400 `INVALID_REQUEST`，404 `ASSET_NOT_FOUND`，409 `VERSION_CONFLICT` 或既有资产占用错误，422 `ASSET_TYPE_MISMATCH`、`ASSET_UNAVAILABLE` 或 `CHECKSUM_MISMATCH`，500 `INTERNAL_ERROR`。缺失字节、状态异常和不支持的后端需明确拒绝登记。