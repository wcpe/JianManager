# 实施计划 — FR-078 Docker 容器化实例运行 + 镜像管理 + 端口映射

> 关联 FR: FR-078 | 优先级: P1 | 状态: 已实现待发版 | 关联 ADR: ADR-019（依赖 ADR-003/008/010、FR-005/032）

## 背景

`IProcessCommand` 已支持 direct/daemon 两种本机进程启动方式，但 `docker` 一直是占位（`internal/worker/process/docker.go` 全返回 `ErrNotImplemented`）。本 FR 真实现 docker 模式：Worker 经本机 Docker Engine API 管理容器化游戏服，补齐镜像管理与端口映射，并把容器化实例纳入既有状态机/终端/日志/监控/备份通路。

## 设计要点（详见 ADR-019）

- 实例登记在创建目录前按 UUID 占用登记名额，日志与配置完成后释放。删除与同一实例的任一登记互斥。实例删除按 UUID 保留操作权，复核目录和实例状态后才允许回收残留进程。清理工作目录成功后再移除登记。首次启动失败或明确取消会刷新终态清单，未确认启动结果的实例继续保留过渡态。
- 容器运行记录的发布、退出清理与目录快照读取使用相同的节点锁。读完磁盘记录后释放锁再访问守护进程，避免正常退出时将刚删除的回执判为身份冲突。Docker 操作明确结束后在发出状态通知前等待清单写入完成，最多等待 3 秒。超时保留真实执行结果并记录警告。
- 清单写入只读取当前容器代次的 PID 缓存。心跳在管理器锁外刷新 PID，容器换代后丢弃旧读数。引擎清单缺失或查询失败时保留未知状态。面板批量取证传递 RPC 取消信号，每批只读一次引擎清单，按原运行记录和节点标签归并证据。识别改名容器时优先核对完整 ID，其他 ID 必须具备一致的受管、节点、实例标签。单独的名称匹配或证据矛盾返回未知。仅对需要补充核对的运行记录逐项查询，复查引擎身份后再返回。
- 旧代运行记录按完整容器 ID 取证，核对节点、端点、守护进程和实例标签。启动、删除和世界备份读取有数量上限的完整清单，检查同名、改名、相同实例及工作目录上下级挂载。停机与导入同时核对托管根目录、清单中指定的外部工作目录以及能解析的目录链接。普通进程和守护进程的世界备份也核对手工启动的容器挂载。内存登记丢失仍须在删除目录前复核。自动清理只处理已绑定节点上归属明确、已退出且未被重新登记的原容器 ID，禁止凭名称强制删除。
- 强停及确认容器已不存在时重新核实引擎。身份不明保留运行记录，心跳取证缺失时由面板按宽限策略复核。仅在没有节点绑定、运行回执或旧部署证据时，快照可为已停止或失败且无 PID 的 Docker 实例写入 `dockerNeverStarted`。缺少该标记的历史快照继续要求首次确认。

- Worker 经本机 Docker 守护进程（`github.com/moby/moby/client`，FromEnv 自动发现，宿主 Engine API 最低 1.40）管理容器。已登记 Docker 实例的节点升级前检查本机 API。启动前复核节点归属、端点和实际守护进程 ID。发令前将联合摘要随容器 ID 记录，确认启动或结果未明时再独立保留绑定，容器删除后仍保留。镜像准备失败、创建失败或确认未启动不会登记新引擎。未绑定的旧清单不得被本代快照覆盖。升级、离线解除托管与导入检查即使只剩绑定也要复核身份。旧节点缺少绑定时，升级须显式核实原守护进程 ID。清单须为单个完整对象，拒绝大小写或转义造成的重复字段、重复实例标识、空条目及未知状态。没有管理记录时，停机预检对本机 1.24 至 1.39 只读获取有限的容器清单，遇到归属线索或证据不完整仍阻止停机。手工拉取与启动前拉取都会等待完整响应流，下载或解包错误反馈给调用方。CP 不直连 Docker，容器/镜像操作经 gRPC 委托 Worker。
- 一个实例 ⇄ 一个容器（命名 `jianmanager-<uuid>`）；`tty=false` + 三路 attach，stdout/stderr 经 `stdcopy` 解复用接终端与日志采集。
- 工作目录（ADR-010 数据根宿主绝对路径）bind-mount 到容器 `/data`；端口经 `PortBindings` 把容器内端口（MC 约定 25565）发布到 FR-032 端口池分配的宿主端口。
- docker 模式不叠 daemon wrapper（隔离由 Docker 守护进程提供）；JDK 随镜像提供，不注入宿主 JAVA_HOME。

