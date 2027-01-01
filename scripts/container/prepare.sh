#!/usr/bin/env bash
# 产出独立、最小的镜像上下文，不向 Docker 发送源码、认证配置或本地数据。
set -euo pipefail
dest=${1:?需要空的临时上下文目录}
arch=${2:?需要 Linux 架构}
version=${3:?需要版本}
mode=${4:?需要 ci 或 release}
[[ $mode == ci || $mode == release ]]
[[ $arch == amd64 || $arch == arm64 ]]
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-dev\+g[0-9a-f]+)?$ ]]
[[ $(go env GOHOSTOS) == linux && $(go env GOHOSTARCH) == "$arch" ]]
test -s internal/controlplane/embed/dist/index.html
mkdir "$dest"
mkdir "$dest/configs"
cp configs/{control-plane,worker}.yml "$dest/configs/"
cp Dockerfile.{control-plane,worker,jm} "$dest/"
unset MCBOT_URL MCBOT_SHA256
sh scripts/container/mcbot.sh "$arch" "$dest/mcbot"
export CGO_ENABLED=0 GOOS=linux GOARCH="$arch"
if [[ $mode == release ]]; then
    test -s internal/worker/embed/cfr/cfr.jar
    test -s internal/controlplane/embed/client-updater/wedge.jar
    test -s internal/controlplane/embed/client-updater/updater-core.jar
    install -m 0755 "dist/jm-linux-$arch" "$dest/jm"
    if [[ $arch == amd64 ]]; then
        for role in worker control-plane; do
            install -m 0755 "dist/$role-linux-$arch" "$dest/$role"
        done
        exit 0
    fi
    # ARM64 面板和 x64 正式面板提供相同的双平台节点与救援工具下载。
    for role in worker jmctl; do
        embedded="internal/controlplane/embed/$role"
        install -m 0755 dist/"$role"-{linux-amd64,windows-amd64.exe} "$embedded/"
        go run ./scripts/embed-worker-manifest.go --dir "$embedded" --version "$version" --prefix "$role"
    done
    targets=(worker control-plane)
else
    targets=(jm worker control-plane)
fi
for role in "${targets[@]}"; do
    go build -trimpath -ldflags "-s -w -X github.com/wcpe/JianManager/internal/version.Version=$version" \
        -o "$dest/$role" "./apps/$role"
done
