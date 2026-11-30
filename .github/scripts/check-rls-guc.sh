#!/usr/bin/env bash
# RLS-6 gate (LLD §4.3): the tenant GUC is bound only transaction-locally,
# through pgcommon (SET LOCAL inside RunInTx). A session-level binding survives
# on the PgBouncer backend and leaks the tenant into the next transaction.
# Rejects, case-insensitively, in Go and SQL under cmd/ and internal/:
#   SET app.tenant_id = … / SET app.tenant_id TO …   (not SET LOCAL)
#   set_config('app.tenant_id', …, false)            (session-level)
set -euo pipefail
cd "$(dirname "$0")/../.."

fail=0
set_hits=$(grep -RinE '\bset[[:space:]]+"?app\.tenant_id"?[[:space:]]*(=|to\b)' \
             --include='*.go' --include='*.sql' cmd/ internal/ 2>/dev/null \
           | grep -viE '\bset[[:space:]]+local\b' || true)
cfg_hits=$(grep -RinE "set_config[[:space:]]*\([[:space:]]*'app\.tenant_id'[^)]*,[[:space:]]*false[[:space:]]*\)" \
             --include='*.go' --include='*.sql' cmd/ internal/ 2>/dev/null || true)
for hits in "$set_hits" "$cfg_hits"; do
  if [ -n "$hits" ]; then
    echo "::error::Session-level app.tenant_id binding (RLS-6). Bind it with pgcommon (SET LOCAL inside RunInTx)."
    echo "$hits"
    fail=1
  fi
done
[ "$fail" -eq 0 ] || exit 1
echo "  ✔  RLS-6 GUC binding check passed"
