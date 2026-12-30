#!/usr/bin/env bash
set -euo pipefail

dist=$(cd -- "${1:-dist}" && pwd -P)
cd "$(dirname "$0")/.."
exec go run ./scripts/jmctl-package -dist "$dist" -version "${2:-dev}" -os "${3:-all}" -arch "${4:-amd64}"
