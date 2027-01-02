#!/usr/bin/env bash
# 正式发版才允许写入 GHCR。清单直接引用已在两个原生 runner 上验收过的镜像摘要。
set -euo pipefail
dir=${1:?缺少镜像制品目录}
version=${2:?缺少正式版本}
repo=wcpe/JianManager
[[ ${GITHUB_ACTIONS:-} == true && ${GITHUB_REPOSITORY:-} == "$repo" ]]
[[ ${GITHUB_EVENT_NAME:-} == push || ${GITHUB_EVENT_NAME:-} == workflow_dispatch ]]
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ && ${GITHUB_REF:-} == refs/tags/v"$version" ]]
[[ ${GITHUB_SHA:-} =~ ^[0-9a-f]{40}$ && $(git rev-parse HEAD) == "$GITHUB_SHA" ]]
[[ -n ${GH_TOKEN:-} && -n ${GITHUB_ACTOR:-} ]]
gh api "repos/$repo/releases/tags/v$version" |
    jq -e --arg tag "v$version" '.tag_name == $tag and .draft == false and .prerelease == false' >/dev/null
test "$(gh api "repos/$repo/commits/v$version" --jq .sha)" = "$GITHUB_SHA"

roles=(control-plane worker jm)
platforms=(amd64 arm64)
declare -A configs
for arch in "${platforms[@]}"; do
    test -s "$dir/images-$arch.tar"
    # containerd 的 .Id 可能指向清单，不能将其当作 config.digest。
    verified=$(python3 scripts/container/image-config.py "$dir/images-$arch.tar" "$GITHUB_SHA" "$arch")
    for role in "${roles[@]}"; do
        configs[$role-$arch]=$(jq -er --arg role "$role" '.[$role]' <<<"$verified")
    done
    docker image load --input "$dir/images-$arch.tar"
done
for role in "${roles[@]}"; do
    for arch in "${platforms[@]}"; do
        docker image inspect "jianmanager-$role:$GITHUB_SHA-$arch" |
            jq -e --arg arch "$arch" --arg version "$version" --arg sha "$GITHUB_SHA" --arg role "$role" '
              length == 1 and .[0].Os == "linux" and .[0].Architecture == $arch and
              (.[0].Config.Labels | ."org.opencontainers.image.source" == "https://github.com/wcpe/JianManager" and
               ."org.opencontainers.image.revision" == $sha and ."org.opencontainers.image.version" == $version and
               ."org.opencontainers.image.title" == ("jianmanager-" + $role))' >/dev/null
    done
done

export DOCKER_CONFIG
DOCKER_CONFIG=$(mktemp -d)
trap 'rm -f "$DOCKER_CONFIG/config.json"' EXIT
printf '%s' "$GH_TOKEN" | docker login ghcr.io --username "$GITHUB_ACTOR" --password-stdin

verify_manifest() {
    docker buildx imagetools inspect "$1" --raw |
        jq -e --arg amd64 "$2" --arg arm64 "$3" '
          (.manifests | length) == 2 and
          ([.manifests[] | select(.platform.os == "linux") | {key: .platform.architecture, value: .digest}]
           | from_entries) == {amd64:$amd64, arm64:$arm64}' >/dev/null
}

# 只有明确的缺少清单才视为首次发布。认证、网络和协议错误都不能触发覆盖。
lookup() {
    local ref=$1 data
    if data=$(docker buildx imagetools inspect "$ref" --format '{{json .Manifest}}' 2>"$dir/lookup.log"); then
        # 单平台返回描述符，多平台返回索引，两者都必须有 digest。
        jq -ce 'select(.digest | test("^sha256:[a-f0-9]{64}$"))' <<<"$data"
    # Buildx 可能把目标清单的 404 规范化为 "ERROR: <ref>: not found"。
    # 要求整条响应精确匹配。其他引用、认证错误和下层 blob 的 404 均保留为失败。
    elif [[ $(<"$dir/lookup.log") == "ERROR: $ref: not found" ||
            $(<"$dir/lookup.log") == "$ref: not found" ||
            $(<"$dir/lookup.log") =~ ^(ERROR:\ )?([Mm]anifest[\ _-]unknown|MANIFEST_UNKNOWN)$ ]]; then
        echo null
    else
        echo "无法确认 $ref 的归属，停止发布" >&2
        return 1
    fi
}

declare -A digests aliases indexes
written=()
verify_tag() {
    if ! bash scripts/verify-release-tag.sh; then
        echo "无法继续确认远端标签，停止写入。已提交标签：${written[*]:-无}" >&2
        exit 1
    fi
}

# 版本的第一个索引固定后，其他别名必须直接复制这个索引，不能重新组合子清单。
verify_alias() {
    local ref=$1 role=$2 data
    data=$(lookup "$ref")
    jq -e --arg expected "${indexes[$role]}" '.digest == $expected' <<<"$data" >/dev/null || {
        echo "镜像顶层索引与该版本不一致：$ref" >&2
        exit 1
    }
    verify_manifest "$ref" "${digests[$role-amd64]}" "${digests[$role-arm64]}"
}

