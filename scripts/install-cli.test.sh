#!/bin/sh
# 仅使用隔离目录和本机 Go 编译的测试程序。curl 替身不会访问网络。
set -eu
installer=$(cd "$(dirname "$0")" && pwd -P)/install-cli.sh
test -f "$installer" || { echo '缺少 CLI 安装脚本' >&2; exit 1; }
unset CDPATH
tmp=$(mktemp -d)
tmp=$(cd "$tmp" && pwd -P)
trap 'rm -rf "$tmp"' EXIT
os=$(go env GOOS)
arch=$(go env GOARCH)
GOCACHE=$(go env GOCACHE)
export GOCACHE GOPROXY=off GOWORK=off CGO_ENABLED=0
export HOME="$tmp/home" SHELL=/bin/sh
src="$tmp/local release"
mock="$tmp/bin"
mkdir -p "$src" "$mock" "$HOME"
cd "$tmp"
cat > main.go <<'GO'
package main

import "os"

var version, role, legacy string

func main() {
	if len(os.Args) != 2 {
		os.Exit(9)
	}
	switch os.Args[1] {
	case "--version":
		os.Stdout.WriteString(version + "\n")
	case "--distribution-id":
		if legacy == "yes" {
			os.Exit(2)
		}
		os.Stdout.WriteString(role + "\n")
	case "--help":
		switch role {
		case "jm":
			os.Stderr.WriteString("jm — JianManager 命令行客户端\n  jm auth login|status|logout\n")
		case "jmctl":
			os.Stderr.WriteString("jmctl — JianManager 紧急控制台\n  jmctl emergency\n")
		default:
			os.Stderr.WriteString("unrelated\n")
		}
	default:
		os.Exit(2)
	}
}
GO
export PATH="$mock:$PATH" CLI_TEST_RELEASE="$src" CLI_TEST_LOG="$tmp/requests"
cat > "$mock/curl" <<'MOCK'
#!/bin/sh
set -eu
out= proto= redir= url=
while [ $# -gt 0 ]; do
    case $1 in
        --proto) proto=$2; shift;;
        --proto-redir) redir=$2; shift;;
        --output|-o) out=$2; shift;;
        https://*) url=$1;;
    esac
    shift
done
test "$proto" = '=https' && test "$redir" = '=https' || exit 11
printf '%s\n' "$url" >> "$CLI_TEST_LOG"
prefix=https://github.com/wcpe/JianManager/releases
case "$url" in
    "$prefix/latest") printf '%s' "${CLI_TEST_LATEST:-$prefix/tag/v1.2.3}";;
    "$prefix/download/v1.2.3/"*) cp "$CLI_TEST_RELEASE/${url##*/}" "$out";;
    *) exit 12;;
esac
MOCK
chmod +x "$mock/curl"

fail() { printf '%s\n' "$*" >&2; exit 1; }
deny() {
    if sh "$installer" "$@" > "$tmp/output" 2>&1; then
        fail "应拒绝 $*"
    fi
}
sums() {
    (
        cd "$src"
        if command -v sha256sum >/dev/null 2>&1; then sha256sum jm*; else shasum -a 256 jm*; fi
    ) > "$src/checksums.txt"
}
candidate() {
    out="$tmp/$1-$2-$3"
    if [ ! -e "$out" ]; then
        go build -p 2 -trimpath -ldflags "-X main.version=$1 -X main.role=$2 -X main.legacy=$3" -o "$out" main.go
    fi
    cp "$out" "$src/$4-$os-$arch"
}
fixture() {
    for tool in $tools; do candidate "$1" "$tool" "${2:-no}" "$tool"; done
    sums
}
if [ "$os-$arch" = linux-amd64 ]; then
    tools='jm jmctl'
    selection=both
else
    tools=jm
    selection=jm
    deny --tool both
fi
fixture 1.2.3
# 最新版先解析一次标签，校验清单、程序下载都必须使用固定版本，支持经标准输入启动。
export CLI_TEST_LATEST=https://example.com/releases/tag/v1.2.3
deny
unset CLI_TEST_LATEST
: > "$CLI_TEST_LOG"
sh -s -- --no-path < "$installer"
bin="$HOME/.local/bin"
test -x "$bin/jm" && test ! -f "$bin/jmctl" && test ! -f "$HOME/.profile" || fail 默认安装
test "$(wc -l < "$CLI_TEST_LOG")" -eq 3
grep -Fq '/releases/download/v1.2.3/checksums.txt' "$CLI_TEST_LOG"
grep -Fq "/releases/download/v1.2.3/jm-$os-$arch" "$CLI_TEST_LOG"
: > "$CLI_TEST_LOG"

