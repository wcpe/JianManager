.PHONY: build build-cp build-worker build-jmctl build-jmagent build-web dev-cp dev-web lint vet test test-plain test-real-cfr e2e e2e-real-probe e2e-real-vl clean proto embed-web embed-install-scripts embed-cfr embed-client-updater embed-worker clear-worker-embed gen-licenses docker dist dist-bin dist-full dist-slim dist-all dist-bin-full dist-bin-slim dist-jm dist-jm-npm dist-jmctl dist-jmctl-full dist-prep

# Windows 原生终端（PowerShell/cmd）下 GNU make 默认用 cmd.exe 执行 recipe，而本文件 recipe
# 全为 POSIX 命令（mkdir -p / cp -r / sed …），cmd 下会报「命令语法不正确」。检测到
# Git for Windows 的 sh 则强制启用（8.3 短路径 PROGRA~1 避开空格路径坑）；git-bash 内运行不受影响。
# 同时把 Git 的 usr/bin 前置进 PATH：npm 等 sh 包装脚本的 `#!/usr/bin/env bash` 才会命中
# git-bash，而非 PATH 上 system32 的 WSL bash（后者按 WSL 路径体系找不到脚本，报 No such file）。
ifeq ($(OS),Windows_NT)
ifneq ($(wildcard C:/PROGRA~1/Git/usr/bin/sh.exe),)
SHELL := C:/PROGRA~1/Git/usr/bin/sh.exe
export PATH := C:/PROGRA~1/Git/usr/bin;$(PATH)
endif
endif

# 构建所有（含前端嵌入）。gen-licenses 先行，确保许可清单与即将打包的前端一致。
# embed-install-scripts 同步一键安装脚本内嵌副本（FR-080），保持与 canonical scripts/ 一致。
build: gen-licenses build-web embed-web embed-install-scripts build-cp build-worker

# 构建 Control Plane（含嵌入前端）
build-cp:
	go build -o bin/control-plane.exe ./apps/control-plane

# 构建 Worker Node
build-worker:
	go build -o bin/worker.exe ./apps/worker

# 构建 jmctl 紧急控制台 CLI（独立轻量二进制，仅链 daemon 帧协议包，~3.6MB，FR-184/ADR-041）
build-jmctl:
	go build -o bin/jmctl.exe ./apps/jmctl

# 构建 jm 命令行客户端。
#
# 目录与产物都已统一为 `jm`。`jmagent.exe` 是**兼容别名**，保留一个版本周期后删除
# （删除时同时移除这里的第二行与 build-jmagent 目标）。
build-jm:
	go build -o bin/jm.exe ./apps/jm
	go build -o bin/jmagent.exe ./apps/jm

# 过渡别名：既有文档/脚本仍可能写 make build-jmagent。
build-jmagent: build-jm

# 构建前端（FR-283：pnpm workspace，主应用在 apps/control-plane-web）
build-web:
	pnpm --filter control-plane-web build

# 扫描三源依赖与许可证，生成 apps/control-plane-web/public/licenses.json（FR-135，开源许可页 /licenses 数据源）。
# 需 pnpm install 已完成；Go 侧需 go-licenses（go install github.com/google/go-licenses@latest），
# 缺失时回退 go list 启发式（见脚本）。输出确定性（按来源+包名排序、不含时间戳），构建期再生、无依赖变更不产生 diff。
gen-licenses:
	node scripts/gen-licenses.mjs

