#!/bin/sh
# 本地生成两个仓库使用的同一份契约，不修改现有 Worker RPC。
set -eu
cd "$(dirname "$0")/.."
# 与 scripts/proto-gen.sh 的 Go 插件版本匹配，避免无关的生成代码变化。
if [ "$(protoc-gen-go --version)" != "protoc-gen-go v1.34.2" ] || [ "$(protoc-gen-go-grpc --version)" != "protoc-gen-go-grpc 1.5.1" ]; then
  echo '需要 protoc-gen-go v1.34.2 和 protoc-gen-go-grpc 1.5.1' >&2
  exit 1
fi
buf generate proto/bot_game.proto --template '{"version":"v2","plugins":[{"local":"protoc-gen-go","out":"proto/botgamepb","opt":["paths=source_relative"]},{"local":"protoc-gen-go-grpc","out":"proto/botgamepb","opt":["paths=source_relative"]}]}'
if [ -n "${MCBOT_DIR:-}" ]; then
  test -f "$MCBOT_DIR/cmd/mcbot/grpcjm.go"
  mkdir -p "$MCBOT_DIR/internal/botgamepb"
  cp proto/botgamepb/bot_game*.pb.go "$MCBOT_DIR/internal/botgamepb/"
fi
