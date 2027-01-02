#!/bin/sh
set -eu
case "$(uname -sm)" in 'Linux x86_64') ;; *) exit 0;; esac
installer=$(cd "$(dirname "$0")" && pwd -P)/install-jm.sh
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
cd "$tmp"
export TMPDIR="$tmp" PATH="$tmp:$PATH"
cat >fixture.go <<'GO'
package main
import ("fmt";"os")
func main(){
 switch os.Args[1]{
 case "--version":fmt.Println("1.2.3")
 case "--distribution-id":fmt.Println(os.Getenv("IDENTITY"))
 case "--help":fmt.Println(os.Getenv("HELP"))
 default:os.Exit(1)
 }
}
GO
go build -o jmctl-full-linux-amd64 fixture.go
cp jmctl-full-linux-amd64 jm-linux-amd64.pack
cat >curl <<'STUB'
#!/bin/sh
set -eu
while [ "$#" -gt 0 ];do
 case "$1" in
  -o) dest=$2; shift;;
  https://*) url=$1;;
 esac
 shift
done
case "$url" in
 https://github.com/wcpe/JianManager/releases/latest)
  echo https://github.com/wcpe/JianManager/releases/tag/v1.2.3;;
 https://github.com/wcpe/JianManager/releases/download/v1.2.3/*|https://downloads.example.test/artifacts/*)
  cp "${url##*/}" "$dest";;
 *) exit 22;;
esac
STUB
chmod 700 curl
export IDENTITY=jmctl-full HELP='install --wizard'
sha256sum jmctl-full-linux-amd64 jm-linux-amd64.pack >checksums.txt
sh "$installer" --verify-only
sh -s -- --verify-only --version v1.2.3 < "$installer"
sh "$installer" --verify-only --base-url https://downloads.example.test/artifacts
refuse() {
 if sh "$installer" --verify-only "$@" >log 2>&1;then echo '应拒绝异常输入' >&2;exit 1;fi
}
refuse --base-url http://downloads.example.test
refuse --version 1.2.4
refuse --sha256 "$(printf '%064d' 0)"
HELP=old refuse
IDENTITY=jmctl refuse
cp checksums.txt saved
cat saved >>checksums.txt
refuse
cp saved checksums.txt
printf 'changed' >>jmctl-full-linux-amd64
refuse
test -z "$(find "$tmp" -name 'jm-start.*' -print -quit)"
echo '下载引导脚本测试通过'
