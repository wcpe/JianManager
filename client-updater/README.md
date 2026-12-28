# JianManager 客户端更新器

运营接入与验收见 [客户端分发与更新器](../docs/wiki/distribution.md)。频道提供接入指引、拉取密钥和更新器核心版本选择。

## 两个构建产物

- `wedge` 是启动器加载的 Java agent。把 `wedge.jar` 和对应频道的 `jm-updater.json` 放在游戏目录的 `jm-updater/` 下。首次启动由楔子从配置的 API 端点获取核心。
- `updater-core` 读取最新清单，核对文件 SHA-256 并处理文件同步。传输与鉴权使用 HTTPS 和拉取密钥。核心独立归档和切换，具体变更见 [ADR-054](../docs/adr/054-updater-arch-simplification.md)。

更新异常时可能继续启动游戏。验证时同时核对更新日志、频道请求和实际文件。不要将含拉取密钥的配置提交到仓库。

## 独立构建

在仓库根目录执行以下命令。Windows 使用 `.\gradlew.bat` 替换 `./gradlew`。

```bash
cd client-updater
./gradlew :wedge:jar :updater-core:jar
./gradlew test
```

两个子项目以 Java 8 为目标，产物在各自的 `build/libs/`。在仓库根目录用 `make embed-client-updater` 准备面板内嵌资源。具体构建逻辑见 [wedge](wedge/build.gradle.kts) 与 [updater-core](updater-core/build.gradle.kts)。
