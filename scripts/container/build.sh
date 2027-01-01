#!/usr/bin/env bash
# 在本机架构封装本次构建的文件，版本和来源记录为 OCI 标签。
set -euo pipefail
context=${1:?需要镜像上下文}
arch=${2:?需要架构}
version=${3:?需要版本}
commit=${4:?需要提交}
[[ $arch == amd64 || $arch == arm64 ]]
[[ $commit =~ ^[0-9a-f]{40}$ ]]
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-dev\+g[0-9a-f]+)?$ ]]
epoch=$(git show -s --format=%ct "$commit")
[[ $epoch =~ ^[0-9]+$ ]]
for role in jm worker control-plane; do
    tag="jianmanager-$role:$commit-$arch"
    files=("$role")
    if [[ $role != jm ]]; then files+=("configs/$role.yml"); fi
    if [[ $role == worker ]]; then files+=(mcbot); fi
    payload=$(cd "$context" && sha256sum "${files[@]}" | sha256sum | cut -d' ' -f1)
    # 归档只含本机平台，避免发布时把构建器的附属证明误作额外架构。
    docker build --platform "linux/$arch" --provenance=false --build-arg JM_PAYLOAD=prepared \
        --build-arg "SOURCE_DATE_EPOCH=$epoch" \
        --label org.opencontainers.image.source=https://github.com/wcpe/JianManager \
        --label "org.opencontainers.image.version=$version" \
        --label "org.opencontainers.image.revision=$commit" \
        --label "io.jianmanager.payload.sha256=$payload" \
        --label "org.opencontainers.image.title=jianmanager-$role" \
        -t "$tag" -f "$context/Dockerfile.$role" "$context"
    test "$(docker image inspect "$tag" --format '{{.Os}}/{{.Architecture}}')" = "linux/$arch"
done
