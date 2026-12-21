#!/usr/bin/env bash
# 编译 opsbot-server（Go 中间服单二进制）
# 用法: ./build.sh [web] [-o path]
set -euo pipefail
cd "$(dirname "$0")"

OUT=dist/opsbot-server
DO_WEB=0
if [[ "$(uname -s)" == MINGL* || "$(uname -s)" == MSYS* || "$(uname -s)" == CYGWIN* ]]; then
  OUT=dist/opsbot-server.exe
fi

while [[ $# -gt 0 ]]; do
  case "$1" in
    web) DO_WEB=1; shift ;;
    -o)
      [[ $# -ge 2 ]] || { echo "[build] -o 需要输出路径" >&2; exit 1; }
      OUT=$2
      shift 2
      ;;
    *)
      echo "[build] 未知参数: $1" >&2
      echo "        用法: ./build.sh [web] [-o path]" >&2
      exit 1
      ;;
  esac
done

if [[ "$DO_WEB" == 1 ]]; then
  echo "[build] 构建管理后台 web ..."
  (cd web && npm run build)
fi

mkdir -p "$(dirname "$OUT")" 2>/dev/null || true
echo "[build] go build -o $OUT ./cmd/server"
go build -o "$OUT" ./cmd/server
ls -la "$OUT"
echo "[build] OK"