# 将前端构建产物复制到嵌入目录（go:embed 目标目录不变，仅源路径随 FR-283 迁移）。
# dist/ 下的 index.html 与 assets/* 均为构建产物、不入库（目录仅跟踪 .gitignore）；
# 正式 build/dist 必须先跑本目标。清洁克隆未注入时 RegisterStaticRoutes 使用内置占位 HTML。
embed-web:
	mkdir -p internal/controlplane/embed/dist
	cp -r apps/control-plane-web/dist/* internal/controlplane/embed/dist/

# Worker 一键安装脚本（FR-080，见 ADR-020 §2 CP 静态托管）。
#
# **脚本只有一份**：scripts/embed/install-worker.{sh,ps1}，由同目录的 embed.go 直接 go:embed。
# 没有「复制到别处再嵌入」这一步——那样改了真源忘同步会让内嵌的悄悄变成旧版。
# 本目标保留为空，只是为了不让 `make build` / `make dist-prep` 的依赖链断掉。
embed-install-scripts:
	@echo "embed-install-scripts: 无需操作（脚本与嵌入同目录，只有一份）"

# 构建客户端 OTA 更新器两件套 jar 并注入 CP 内嵌目录（FR-107 运营方接入指引，可选）。
# 需 client-updater 可构建（toolchain 解析 Java 8）。不跑此目标时 CP 不捆绑更新器 jar，
# 接入指引页下载按钮显示「未内嵌」，不影响其它构建。
embed-client-updater:
	cd client-updater && ./gradlew :wedge:jar :updater-core:jar
	mkdir -p internal/controlplane/embed/client-updater
	cp client-updater/wedge/build/libs/wedge-*.jar internal/controlplane/embed/client-updater/wedge.jar || { echo "错误：客户端更新器楔子 jar 构建产物缺失" >&2; exit 1; }
	cp client-updater/updater-core/build/libs/updater-core-*.jar internal/controlplane/embed/client-updater/updater-core.jar || { echo "错误：客户端 updater-core jar 构建产物缺失" >&2; exit 1; }
	bash scripts/verify-client-updater-embed.sh internal/controlplane/embed/client-updater/wedge.jar internal/controlplane/embed/client-updater/updater-core.jar

# 下载并校验 CFR 反编译器 jar 注入 Worker 内嵌目录（FR-075 反编译，可选；#14）。
# 内容靠 SHA-256 pin 校验（不信传输通道，只信内容指纹）；版本/指纹与 decompiler/cfr.go 常量一致。
# 不跑此目标时 Worker 不捆绑 CFR，首次反编译回退到数据根缓存 / 按需下载（联网）。
embed-cfr:
	mkdir -p internal/worker/embed/cfr
	curl -fsSL --retry 3 --connect-timeout 15 --max-time 60 -o internal/worker/embed/cfr/cfr.jar https://repo1.maven.org/maven2/org/benf/cfr/0.152/cfr-0.152.jar
	echo "f686e8f3ded377d7bc87d216a90e9e9512df4156e75b06c655a16648ae8765b2  internal/worker/embed/cfr/cfr.jar" | sha256sum -c -

# ── 发布产物交叉编译（windows+linux，对齐 .github/workflows/release.yml build job）──
# 纯 Go（SQLite 用 glebarez 纯 Go 驱动、无 CGO）+ CGO_ENABLED=0，任意宿主（含 Windows）可交叉编译全平台产物。
# 命名与版本注入与 CI 同式：dist/<组件>-<os>-<arch>[.exe]，-X internal/version.Version（ADR-036）。
# 版本真值由 Git tag 派生，与发布流水线共用同一实现（scripts/release-metadata.mjs）：
# 在 tag 上出裸 X.Y.Z，tag 之后的开发态出 X.Y.Z-dev+g<sha>。构建脚本自己再算一套版本
# 就是漂移的入口，故这里只调那一个脚本，不另写规则。可覆盖：make dist VERSION=1.0.0。
# ServerProbe 不再作为 CP 内嵌物；版本库运行时从来源同步并落既有 CAS，Worker 从 CP 本地拉取。
# client-updater 内嵌物另见 embed-client-updater。
VERSION ?= $(shell node scripts/release-metadata.mjs --print-version)
DIST_LDFLAGS = -s -w -X github.com/wcpe/JianManager/internal/version.Version=$(VERSION)

# 交叉编译两平台 Worker 并注入 CP 内嵌目录（FR-278/ADR-062）：CP 随身自带与自身版本一致的
# Worker，一键安装/节点升级不出网。产物与 manifest 不入库（目录 .gitignore 占位）；
# 不跑此目标时 CP 不内嵌 Worker，worker-assets 回退 缓存/远程 链路，不影响其它构建。
embed-worker:
	mkdir -p internal/controlplane/embed/worker
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(DIST_LDFLAGS)" -o internal/controlplane/embed/worker/worker-windows-amd64.exe ./apps/worker
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(DIST_LDFLAGS)" -o internal/controlplane/embed/worker/worker-linux-amd64 ./apps/worker
	go run ./scripts/embed-worker-manifest.go --dir internal/controlplane/embed/worker --version $(VERSION)

# 清除 CP 内嵌 Worker 字节（仅留 .gitignore），供 slim 档构建。go:embed 空目录仍可编译，运行时降级「未内嵌」。
clear-worker-embed:
	@mkdir -p internal/controlplane/embed/worker
	@find internal/controlplane/embed/worker -type f ! -name '.gitignore' -delete 2>/dev/null || true
	@test -f internal/controlplane/embed/worker/.gitignore || printf '%s\n' '*' '!.gitignore' > internal/controlplane/embed/worker/.gitignore

# 交叉编译 linux/windows amd64 的 jmctl 并注入 CP 内嵌目录：install-worker 分发与
# Worker 升级同步从 /downloads/jmctl-* 拉取，不依赖 GitHub。产物与 manifest 不入库；
# 不跑此目标时 CP 不内嵌 jmctl，下载端点返回 503，Worker 侧跳过 jmctl 同步。
embed-jmctl:
	mkdir -p internal/controlplane/embed/jmctl
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(DIST_LDFLAGS)" -o internal/controlplane/embed/jmctl/jmctl-linux-amd64 ./apps/jmctl
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(DIST_LDFLAGS)" -o internal/controlplane/embed/jmctl/jmctl-windows-amd64.exe ./apps/jmctl
	go run ./scripts/embed-worker-manifest.go --dir internal/controlplane/embed/jmctl --version $(VERSION) --prefix jmctl

# 两档共用的前端等内嵌（不含 Worker 内嵌）。
dist-prep: gen-licenses build-web embed-web embed-install-scripts embed-jmctl

# dist 默认 = 完整版（兼容旧习惯）：CP 内嵌双平台 Worker。
dist: dist-full

# 完整版：~100MB+ CP，节点安装/升级可优先从 CP 内嵌物化，无需外网拉 Worker。
dist-full: dist-prep embed-worker dist-bin-full

# 精简版：CP 不内嵌 Worker（体积约减 40MB+）；Worker 走独立产物或本机已有文件/镜像。
dist-slim: dist-prep clear-worker-embed dist-bin-slim

# 一次产出 full + slim CP 与独立 worker（先 full 再 slim，避免 embed 目录互相污染）。
dist-all: dist-full dist-slim dist-jm dist-jmctl dist-jmctl-full

# 完整版二进制命名（ADR-036）：control-plane / worker × linux|windows amd64。
dist-bin-full:
	mkdir -p dist
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(DIST_LDFLAGS)" -o dist/control-plane-windows-amd64.exe ./apps/control-plane
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(DIST_LDFLAGS)" -o dist/worker-windows-amd64.exe ./apps/worker
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(DIST_LDFLAGS)" -o dist/control-plane-linux-amd64 ./apps/control-plane
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(DIST_LDFLAGS)" -o dist/worker-linux-amd64 ./apps/worker

# 精简版仅多出 control-plane-slim-*；独立 worker 与 full 共用命名（同一 worker 二进制）。
# 若已跑过 dist-full，worker 已在 dist/；此处仍重编 worker 以支持「只 make dist-slim」。
dist-bin-slim:
	mkdir -p dist
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(DIST_LDFLAGS)" -o dist/control-plane-slim-windows-amd64.exe ./apps/control-plane
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(DIST_LDFLAGS)" -o dist/worker-windows-amd64.exe ./apps/worker
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(DIST_LDFLAGS)" -o dist/control-plane-slim-linux-amd64 ./apps/control-plane
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(DIST_LDFLAGS)" -o dist/worker-linux-amd64 ./apps/worker

# 兼容旧目标名：dist-bin = 完整版四件套。
dist-bin: dist-bin-full

# 客户端 `jm` 的三平台发行物（FR-564）。
#
# 与 CP/Worker 分开命名（不带 slim/full）：客户端是独立演进的人类侧工具，
# 同一个二进制即可对任意 CP 实例工作，不随服务端形态分叉。
# darwin 一并出：macOS 是 `jm` 的主要使用环境之一（钥匙串实现见 internal/platform/keyring）。
dist-jm:
	mkdir -p dist
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(DIST_LDFLAGS)" -o dist/jm-windows-amd64.exe ./apps/jm
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(DIST_LDFLAGS)" -o dist/jm-linux-amd64 ./apps/jm
	GOOS=darwin GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(DIST_LDFLAGS)" -o dist/jm-darwin-amd64 ./apps/jm
	GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "$(DIST_LDFLAGS)" -o dist/jm-darwin-arm64 ./apps/jm
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "$(DIST_LDFLAGS)" -o dist/jm-linux-arm64 ./apps/jm

# 生成 npm 分发包目录（主包 + 5 个平台分包）到 .tmp/jm-npm-build/（FR-567）。
# 依赖 dist-jm 的产物；加 PUBLISH=1 才会真正推送到 npm。
dist-jm-npm: dist-jm
	node packages/jm-npm/scripts/build-npm-packages.js $(if $(PUBLISH),--publish,)

# 紧急控制台 CLI jmctl 的发行物（FR-184 / ADR-041）。
#
# 单独发布而不并入 CP：它的用途正是 CP 与 Worker 全挂时的本机救援，
# 此时无法指望 CP 自身携带这个工具。ADR-041 原文即写明「纳入 release 矩阵
# 可后续增量」，这里兑现该条。
#
# 只出 linux/windows amd64：jmctl 走 Unix socket / 命名管道直连本机 daemon，
# 实际部署只有这两类主机。
dist-jmctl:
	mkdir -p dist
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(DIST_LDFLAGS)" -o dist/jmctl-windows-amd64.exe ./apps/jmctl
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(DIST_LDFLAGS)" -o dist/jmctl-linux-amd64 ./apps/jmctl

# 从同版 CP、Worker、轻量 jmctl 生成两个平台的 full 单文件、归档和在线 manifest.json。
dist-jmctl-full: dist-full dist-jmctl
	go run ./scripts/jmctl-package -dist dist -version "$(VERSION)" -os all

# 开发模式启动 Control Plane
dev-cp:
	go run ./apps/control-plane --dev

# 开发模式启动前端
dev-web:
	pnpm --filter control-plane-web dev

# Go 静态分析
vet:
	go vet ./...

# Go lint
lint:
	golangci-lint run

# Go 测试（竞态检测）
#
# 注意：`internal/controlplane/router` 包在 `-race` 下必然超时（实测非 race 全包 316s，
# race 插桩约放大 10 倍 → 约 53 分钟，远超 go test 默认 10m 上限；主因是该包 837 处
# setupTestRouter*/setupTestDB 调用点、每次 AutoMigrate 115 个模型，属既有规模问题）。
# 故门禁经 scripts/go-test-race.sh 分两组跑：常规包用默认时限、router 包单独放宽
# （RACE_TIMEOUT，默认 60m）。直接 `go test -race ./...` 会在该包上失败。
test:
	scripts/go-test-race.sh all

