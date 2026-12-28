#!/usr/bin/env bash
# 对外契约按完整引用、方法和路径与 Gin 实际装配结果双向比对。
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
exec go run ./scripts/check-openapi