dst="$tmp/安装 'dir' \$HOME \$(touch injected) *"
printf 'export EDITOR=vi\n# >>> JianManager jmctl PATH >>>\n# reserved\n# <<< JianManager jmctl PATH <<<' > "$HOME/.profile"
cp "$HOME/.profile" before
deny --tool neither
deny --version v01.2.3
deny --version ../v1.2.3
deny --source "$src"
deny --dir "$dst:bad" --source "$src" --version 1.2.3
# SHA 错误、格式错误、不同版本、缺少或重复清单项时整批不得发布。
last=jm
if [ "$selection" = both ]; then last=jmctl; fi
file="$src/$last-$os-$arch"
printf '#!/bin/sh\ntouch bad-code-ran\necho 1.2.3\n' > "$file"
deny --tool "$selection" --dir "$dst" --source "$src" --version 1.2.3
sums
deny --tool "$selection" --dir "$dst" --source "$src" --version 1.2.3
test ! -e "$dst/jm" && test ! -e bad-code-ran || fail 未校验即执行
fixture 1.2.3
deny --tool "$selection" --dir "$dst" --source "$src" --version v1.2.4
: > "$src/checksums.txt"
deny --tool "$selection" --dir "$dst" --source "$src" --version v1.2.3
sums
awk 'NR==1' "$src/checksums.txt" > duplicate
cat duplicate >> "$src/checksums.txt"
deny --tool "$selection" --dir "$dst" --source "$src" --version v1.2.3
test ! -e "$dst/jm"
# 同版异名、误将 full 当轻量版、旧协议冒充新版本，即使清单匹配也不允许。
candidate 1.2.3 jmctl no jm
if [ "$selection" = both ]; then candidate 1.2.3 jm no jmctl; fi
sums
deny --tool "$selection" --dir "$dst" --source "$src" --version 1.2.3
grep -q '命令身份不符' "$tmp/output"
test ! -e "$dst/jm"
candidate 1.2.3 jm no jm
candidate 1.2.3 jmctl-full no "$last"
sums
deny --tool "$selection" --dir "$dst" --source "$src" --version 1.2.3
grep -q '命令身份不符' "$tmp/output"
test ! -e "$dst/jm"
fixture 1.2.3 yes
deny --tool "$selection" --dir "$dst" --source "$src" --version 1.2.3
fixture 0.26.0 yes
sh "$installer" --tool "$selection" --dir "$tmp/legacy" --source "$src" --version v0.26.0 --no-path
candidate 0.26.0 unknown yes jm
sums
deny --tool jm --dir "$tmp/unknown" --source "$src" --version 0.26.0
test ! -e "$tmp/unknown/jm"
fixture 1.2.3
deny --dir "$tmp/node_modules/bin" --source "$src" --version v1.2.3
deny --dir "$tmp/NODE_MODULES" --source "$src" --version 1.2.3
test ! -d "$tmp/node_modules"
cmp before "$HOME/.profile"
install_tools() { sh "$installer" --tool "$selection" --dir "$dst" --source "$src" --version "$1"; }
install_tools 1.2.3
for tool in $tools; do
    test -x "$dst/$tool"
    cmp "$src/$tool-$os-$arch" "$dst/$tool"
    awk -v asset="$tool-$os-$arch" '$2==asset { print "1.2.3", $1 }' "$src/checksums.txt" > want
    cmp want "$dst/.$tool.install"
done
cp "$HOME/.profile" first
ln "$dst/jm" saved-inode
install_tools v1.2.3
test "$dst/jm" -ef saved-inode
rm saved-inode
cmp first "$HOME/.profile"
# 反复加载时能找到独立命令，用户原内容和部署安装器区块均保留。
sh -eu -c '
    . "$HOME/.profile"
    initial=$PATH
    . "$HOME/.profile"
    test "$PATH" = "$initial" && test "$EDITOR" = vi
    for cmd in $2; do test "$(command -v "$cmd")" = "$1/$cmd"; done
' sh "$dst" "$tools"
test ! -e injected
grep -Fq '# >>> JianManager jmctl PATH >>>' first
grep -Fq '# reserved' first

echo '# changed' >> "$file"
sums
deny --tool "$selection" --dir "$dst" --source "$src" --version v1.2.3
fixture 1.10.0
mkdir "$dst/.$last.install.lock"
deny --tool "$selection" --dir "$dst" --source "$src" --version v1.10.0
rmdir "$dst/.$last.install.lock"
test ! -d "$dst/.jm.install.lock"

# 注入发布最后一份收据失败，之前已发布的程序和收据必须全部回退。
cat > "$mock/mv" <<'MOCK'
#!/bin/sh
case "$2" in */."$LAST_TOOL".install) exit 15;; esac
exec /bin/mv "$@"
MOCK
chmod +x "$mock/mv"
export LAST_TOOL=$last
deny --tool "$selection" --dir "$dst" --source "$src" --version 1.10.0
rm "$mock/mv"
for tool in $tools; do
    test "$("$dst/$tool" --version)" = 1.2.3
    grep -q '^1\.2\.3 ' "$dst/.$tool.install"