# Go 测试（非 race 全量）
#
# release 门禁用的 `go test ./...` 没有显式时限；实测 `internal/controlplane/router` 在 Windows
# 真机**单独**跑 480–520s，已逼近 go test 默认 10m 上限，与其它重包并行时直接包级超时
# （`panic: test timed out after 10m0s`——超时会把该包里真正的用例失败一并掩盖）。
# 故此处与 race 门禁同口径分组：core 用默认时限、router 单独放宽（ROUTER_TIMEOUT，默认 25m）。
test-plain:
	scripts/go-test.sh all

# 依赖准备与测试分离。用 make embed-cfr 预置，或传入已有的 JAR。
# 专用入口必须验证制品摘要和真实 JDK，不允许因网络波动跳过。
test-real-cfr: export JM_TEST_CFR_JAR := $(if $(strip $(JM_TEST_CFR_JAR)),$(JM_TEST_CFR_JAR),$(CURDIR)/internal/worker/embed/cfr/cfr.jar)
test-real-cfr:
	go test -count=1 -run '^TestDecompileClass_RealCFR$$' -timeout=3m ./internal/worker/grpc

# E2E 端到端测试（需启动真实 CP + Worker 进程）
e2e:
	go test -tags=e2e -run TestE2E ./internal/e2e/ -v -count=1 -timeout 20m