retain() {
    local role=$1 arch=$2 digest=$3 image="ghcr.io/wcpe/jianmanager-$1"
    [[ $digest =~ ^sha256:[a-f0-9]{64}$ ]]
    if [[ -n ${digests[$role-$arch]:-} ]]; then
        [[ ${digests[$role-$arch]} == "$digest" ]] || { echo "已存在的镜像版本标签之间摘要冲突" >&2; exit 1; }
        return 0
    fi
    local payload
    payload=$(docker image inspect "jianmanager-$role:$GITHUB_SHA-$arch" --format '{{index .Config.Labels "io.jianmanager.payload.sha256"}}')
    [[ $payload =~ ^[0-9a-f]{64}$ ]]
    local expected_config=${configs[$role-$arch]}
    [[ $expected_config =~ ^sha256:[0-9a-f]{64}$ ]]
    docker buildx imagetools inspect "$image@$digest" --format '{{json .Image}}' |
        jq -e --arg arch "$arch" --arg version "$version" --arg sha "$GITHUB_SHA" --arg role "$role" --arg payload "$payload" '
          .os == "linux" and .architecture == $arch and
          (.config.Labels | ."org.opencontainers.image.source" == "https://github.com/wcpe/JianManager" and
           ."io.jianmanager.payload.sha256" == $payload and
           ."org.opencontainers.image.revision" == $sha and ."org.opencontainers.image.version" == $version and
           ."org.opencontainers.image.title" == ("jianmanager-" + $role))' >/dev/null
    docker buildx imagetools inspect "$image@$digest" --raw |
        jq -e --arg expected "$expected_config" '.config.digest == $expected' >/dev/null
    digests[$role-$arch]=$digest
}

retain_index() {
    local role=$1 tag=$2 data=$3 arch digest index
    local image="ghcr.io/wcpe/jianmanager-$role"
    jq -e '(.manifests | length) == 2' <<<"$data" >/dev/null
    for arch in "${platforms[@]}"; do
        digest=$(jq -er --arg arch "$arch" '.manifests[] | select(.platform.os == "linux" and .platform.architecture == $arch) | .digest' <<<"$data")
        retain "$role" "$arch" "$digest"
    done
    index=$(jq -er '.digest' <<<"$data")
    if [[ -n ${indexes[$role]:-} && ${indexes[$role]} != "$index" ]]; then
        echo "不可覆盖的版本标签指向不同索引：$image" >&2
        exit 1
    fi
    indexes[$role]=$index
    aliases[$role-$tag]=done
}

# 先复核全部已有版本及其平台，任何冲突都要在首次推送之前失败。
for role in "${roles[@]}"; do
    image="ghcr.io/wcpe/jianmanager-$role"
    for tag in "v$version" "$version"; do
        data=$(lookup "$image:$tag")
        if [[ $data == null ]]; then continue; fi
        retain_index "$role" "$tag" "$data"
    done
    for arch in "${platforms[@]}"; do
        data=$(lookup "$image:v$version-$arch")
        if [[ $data == null ]]; then continue; fi
        retain "$role" "$arch" "$(jq -er '.digest' <<<"$data")"
    done
done

for role in "${roles[@]}"; do
    image="ghcr.io/wcpe/jianmanager-$role"
    for arch in "${platforms[@]}"; do
        if [[ -n ${digests[$role-$arch]:-} ]]; then continue; fi
        tag="$image:v$version-$arch"
        docker tag "jianmanager-$role:$GITHUB_SHA-$arch" "$tag"
        verify_tag
        # 预查后的并发写入或延迟可见的版本必须重新核对，不能覆盖。
        data=$(lookup "$tag")
        if [[ $data != null ]]; then
            retain "$role" "$arch" "$(jq -er '.digest' <<<"$data")"
            continue
        fi
        docker push "$tag" | tee "$dir/$role-$arch.log"
        written+=("$tag")
        verify_tag
        digest=$(sed -nE 's/.*digest: (sha256:[0-9a-f]{64}).*/\1/p' "$dir/$role-$arch.log")
        [[ $digest =~ ^sha256:[0-9a-f]{64}$ ]]
        retain "$role" "$arch" "$digest"
    done
    amd64=${digests[$role-amd64]}
    arm64=${digests[$role-arm64]}
    for tag in "v$version" "$version"; do
        if [[ -z ${aliases[$role-$tag]:-} ]]; then
            verify_tag
            data=$(lookup "$image:$tag")
            if [[ $data != null ]]; then
                retain_index "$role" "$tag" "$data"
            elif [[ -z ${indexes[$role]:-} ]]; then
                docker buildx imagetools create --tag "$image:$tag" "$image@$amd64" "$image@$arm64"
                written+=("$image:$tag")
                data=$(lookup "$image:$tag")
                indexes[$role]=$(jq -er '.digest' <<<"$data")
            else
                docker buildx imagetools create --tag "$image:$tag" "$image@${indexes[$role]}"
                written+=("$image:$tag")
            fi
            verify_tag
        fi
        verify_alias "$image:$tag" "$role"
    done
done

# 旧标签的重跑不得把 latest 退回到历史版本。
updated=()
check_latest() {
    local latest
    latest=$(gh api "repos/$repo/releases/latest" --jq .tag_name) || return 1
    if [[ $latest == "v$version" ]]; then return 0; fi
    if ((${#updated[@]} == 0)); then
        echo "当前标签不是 GitHub 最新正式版，保留现有 latest。"
        exit 0
    fi
    echo "发布期间正式版发生变化，已同步 ${updated[*]}，请对最新版本重新核对三个镜像。" >&2
    exit 1
}
for role in "${roles[@]}"; do
    check_latest
    image="ghcr.io/wcpe/jianmanager-$role"
    data=$(lookup "$image:latest")
    if ! jq -e --arg expected "${indexes[$role]}" '.digest == $expected' <<<"$data" >/dev/null; then
        verify_tag
        check_latest
        docker buildx imagetools create --tag "$image:latest" "$image@${indexes[$role]}"
        written+=("$image:latest")
        verify_tag
    fi
    verify_alias "$image:latest" "$role"
    updated+=("$role")
done
check_latest
for role in "${roles[@]}"; do
    for tag in "v$version" "$version" latest; do
        verify_alias "ghcr.io/wcpe/jianmanager-$role:$tag" "$role"
    done
done
verify_tag
check_latest
