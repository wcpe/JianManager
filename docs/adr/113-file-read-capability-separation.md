# ADR-113：文件内容读取能力独立于实例元数据读取

日期：2026-12-07
状态：已接受

## 背景

ADR-080 建立的 V2 能力模型把文件/配置只读工具归入 `instance.read`。面板 HTTP 权限却早把实例元数据读取（`instance.read`）与文件内容读取（`file.read`）分成两个权限节点。助手或 OAuth 连接器经 MCP 复用该能力模型时，只持 `instance.read` 的用户可以读取其在面板中无权读取的文件内容。

## 决策

新增独立 V2 能力 `file.read`，覆盖文件列表、可读性探测、文本读取、版本、差异、配置读取与插件清单。`instance.read` 只保留实例元数据语义，不再隐含文件内容读取权。既有写类能力 `instance.content` 与 `instance.configure` 不变。

## 后果

- 助手、OAuth 连接器与手工签发的 V2 Agent Token 使用同一条 RBAC 降权映射，权限语义与面板一致。
- 既存只持 `instance.read` 的 V2 Token 会失去文件内容工具可见性；这是有意的安全收紧。需要文件读取的 Token 必须重新签发或补授 `file.read`。
- 新增能力时必须同步能力目录、RBAC 反映射、MCP 工具矩阵测试与本 ADR 指向的规格。
