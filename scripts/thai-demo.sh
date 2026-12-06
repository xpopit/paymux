#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

port="${PAYMUX_DEMO_PORT:-18080}"
internal_port="${PAYMUX_DEMO_INTERNAL_PORT:-19100}"
runtime="${PAYMUX_DEMO_DIR:-$PWD/data/thai-demo}"
url="http://127.0.0.1:$port"

case "${1:-}" in
  check)
    go version
    bun --version
    tesseract --version
    langs="$(tesseract --list-langs)"
    printf '%s\n' "$langs"
    printf '%s\n' "$langs" | grep -qx eng
    printf '%s\n' "$langs" | grep -qx tha
    ;;
  build)
    exec make build-paymux
    ;;
  smoke)
    exec bash scripts/smoke.sh
    ;;
  smoke-thai)
    export PAYMUX_SMOKE_THAI_SLIP="${PAYMUX_SMOKE_THAI_SLIP:-scripts/smoke/testdata/promptpay-synthetic.png}"
    exec bash scripts/smoke.sh
    ;;
  start)
    umask 077
    mkdir -p "$runtime"
    runtime="$(cd "$runtime" && pwd -P)"
    key="$runtime/master.key"
    if [[ ! -s "$key" ]]; then
      if [[ -e "$runtime/paymux.db" ]]; then
        echo "Restore the master key for $runtime/paymux.db before restarting." >&2
        exit 1
      fi
      (set -o noclobber; openssl rand -base64 32 > "$key")
    fi
    printf 'Setup: %s/setup\nDashboard: %s/dashboard\nStop with Ctrl-C.\n' "$url" "$url"
    exec env -i PATH="$PATH" HOME="$HOME" \
      PAYMUX_ENV_FILE=/dev/null PAYMUX_ENV=development PAYMUX_DEV_SKIP_2FA=true \
      PAYMUX_LISTEN="127.0.0.1:$port" PAYMUX_INTERNAL_LISTEN="127.0.0.1:$internal_port" \
      PAYMUX_BASE_URL="$url" PAYMUX_TZ=Asia/Bangkok \
      PAYMUX_DATA_DIR="$runtime" PAYMUX_DATABASE_URL="sqlite://$runtime/paymux.db" \
      PAYMUX_MASTER_KEY_FILE="$key" bin/paymux serve
    ;;
  *)
    echo "Usage: $0 {check|build|smoke|smoke-thai|start}" >&2
    exit 2
    ;;
esac