done
install_tools 1.10.0
fixture 1.9.0
deny --tool "$selection" --dir "$dst" --source "$src" --version 1.9.0
test "$("$dst/jm" --version)" = 1.10.0
fixture 2.0.0
printf 'keep\n' > "$dst/$last"
deny --tool "$selection" --dir "$dst" --source "$src" --version 2.0.0
grep -qx keep "$dst/$last"
mkdir -p unmanaged owned/worker
echo untouched > unmanaged/jm
cp unmanaged/jm save
deny --dir unmanaged --source "$src" --version 2.0.0
cmp save unmanaged/jm
ln -s jm unmanaged/jmctl
deny --tool jmctl --dir unmanaged --source "$src" --version 2.0.0
test -L unmanaged/jmctl
touch owned/install.json
deny --dir owned/worker/bin --source "$src" --version 2.0.0
test ! -e owned/worker/bin

# PATH 更新失败不删除安装文件。换正常用户配置后原命令可重试。
mv "$HOME/.profile" "$HOME/other"
ln -s other "$HOME/.profile"
code=0
sh "$installer" --dir "$tmp/retry" --source "$src" --version 2.0.0 || code=$?
test "$code" -eq 5
test -x "$tmp/retry/jm"
cmp first "$HOME/other"
rm "$HOME/.profile"
sh "$installer" --dir "$tmp/retry" --source "$src" --version 2.0.0
test -s "$HOME/.profile"
# Bash 的登录配置保留首选文件。Zsh 使用 ZDOTDIR 指向的配置目录。
touch "$HOME/.bash_profile"
cp "$HOME/.profile" saved-profile
SHELL=/bin/bash sh "$installer" --dir "$tmp/retry" --source "$src" --version 2.0.0
mkdir -p "$tmp/zsh-config"
rm -f "$HOME/.zprofile" "$HOME/.zshrc" "$tmp/zsh-config/.zprofile" "$tmp/zsh-config/.zshrc"
ZDOTDIR="$tmp/zsh-config" SHELL=/bin/zsh sh "$installer" --dir "$tmp/retry" --source "$src" --version 2.0.0
cmp saved-profile "$HOME/.profile"
for profile in .bash_profile .bashrc; do
    sh -eu -c '. "$HOME/$1"; test "$(command -v jm)" = "$2/jm"' sh "$profile" "$tmp/retry"
done
for profile in .zprofile .zshrc; do
    sh -eu -c '. "$1/$2"; test "$(command -v jm)" = "$3/jm"' sh "$tmp/zsh-config" "$profile" "$tmp/retry"
done
test ! -e "$HOME/.zprofile" && test ! -e "$HOME/.zshrc"

# 新增命令目录不得对所有账户可写。不能抹掉提交前外部写入的 shell 配置。
mkdir shared
chmod 777 shared
deny --dir shared --source "$src" --version 2.0.0
test ! -e shared/jm
mkdir shared-parent
chmod 777 shared-parent
deny --dir shared-parent/nested --source "$src" --version 2.0.0
test ! -e shared-parent/nested/jm
mkdir private
chmod 755 private
sh "$installer" --dir private --source "$src" --version 2.0.0 --no-path
test -x private/jm
mkdir group-write
chmod 775 group-write
deny --dir group-write --source "$src" --version 2.0.0
test ! -e group-write/jm

# PATH 配置使用用户级锁，和 jmctl 的 PATH 写入协议串行。
mkdir "$HOME/.jianmanager.path.lock"
code=0
sh "$installer" --dir "$tmp/path-lock" --source "$src" --version 2.0.0 || code=$?
test "$code" -ne 0
test -d "$HOME/.jianmanager.path.lock"
rmdir "$HOME/.jianmanager.path.lock"
sh "$installer" --dir "$tmp/path-lock" --source "$src" --version 2.0.0

# 目标在检查后变成目录时，不能静默把程序写进 name/name。
race="$tmp/race"
cat > "$mock/ln" <<'MOCK'
#!/bin/sh
set -eu
if [ "${2-}" = "$CLI_TEST_RACE_TARGET" ] && [ ! -e "$2" ]; then
    mkdir -p "$2"
fi
exec /bin/ln "$@"
MOCK
chmod +x "$mock/ln"
export CLI_TEST_RACE_TARGET="$race/jm"
code=0
sh "$installer" --dir "$race" --source "$src" --version 2.0.0 --no-path || code=$?
test "$code" -ne 0
test -d "$race/jm" && test ! -e "$race/jm/jm"
rm "$mock/ln"
cat > "$mock/cp" <<'MOCK'
#!/bin/sh
set -eu
/bin/cp "$@"
if [ "$1" = -p ] && [ "$2" = "$HOME/.profile" ]; then
    echo '# external edit' >> "$HOME/.profile"
fi
MOCK
chmod +x "$mock/cp"
code=0
sh "$installer" --dir "$tmp/changed" --source "$src" --version 2.0.0 || code=$?
test "$code" -eq 5
grep -Fqx '# external edit' "$HOME/.profile"
test -x "$tmp/changed/jm"
test ! -s "$CLI_TEST_LOG"
printf '%s\n' 'CLI installation tests passed'