e2e-real-probe: export MCV_E2E_REQUIRE_PROBE := 1
e2e-real-probe:
	go test -tags=e2e -run '^TestE2E_ProbeManagedRealProbe$$' ./internal/e2e/ -v -count=1 -timeout 20m

# 用 JM_E2E_VL_BINARY 指向仓库已批准版本的本地 VictoriaLogs，不下载生产资产。
e2e-real-vl: export JM_E2E_REQUIRE_VL := 1
e2e-real-vl:
	go test -tags=e2e -run '^TestE2E_RealVictoriaLogs$$' ./internal/e2e/ -v -count=1 -timeout 20m

# Go 测试覆盖率（router 包同样需放宽时限，见 test 目标说明）
test-cover:
	RACE_TIMEOUT=60m scripts/go-test-race.sh all

# 前端类型检查 + lint
lint-web:
	cd apps/control-plane-web && npx tsc --noEmit && pnpm lint

# 生成 protobuf 代码（module 选项确保按 go_package 写入 proto/workerpb，而非嵌套 github.com 目录）
proto:
	protoc --go_out=. --go_opt=module=github.com/wcpe/JianManager \
		--go-grpc_out=. --go-grpc_opt=module=github.com/wcpe/JianManager \
		proto/worker.proto proto/artifact_cache.proto

# Docker 构建
docker:
	docker compose build

docker-up:
	docker compose up -d

docker-down:
	docker compose down

# 清理
clean:
	rm -rf bin/ dist/ apps/control-plane-web/dist/ apps/ui-museum/dist/ data/ internal/controlplane/embed/dist/

# 安装前端依赖
install:
	go mod tidy
	pnpm install
