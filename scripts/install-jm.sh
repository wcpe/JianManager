#!/bin/sh
# Bootstrap a fresh Linux host. All prompts use the controlling terminal,
# including when this script is being read from curl on standard input.
set -eu
umask 077
unset CDPATH
die() { printf '安装中止。%s\n' "$*" >&2; exit 1; }
get() {
    curl -q --proto '=https' --proto-redir '=https' -fsSL --connect-timeout 15 \
        --max-time 600 --retry 2 "$@"
}
digest() { sha256sum < "$1" | awk '{print $1}'; }
cleanup() {
    if [ -n "${stage:-}" ]; then
        rm -f -- "$stage/download" "$stage/sums" "$stage/help"
        rmdir -- "$stage" || :
    fi
}
main() {
    version= base= pin= verify=no
    while [ "$#" -gt 0 ]; do
        case "$1" in
            --help|-h)
                echo '用法：sh install-jm.sh [--version vX.Y.Z] [--base-url HTTPS目录] [--sha256 摘要] [--verify-only]'
                echo '从官方发行版或自建便携包目录获取安装器，验证后进入 Web 安装向导。'
                return;;
            --verify-only) verify=yes;;
            --version|--base-url|--sha256)
                [ "$#" -gt 1 ] && [ -n "$2" ] || die "$1 缺少参数"
                case "$1" in
                    --version) version=${2#v};;
                    --base-url) base=${2%/};;
                    --sha256) pin=$2;;
                esac
                shift;;
            *) die '未知参数，请运行 --help';;
        esac
        shift
    done
    [ "$(uname -s)-$(uname -m)" = Linux-x86_64 ] || die '仅支持 Linux x86-64'
    for cmd in curl sha256sum mktemp awk od tr grep; do command -v "$cmd" >/dev/null || die "缺少 $cmd"; done
    if [ "$verify" = no ]; then
        [ -t 1 ] && ( : </dev/tty ) 2>/dev/null || die '请在交互终端执行，远程连接时请分配终端'
        command -v systemctl >/dev/null || die '需要可用的 systemd'
    fi
    if [ -n "$pin" ]; then
        [ "${#pin}" -eq 64 ] && printf '%s\n' "$pin" | grep -Eq '^[a-f0-9]{64}$' || die 'SHA-256 格式错误'
    fi
    if [ -z "$base" ]; then
        releases=https://github.com/wcpe/JianManager/releases
        if [ -z "$version" ]; then
            latest=$(get -o /dev/null -w '%{url_effective}' "$releases/latest") || die '无法读取正式发行版本'
            case "$latest" in "$releases/tag/v"*) version=${latest#"$releases/tag/v"};; *) die '未识别正式版本';; esac
        fi
        case "$version" in *[!0-9.]*) die '请指定正式版本 vX.Y.Z';; esac
        printf '%s\n' "$version" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$' || die '请指定正式版本 vX.Y.Z'
        base="$releases/download/v$version"
        asset=jmctl-full-linux-amd64
    else
        case "$base" in https://?*) ;; *) die '自建下载目录必须使用 HTTPS';; esac
        case "$base" in *'@'*|*'#'*|*'?'*|*[[:space:]]*) die '请使用不含凭据、参数或空白的目录 URL';; esac
        asset=
    fi
    stage=$(mktemp -d "${TMPDIR:-/tmp}/jm-start.XXXXXXXX") || die '无法建立临时目录'
    trap cleanup EXIT
    trap 'exit 1' HUP INT TERM
    get -o "$stage/sums" "$base/checksums.txt" || die '下载校验清单失败'
    if [ -z "$asset" ]; then
        asset=$(LC_ALL=C awk '
          { sub(/\r$/, ""); sub(/^\*/, "", $2) }
          $2=="jm-linux-amd64.pack" || $2 ~ /^jianmanager-[0-9A-Za-z._+-]+-linux-amd64$/ {
            if (++n != 1) exit 1
            print $2
          }
          END { if (n!=1) exit 1 }
        ' "$stage/sums") || die '内部目录需要唯一的 Linux x86-64 便携安装器'
        case "$asset" in
          jianmanager-*) file_version=${asset#jianmanager-}; file_version=${file_version%-linux-amd64}
             [ -z "$version" ] || [ "$version" = "$file_version" ] || die '安装器版本不符'
             version=$file_version;;
        esac
    fi
    expected=$(LC_ALL=C awk -v name="$asset" '
      { sub(/\r$/, "") }
      $2==name || $2=="*"name {
        if (++n != 1 || NF != 2 || length($1)!=64 || $1 !~ /^[[:xdigit:]]+$/) exit 1
        print tolower($1)
      }
      END {if(n!=1)exit 1}
    ' "$stage/sums") || die '该版本未提供可校验的同机安装器，请使用支持向导的发行版或内部便携包'
    [ -z "$pin" ] || [ "$expected" = "$pin" ] || die '与指定的可信摘要不符'
    printf '下载 %s，校验通过后进入安装向导。\n' "$asset"
    get -o "$stage/download" "$base/$asset" || die '下载失败'
    [ "$(digest "$stage/download")" = "$expected" ] || die 'SHA-256 校验失败'
    case $(od -An -N20 -tx1 "$stage/download" | tr -d '[:space:]') in
        7f454c460201????????????????????????3e00) ;;
        *) die '不是 Linux x86-64 可执行文件';;
    esac
    chmod 700 "$stage/download"
    [ "$("$stage/download" --distribution-id </dev/null)" = jmctl-full ] || die '安装器身份不符'
    actual=$("$stage/download" --version </dev/null) || die '无法读取版本'
    [ -z "$version" ] || [ "$actual" = "$version" ] || die '下载版本不符'
    "$stage/download" --help >"$stage/help" 2>&1 </dev/null && grep -q 'install --wizard' "$stage/help" || die '此发行版不含 Web 安装向导'
    printf '已校验 JianManager %s\n' "$actual"
    if [ "$verify" = no ]; then "$stage/download" install --wizard </dev/tty; fi
}
main "$@"
