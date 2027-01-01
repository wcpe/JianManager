# 命令行与容器分发

> FR-627 · 已实现，待注册表和正式发布验收 · [ADR-126](../../adr/126-cli-distribution.md) · [发布核对](release.md)

## 用户目标

在操作机上单独安装 `jm`、`jmctl` 或两者，升级时不影响本机服务、已登录账号和其他部署。提供 npmjs.org、GitHub Packages 和预构建镜像入口，保留直接下载和本地构建。

## 范围和接口

| 入口 | 支持范围 | 操作边界 |
|---|---|---|
| 原生 `jm` | Windows x64，Linux 和 macOS 的 x64、arm64 | 连接已有面板，保留 `jmagent` 兼容入口 |
| 原生 `jmctl` | Windows 和 Linux x64 轻量版 | 本机部署、服务管理和应急。full 继续单独分发 |
| 用户安装脚本 | `install-cli.sh`、`install-cli.ps1` | 默认选择 jm，也可选择 jmctl 或 both。仅修改当前用户的命令目录和 PATH，可显式关闭 PATH 更新 |
| 独立升级 | `jm self-update`、`jmctl self-update` | 支持检查、锁定版本和本地来源。只处理同目录匹配安装记录的原生命令 |
| npm | 两个 `@wcpe` 主包及七个平台包 | 以 optionalDependencies 选择同版二进制，升级交给包管理器 |
| GHCR | control-plane、worker、jm，Linux amd64 和 arm64 | 服务与远程 CLI 可单独使用。容器内无法代替宿主机 jmctl 管理系统服务 |

## 边界和恢复

- 下载前先固定正式版本，按同一 Release 的 `checksums.txt` 校验目标 SHA-256。安装脚本使用用户目录，独立收据只保存版本和摘要。拒绝错误平台、损坏文件、非本工具管理的目标及部署入口。遇到占用、残留锁或文件变动时保留操作证据，不盲目覆盖。
- `jmctl install` 部署目录、节点版本目录、`jmctl upgrade` 及其停机事务继续按 [FR-621](../jmctl-local-management/spec.md) 执行。与部署目录的用户 PATH 设置使用独立标记，不能替换其配置。多套安装使用明确路径选择。
- GitHub Release、npm 包和镜像共用标签版本。各通道单独核对发行内容和授权。PR 与普通分支不获得发布权限。历史版本不自动补发。

正式发布写入前需检查远端标签仍指向已验收的提交。平台包须匹配轻量 CLI 的完整版本，全部平台包取得对应注册表的有效回执后才能发布主包。最新镜像标签按角色更新并在结束时复核，遇到中途版本变化不得报告全部成功。

## 验收

1. Windows PowerShell 与 Linux shell 在隔离目录进行首次安装、重复安装、无 PATH 安装、同机两工具共存和升级。核对路径带空格、摘要和版本错误、清单缺项、拒绝降级、占用和失败保留。
2. 运行真实双版本命令，验证只检查不写入、升级后的版本与收据、受管入口拒绝。验证与部署安装器双向争用 `%LOCALAPPDATA%\JianManager\.jianmanager.path.lock` 时，竞争方不更改 PATH 或删除持有方的锁。验证释放后重试、写入异常释放和 `-NoPath` 绕过用户锁。
3. 生成九个包，验证作用域、版本、平台、仓库链接、可执行权限、文件清单与本地安装。自动测试不得发布。发布配置使用最小权限，不允许长期 npm 令牌回退。
4. 两种 Linux 架构校验各镜像版本、面板和运行时。免构建 Compose 使用发布名，用户自建仍可用原 Compose。
5. 仅在另行授权的正式发布后确认公网可安装性、OIDC 来源证明、GitHub Packages 可见性及镜像索引。未执行发布时只记录本地与 CI 证据。
