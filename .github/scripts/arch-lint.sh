#!/usr/bin/env bash
# Clean Architecture gate (LLD §3, §3.2).
# 1. go-arch-lint: component and vendor boundaries (.go-arch-lint.yml).
# 2. go-arch-lint always allows the standard library, so it cannot keep
#    transport and storage packages out of the core. LLD §3.2 does: no
#    net/http, database/sql, pgx or go-redis anywhere under internal/core.
set -euo pipefail
cd "$(dirname "$0")/../.."

if ! command -v go-arch-lint >/dev/null; then
  go install github.com/fe3dback/go-arch-lint@v1.15.0
fi
go-arch-lint check --project-path .

banned='^(net/http(/.*)?|database/sql(/.*)?|github\.com/jackc/pgx(/.*)?|github\.com/redis/go-redis(/.*)?)$'
hits=$(go list -f '{{.ImportPath}}{{range .Imports}} {{.}}{{end}}' ./internal/core/... \
  | awk -v re="$banned" '{for (i=2;i<=NF;i++) if ($i ~ re) print $1 " imports " $i}')
if [ -n "$hits" ]; then
  echo "::error::internal/core imports a transport or storage package (LLD §3.2):"
  echo "$hits"
  exit 1
fi
echo "  ✔  core imports no net/http, database/sql, pgx or go-redis"
