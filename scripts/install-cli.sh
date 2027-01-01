#!/bin/sh
# 仅安装独立 CLI，不进入 jmctl 的服务部署目录，也不调用服务管理器。
# 整个脚本读完才调用 main，便于通过标准输入运行。
set -eu
umask 077
export LC_ALL=C
unset CDPATH

die() {
    printf '错误：%s\n' "$*" >&2
    exit 1
}

usage() {
    cat <<'HELP'
用法：sh install-cli.sh [--tool jm|jmctl|both] [--version vX.Y.Z]
                      [--dir DIR] [--no-path] [--source DIR]
默认从官方 GitHub Releases 获取最新稳定版 jm，安装到 ~/.local/bin。
--source 使用本地发行文件和 checksums.txt，须同时提供 --version。
重复运行可升级独立程序，不降级，不修改 npm 和面板、节点的受管副本。
HELP
}

valid_version() {
    case $1 in ''|*[!0-9.]*) return 1;; esac
    printf '%s\n' "$1" | grep -Eq '^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$'
}

newer() {
    awk -v new="$1" -v old="$2" 'BEGIN {
        split(new, a, "[.]"); split(old, b, "[.]")
        for (i = 1; i <= 3; i++) {
            if (a[i]+0 != b[i]+0) exit (a[i]+0 > b[i]+0 ? 0 : 1)
        }
        exit 1
    }'
}

download() {
    curl -q --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
        --connect-timeout 15 --max-time 300 "$@"
}

fetch() {
    if [ -n "$source_dir" ]; then
        [ -f "$source_dir/$1" ] && [ ! -L "$source_dir/$1" ] || die "本地制品缺失或不是普通文件：$1"
        cp "$source_dir/$1" "$stage/$2"
    else
        download --output "$stage/$2" "$releases/download/v$version/$1" || die "无法下载 v$version 的 $1"
    fi
}

digest() {
    if command -v sha256sum >/dev/null 2>&1; then
        result=$(sha256sum < "$1") || return 1
    else
        result=$(shasum -a 256 < "$1") || return 1
    fi
    printf '%s' "${result%% *}"
}

# 只接受正式安装器的单行收据。先验证旧文件的摘要，绝不执行未知的旧程序。
check_target() {
    binary="$dest/$1"
    receipt="$dest/.$1.install"
    for path in "$binary" "$receipt" "$receipt.previous" "$receipt.next"; do
        [ ! -L "$path" ] || die "拒绝覆盖链接：$path"
    done
    [ ! -e "$receipt.previous" ] && [ ! -e "$receipt.next" ] || die "$1 有未完成的更新，请先核对"
    if [ ! -e "$binary" ] && [ ! -e "$receipt" ]; then
        return
    fi
    [ -f "$binary" ] && [ -f "$receipt" ] || die "$1 已存在但无法核实安装来源，请换目录安装"
    IFS=' ' read -r installed previous_hash < "$receipt" || die "$1 的安装记录不完整"
    valid_version "$installed" || die "$1 的安装版本无效"
    actual=$(digest "$binary") || die "读取 $1 失败"
    printf '%s %s\n' "$installed" "$actual" | cmp -s - "$receipt" || die "$1 与安装记录不符，拒绝覆盖"
    if [ "$version" = "$installed" ]; then
        [ "$expected" = "$previous_hash" ] || die "$1 同版文件摘要不同，拒绝覆盖"
    else
        newer "$version" "$installed" || die "$1 已有较新版本 $installed，拒绝降级"
    fi
    # 同卷硬链接保留旧程序和收据，发布出错时可原样恢复。
    cp "$receipt" "$stage/record-$1"
    ln "$binary" "$stage/old-$1"
    ln "$receipt" "$stage/old-.$1.install"
}

# 校验文件格式和指令集后再启动。避免将脚本或经兼容层可运行的其他架构当成本机程序。
check_image() {
    header=$(od -An -N20 -tx1 "$1" | tr -d '[:space:]')
    case "$os-$arch:$header" in
        linux-amd64:7f454c460201????????????????????????3e00|\
        linux-arm64:7f454c460201????????????????????????b700|\
        darwin-amd64:cffaedfe07000001*|darwin-arm64:cffaedfe0c000001*) return;;
    esac
    die "程序文件与 $os-$arch 不匹配"
}

