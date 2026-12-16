#!/usr/bin/env bash
# The store tests truncate tables. Supply only a disposable database.
set -euo pipefail
: "${TEST_DATABASE_URL:?Set TEST_DATABASE_URL to a disposable PostgreSQL instance}"
cd "$(dirname "$0")/.."
mkdir -p coverage
go test -p 1 -count=1 -coverpkg=./... -coverprofile=coverage/native.out ./...
GOOS=js GOARCH=wasm go test -count=1 -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" \
  -coverprofile=coverage/wasm.out ./internal/webssh ./cmd/webssh
python3 scripts/coverage.py coverage/{native,wasm}.out
