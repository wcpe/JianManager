#!/bin/sh
# 本地 Dockerfile 与正式流水线共用完全相同的版本及各架构摘要。
set -eu
arch=$1
dest=$2
case "$arch" in
    amd64) expected=293949201d8120e5d2091e29f10d8ab752c03873f82fe3fc9c9fba095cda2933 ;;
    arm64) expected=e032cc80c19b083a63fc064940db5113be31e165bfc8808babcdfd7ba79d6399 ;;
    *) echo "未支持的 mcbot 架构" >&2; exit 2 ;;
esac
url="https://github.com/wcpe/mcbot/releases/download/v0.35.0/mcbot-linux-$arch"
if [ -n "${MCBOT_URL:-}${MCBOT_SHA256:-}" ]; then
    case "${MCBOT_URL:-}" in
        https://*) url=$MCBOT_URL ;;
        *) echo "自定义 mcbot 需要 HTTPS 地址和对应 SHA-256" >&2; exit 2 ;;
    esac
    expected=${MCBOT_SHA256:-}
    case "$expected" in *[!0-9a-fA-F]*) exit 2 ;; esac
    [ "${#expected}" = 64 ] || { echo "缺少 mcbot SHA-256" >&2; exit 2; }
fi

tmp=$(mktemp "$dest.XXXXXX")
trap 'rm -f "$tmp"' EXIT
if command -v curl >/dev/null; then
    curl --proto '=https' --proto-redir '=https' -fsSL --retry 3 --max-time 180 -o "$tmp" "$url"
else
    wget -q -O "$tmp" "$url"
fi
printf '%s  %s\n' "$expected" "$tmp" | sha256sum -c -
chmod 0755 "$tmp"
mv "$tmp" "$dest"