# 同一发行下两个工具的版本号可能相同。区分命令名和轻量/full 类型，绝不按文件名猜测。
check_identity() {
    if "$stage/$1" --distribution-id </dev/null > "$stage/id" 2>/dev/null; then
        printf '%s\n' "$1" | cmp -s - "$stage/id" || die "$asset 命令身份不符"
        return
    fi
    # v0.25.0 和 v0.26.0 只提供 --version 及输出到 stderr 的旧版帮助。
    newer "$version" 0.26.0 && die "$asset 命令身份不符"
    help=$("$stage/$1" --help </dev/null 2>&1) || die "$asset 命令身份不符"
    case "$1:$help" in
        'jm:jm — JianManager 命令行客户端'*'jm auth login|status|logout'*|\
        'jmctl:jmctl — JianManager 紧急控制台'*'jmctl emergency'*) return;;
        *) die "$asset 命令身份不符";;
    esac
}

prepare() {
    asset="$1-$os-$arch"
    expected=$(awk -v name="$asset" '
        { sub(/\r$/, "") }
        $2==name || $2=="*"name {
            if (++n != 1 || NF != 2 || length($1) != 64 || $1 !~ /^[[:xdigit:]]+$/) exit 1
            print tolower($1)
        }
        END { if (n != 1) exit 1 }
    ' "$stage/checksums.txt") || die "$asset 缺少唯一有效的 SHA-256"
    check_target "$1"
    fetch "$asset" "$1"
    actual=$(digest "$stage/$1") || die "读取 $asset 失败"
    [ "$actual" = "$expected" ] || die "$asset 校验失败"
    check_image "$stage/$1"
    chmod 755 "$stage/$1"
    reported=$("$stage/$1" --version </dev/null) || die "$asset 无法执行"
    [ "$reported" = "$version" ] || die "$asset 报告的版本不一致"
    check_identity "$1"
    printf '%s %s\n' "$version" "$expected" > "$stage/.$1.install"
}

publish_file() {
    # 保留待发布文件的引用，失败时只能撤销本次写入。
    ln "$stage/$1" "$stage/new-$1"
    if [ -f "$stage/old-$1" ]; then
        [ ! -L "$dest/$1" ] && [ "$dest/$1" -ef "$stage/old-$1" ] || die "$1 在安装期间已变化"
        mv -f "$stage/$1" "$dest/$1"
    else
        ln "$stage/$1" "$dest/$1"
    fi
    # ln/mv 到现有目录时，POSIX 工具会静默创建 dest/name/name。
    # 只接受目标本身是本次暂存文件的硬链接，避免报告成功但 PATH 入口不可执行。
    if [ -f "$dest/$1" ] && [ "$dest/$1" -ef "$stage/new-$1" ]; then
        return
    fi
    nested="$dest/$1/$(basename "$stage/$1")"
    if [ -f "$nested" ] && [ "$nested" -ef "$stage/new-$1" ]; then
        rm -f "$nested" || true
    fi
    die "$1 发布期间目标变成目录或被其他进程替换"
}

cleanup() {
    status=$?
    trap - EXIT HUP INT TERM
    set +e
    if [ -n "$stage" ]; then
        if [ "$publishing" = yes ]; then
            for tool in $tools; do
                for name in "$tool" ".$tool.install"; do
                    if [ -f "$stage/new-$name" ] && [ "$dest/$name" -ef "$stage/new-$name" ]; then
                        if [ -f "$stage/old-$name" ]; then
                            mv -f "$stage/old-$name" "$dest/$name" || keep=yes
                        else
                            rm -f "$dest/$name" || keep=yes
                        fi
                    fi
                done
            done
        fi
        if [ "$keep" = yes ]; then
            printf '未完成恢复，请手动核对 %s\n' "$stage" >&2
        else
            rm -rf "$stage"
        fi
    fi
    if [ "$keep" != yes ]; then
        for tool in $locked; do rmdir "$dest/.$tool.install.lock"; done
    fi
    if [ "$path_locked" = yes ] && [ -n "$path_lock" ]; then
        rmdir "$path_lock" 2>/dev/null || keep=yes
    fi
    exit "$status"
}

# 与 jmctl install 的多行受管区块独立。每个安装根仅追加一行，反复加载也不重复加入。
profile_entry() {
    (
        profile=$1
        [ ! -L "$profile" ] || exit 1
        original=
        if [ -e "$profile" ]; then
            [ -f "$profile" ] && [ -w "$profile" ] || exit 1
            if grep -Fqx "$line" "$profile"; then exit 0; fi
            original=$(digest "$profile") || exit 1
        fi
        profile_dir=$(dirname "$profile")
        [ -d "$profile_dir" ] && [ -w "$profile_dir" ] || exit 1
        tmp_profile=$(mktemp "$profile_dir/.jm-path.XXXXXXXX") || exit 1
        trap 'rm -f "$tmp_profile"' EXIT
        if [ -n "$original" ]; then cp -p "$profile" "$tmp_profile" || exit 1; fi
        printf '\n%s\n' "$line" >> "$tmp_profile" || exit 1
        [ ! -L "$profile" ] || exit 1
        if [ -n "$original" ]; then
            [ -f "$profile" ] && [ "$original" = "$(digest "$profile")" ] || exit 1
            mv -f "$tmp_profile" "$profile"
        else
            [ ! -e "$profile" ] && ln "$tmp_profile" "$profile"
        fi
    )
}

acquire_path_lock() {
    path_lock="$HOME/.jianmanager.path.lock"
    mkdir "$path_lock" 2>/dev/null || die "用户 PATH 正在被其他 JianManager 操作修改，请稍后重试"
    path_locked=yes
}
configure_path() {
    quoted=$(printf '%s\n' "$dest" | sed "s/'/'\\\\''/g")
    line="case \":\${PATH-}:\" in *:'$quoted':*) ;; *) export PATH='$quoted'\${PATH:+:\$PATH} ;; esac # JianManager CLI PATH"
    case "${SHELL##*/}" in
        bash)
            login="$HOME/.profile"
            if [ -e "$HOME/.bash_profile" ]; then login="$HOME/.bash_profile"
            elif [ -e "$HOME/.bash_login" ]; then login="$HOME/.bash_login"; fi
            profile_entry "$login" && profile_entry "$HOME/.bashrc" || return 1;;
        zsh)
            zsh_dir=${ZDOTDIR:-$HOME}
            case "$zsh_dir" in /*) ;; *) return 1;; esac
            [ -d "$zsh_dir" ] || return 1
            profile_entry "$zsh_dir/.zprofile" && profile_entry "$zsh_dir/.zshrc" || return 1;;
        *) profile_entry "$HOME/.profile" || return 1;;
    esac
    printf '请重新打开终端。当前终端可执行：export PATH=%s\n' "'$quoted'\${PATH:+:\$PATH}"
}

# 先检查最近的现有父目录，不能在部署根内创建空目录或工具副本。
check_directory() {
    case "$dest" in /|*:*|*[[:cntrl:]]*) die '安装根无效，不能是根目录或包含冒号和控制字符';; esac
    [ ! -L "$dest" ] || die '安装根不能为链接'
    check_mode() {
        case "$os" in
            linux) mode=$(stat -c %a "$1");;
            darwin) mode=$(stat -f '%Lp' "$1");;
        esac
        case "$mode" in
            1[0-7][0-7][0-7]) : ;;  # sticky 目录（例如 /tmp）由系统保护目录内条目
            *)
                perm=${mode#?}
                if [ "${#mode}" -eq 4 ]; then perm=${perm#?}; fi
                case "$perm" in *[2367]*) die "安装目录或父目录对其他账户可写：$1";; esac
                ;;
        esac
    }
    # 目标不存在时也检查已经存在的每一层父目录，防止把可写共享目录置于 PATH。
    inspect=$dest
    while :; do
        if [ -e "$inspect" ]; then
            [ -d "$inspect" ] && [ ! -L "$inspect" ] || die "安装路径不是普通目录：$inspect"
            check_mode "$inspect"
        fi
        [ "$inspect" = "/" ] && break
        next=$(dirname "$inspect")
        [ "$next" = "$inspect" ] && break
        inspect=$next
    done
    parent=$dest
    while [ ! -d "$parent" ]; do
        [ ! -L "$parent" ] && [ ! -e "$parent" ] || die "安装路径不合法：$parent"
        parent=$(dirname "$parent")
    done
    parent=$(cd "$parent" && pwd -P)
    case "$(printf '%s/\n' "$dest" "$parent" | tr '[:upper:]' '[:lower:]')" in
        */node_modules/*) die '请使用独立目录，不能写入 npm 管理的目录';;
    esac
    while [ -n "$parent" ]; do
        [ ! -e "$parent/install.json" ] && [ ! -L "$parent/install.json" ] || die '请使用独立目录，不能写入受管部署'
        parent=${parent%/*}
    done
}

main() {
    tool=jm
    version=
    source_dir=
    dest=${HOME-}/.local/bin
    update_path=yes
    while [ "$#" -gt 0 ]; do
        case "$1" in
            --help|-h) usage; return;;
            --no-path) update_path=no;;
            --tool|--dir|--version|--source)
                [ "$#" -gt 1 ] && [ -n "$2" ] || die "$1 缺少参数"
                case "$1" in
                    --tool) tool=$2;;
                    --dir) dest=$2;;
                    --version) version=${2#v}; valid_version "$version" || die "仅支持 vX.Y.Z 稳定版本";;
                    --source) source_dir=$2;;
                esac
                shift;;
            *) die "不识别的选项：$1";;
        esac
        shift
    done
    case "$tool" in
        jm|jmctl) tools=$tool;;
        both) tools='jm jmctl';;
        *) die '请选择 jm、jmctl 或 both';;
    esac
    case $(uname -s) in Linux) os=linux;; Darwin) os=darwin;; *) die '仅支持 Linux 与 macOS';; esac
    case $(uname -m) in x86_64|amd64) arch=amd64;; aarch64|arm64) arch=arm64;; *) die '不支持此 CPU 架构';; esac
    [ "$tool" = jm ] || [ "$os-$arch" = linux-amd64 ] || die '此平台未发布 jmctl，请选择 --tool jm'
    case "${HOME-}" in /*) ;; *) die '需要当前用户的绝对 HOME 路径';; esac
    case "$dest" in /*) ;; *) dest="$PWD/$dest";; esac
    case "$source_dir" in
        '') command -v curl >/dev/null 2>&1 || die '联网安装需要 curl';;
        *) [ -n "$version" ] || die '--source 必须同时指定 --version'
           case "$source_dir" in /*) ;; *) source_dir="$PWD/$source_dir";; esac;;
    esac
    command -v sha256sum >/dev/null 2>&1 || command -v shasum >/dev/null 2>&1 || die '需要 sha256sum 或 shasum'
    releases=https://github.com/wcpe/JianManager/releases
    if [ -z "$version" ]; then
        latest=$(download --output /dev/null --write-out '%{url_effective}' "$releases/latest")
        case "$latest" in "$releases/tag/v"*) version=${latest#"$releases/tag/v"};; *) die '无法确认官方版本';; esac
        valid_version "$version" || die '无法解析最新正式版'
    fi

    check_directory
    mkdir -p "$dest"
    dest=$(cd "$dest" && pwd -P)
    check_directory
    locked=
    stage=
    keep=no
    publishing=no
    path_lock=
    path_locked=no
    trap cleanup EXIT
    trap 'exit 1' HUP INT TERM
    for name in $tools; do
        mkdir "$dest/.$name.install.lock" || die "$name 正在安装或存在未完成的操作"
        locked="$locked $name"
    done
    stage=$(mktemp -d "$dest/.jm-installer.XXXXXXXX")
    fetch checksums.txt checksums.txt
    for name in $tools; do prepare "$name"; done
    check_directory
    for name in $tools; do
        if [ -f "$stage/record-$name" ]; then
            actual=$(digest "$dest/$name")
            IFS=' ' read -r installed previous_hash < "$stage/record-$name"
            [ "$actual" = "$previous_hash" ] && cmp -s "$stage/record-$name" "$dest/.$name.install" || die "$name 在安装期间已变化"
        fi
    done
    publishing=yes
    for name in $tools; do
        if [ -f "$stage/old-$name" ] && [ -x "$dest/$name" ] && cmp -s "$dest/.$name.install" "$stage/.$name.install"; then
            continue
        fi
        publish_file "$name"
        publish_file ".$name.install"
    done
    publishing=no
    printf '已安装 %s v%s 到 %s\n' "$tools" "$version" "$dest"
    if [ "$update_path" = yes ]; then
        acquire_path_lock
        SHELL=${SHELL-}
        configure_path || { printf '程序已安装，用户 PATH 未能更新。请核对登录配置后重新运行脚本。\n' >&2; exit 5; }
    fi
}

main "$@"