## 任务拆解

### 1. ADR 与规格
- [x] 新增 `docs/adr/019-docker-containerized-instances.md`。
- [x] PRD FR-078 状态翻 `🔨 in-progress`。
- [x] 本 spec（impl.md + api.md）。

### 2. dockerStrategy 真实现（worker）
- [x] `go get github.com/moby/moby/client` 与 `github.com/moby/moby/api`，`go mod tidy`。
- [x] `process/docker.go`：create/start/stop/kill/exec 经 Docker SDK；缺镜像自动拉取（`ensureImage`）。
- [x] `CommandSpec` 加 `Image`/`PortMappings`；`Instance` 加同字段；`Manager.SetDockerConfig` 透传；`newStrategy` 路由 docker → `dockerStrategy`。
- [x] 容器输出经 `stdcopy.StdCopy` 解复用路由到 `onOutput`；stdin 经 attach 写入。
- [x] 容器退出经 `ContainerWait` 异步监听，崩溃触发指数退避重启（复用 `backoffDelay`）。
- [x] `GetPID` 经 `ContainerInspect` 取宿主侧容器主进程 PID。
- [x] 注入式 Docker 客户端工厂 + fake 客户端单测（生命周期/端口/输出/停止/PID）。

### 3. 镜像管理（proto + worker + CP）
- [x] `proto/worker.proto`：`CreateInstanceRequest` 加 `image`/`port_mappings`；新增 `ListImages`/`PullImage`/`RemoveImage` RPC 与 `ImageInfo`/`PortMapping` message；protoc 重新生成。
- [x] `process/images.go`：`ListDockerImages`/`PullDockerImage`/`RemoveDockerImage`（可注入客户端，fake 单测）。
- [x] `grpc/docker_ops.go`：3 个镜像 RPC handler，Docker 不可用回报 `docker_available=false`。
- [x] `CreateInstance` 把 `image`/`port_mappings` 经 `SetDockerConfig` 存入实例记账。

### 4. CP 接入（模型 + 服务 + 路由 + 前端）
- [x] `model.Instance` 加 `Image`/`ContainerID`（AutoMigrate 自动建列）。
- [x] `service.CreateInstanceRequest` + router 加 `image`；`registerOnWorker` 下发 `image` 与派生 `port_mappings`（`dockerPortMappings`）。
- [x] `service/docker_image.go` + `router/docker_image.go`：节点级镜像列出/拉取/删除端点；wire 进 router.go + main.go。
- [x] 创建实例向导：docker 模式显示镜像输入（必填校验）与 Docker 检测提示，提交下发 image/envVars；i18n 仅加自有键。

### 5. 文档同步与验证
- [x] ARCHITECTURE：进程模型加 docker 策略生命周期、gRPC 加镜像 RPC、instances 表加 image/container_id。
- [x] API.md：POST /instances 加 image、新增镜像管理端点。
- [x] CHANGELOG `[Unreleased]` 追加。
- [x] 真机：dockerStrategy 全生命周期经真 Docker 守护进程跑通（拉镜像→创建[卷挂载+端口映射]→attach→stdin/stdout→停止→清理）+ 镜像管理列出/拉取真机验，门控测试 `-tags docker_integration`（见 `docker_realmachine_test.go`）。一键 Minecraft 真机复验已在 `docs/specs/docker-mc-quick-deploy/spec.md` 记录：itzg 镜像 + `EULA=TRUE` + 空启动命令可建出 RUNNING 容器。

## 完成判据

- [x] `go build ./...` 不 panic + `go vet ./...` + 相关 `go test` 绿；前端 tsc/lint/build 绿。
- [x] 真机：dockerStrategy 经真 Docker 守护进程跑通（alpine 验证容器化链路 + 端口发布 + stdin/stdout + 停删干净 + 镜像管理）；MC 镜像进服真机复验留主控。
