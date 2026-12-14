#!/bin/bash
# 从 proto/worker.proto 生成 Go gRPC 代码到 proto/workerpb/
# 需要: protoc, protoc-gen-go, protoc-gen-go-grpc
#
# 生成链口径（2026-10-02 实测核实，后续项②）：
#   1) 生成物一律由工具**重跑**产出，不得手改（含注释）；rawDesc（描述符字节数组）
#      的 md5 是"生成物是否等价"的最硬判据——重跑后必须不变。
#      提取脚本示例：.tmp/protoc-verify/rawdesc_md5.py <worker.pb.go>。
#   2) 本机没有 protoc 时，可用纯 Go 离线链生成（protoc-gen-go v1.34.2 +
#      protocompile，见 .tmp/protogen）。实测：离线链产物与官方 protoc 29.3
#      的产物**逐字节相同**，唯一差异是头部 protoc 版本注释行
#      （`protoc (unknown)` vs `protoc v5.29.3`）——它是生成器元信息，不进 rawDesc，
#      也不影响任何行为；换用哪条链生成都不需要为它补丁生成物。
#   3) 用官方 protoc 时把发行版解压到 .tmp（不要装系统包）：
#      curl -sL -o .tmp/protoc.zip https://github.com/protocolbuffers/protobuf/releases/download/v29.3/protoc-29.3-linux-x86_64.zip
#      unzip -q -o .tmp/protoc.zip -d .tmp/protoc-bin
#      PATH="$PWD/.tmp/protoc-bin/bin:$HOME/go/bin:$PATH" scripts/proto-gen.sh
set -euo pipefail

PROTO_DIR="proto"
OUT_DIR="proto/workerpb"
MODULE="github.com/wcpe/JianManager"

# ── 工具链版本护栏 ──────────────────────────────────────────────
# 为什么钉死：protoc-gen-go 的版本直接决定 Go API 形态——v1.36 起换成
# open struct（字段挪顶 + protogen tag + unsafe 访问），同样的 proto 会
# 产出上万行风格迁移噪声 diff，把真实语义变更（一个字段）彻底淹没。
# 2026-12 就发生过一次：v1.36.6/v4.25.1 的产物混进工作区，+5172/-11662。
# 要升级工具链请单独发起一次"工具链迁移"提交，并同步改这里的期望值。
WANT_GO_PLUGIN="v1.34.2"
WANT_GRPC_PLUGIN="1.5.1"
WANT_PROTOC_MAJOR="29"   # libprotoc 29.x（注释行写作 v5.29.x）

die_toolchain() {
  echo "错误: $1" >&2
  echo "期望工具链: protoc-gen-go ${WANT_GO_PLUGIN} + protoc-gen-go-grpc ${WANT_GRPC_PLUGIN} + libprotoc ${WANT_PROTOC_MAJOR}.x" >&2
  echo "参考本文件头部口径第 3 条：用 .tmp/protoc-bin 里的 29.3，或改用 .tmp/protogen 离线链" >&2
  exit 1
}

GOT_GO_PLUGIN="$(protoc-gen-go --version 2>/dev/null | awk '{print $2}')" \
  || die_toolchain "找不到 protoc-gen-go（未安装或不在 PATH）"
[ "${GOT_GO_PLUGIN}" = "${WANT_GO_PLUGIN}" ] \
  || die_toolchain "protoc-gen-go 版本不对: ${GOT_GO_PLUGIN:-未知}"

GOT_GRPC_PLUGIN="$(protoc-gen-go-grpc --version 2>/dev/null | awk '{print $2}')" \
  || die_toolchain "找不到 protoc-gen-go-grpc（未安装或不在 PATH）"
[ "${GOT_GRPC_PLUGIN}" = "${WANT_GRPC_PLUGIN}" ] \
  || die_toolchain "protoc-gen-go-grpc 版本不对: ${GOT_GRPC_PLUGIN:-未知}"

GOT_PROTOC="$(protoc --version 2>/dev/null | awk '{print $2}')" \
  || die_toolchain "找不到 protoc（未安装或不在 PATH）"
case "${GOT_PROTOC}" in
  "${WANT_PROTOC_MAJOR}".*) ;;
  *) die_toolchain "protoc 大版本不对: ${GOT_PROTOC:-未知}（rawDesc 字节流随 protoc 版本漂移，会冲掉等价判据）" ;;
esac

# 清理旧的生成文件（必须在版本护栏之后：护栏失败时不动现有生成物）
rm -f "${OUT_DIR}/worker.pb.go" "${OUT_DIR}/worker_grpc.pb.go"

protoc \
  --go_out=. --go_opt=module="${MODULE}" \
  --go-grpc_out=. --go-grpc_opt=module="${MODULE}" \
  "${PROTO_DIR}/worker.proto"

echo "proto 代码已生成到 ${OUT_DIR}/"
