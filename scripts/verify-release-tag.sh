#!/usr/bin/env bash
# 每个发布渠道独立检查远端标签。重跑时事件中的 SHA 可能已过期。
set -euo pipefail
tag=${GITHUB_REF#refs/tags/}
[[ $GITHUB_REPOSITORY == wcpe/JianManager && $GITHUB_REF == "refs/tags/$tag" ]]
[[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ && $GITHUB_SHA =~ ^[0-9a-f]{40}$ ]]
[[ $(git rev-parse HEAD) == "$GITHUB_SHA" ]]
route="git/ref/tags/$tag"
for ((depth=0; depth<8; depth++)); do
    object=$(gh api "repos/$GITHUB_REPOSITORY/$route" --jq '.object | [.type, .sha] | @tsv')
    read -r kind sha extra <<<"$object"
    [[ -z $extra && $sha =~ ^[0-9a-f]{40}$ ]]
    if [[ $kind == commit && $sha == "$GITHUB_SHA" ]]; then exit 0; fi
    [[ $kind == tag ]] || break
    route="git/tags/$sha"
done
echo "远端正式标签与发行提交不一致，已停止写入。" >&2
exit 1
