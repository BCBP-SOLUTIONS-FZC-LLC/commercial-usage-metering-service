#!/usr/bin/env bash
# PreToolUse guard (Edit|Write|MultiEdit): blocks edits that CI would reject
# later. Exit 2 = block; stderr is fed back to Claude as the reason.
#   1. .env — local secrets/config; edit .env-example instead.
#   2. MIG-1 — a migration already on origin/main is never edited; schema
#      changes go in a new, additive NNNNNN_<name>.{up,down}.sql.
#   3. RLS-6 — a non-LOCAL SET app.tenant_id (leaks tenant across PgBouncer).
#   4. database/sql, pgxpool.New*/Connect, pgx.Connect in production Go.
#   5. check-forbidden-events-bypass — the AWS SNS/SQS SDK imported outside
#      cmd/{server,ingest,worker,jobs}/main.go.
#   6. check-events-platform — outbox.Enqueue* outside
#      internal/adapter/outbound/eventbus/publisher.go.
#   7. arch-lint — internal/core/* importing an adapter (LLD §3.2).
#   8. USG-INV-12 — production Go writing a Valkey key under quota:tenant:* or
#      quota:usage:* (Entitlements and the Rate Limit Service own them; this
#      service only reads them back).
# Only the text being written is checked (Write content, Edit new_string).
# Fails closed: any unexpected error (missing jq, bad JSON) blocks the edit.
# Best-effort only — file changes via Bash are not seen; CI is the gate.
set -euo pipefail
trap 'echo "guard-invariants.sh failed unexpectedly (line $LINENO); edit blocked. Install jq or fix the hook." >&2; exit 2' ERR

command -v jq >/dev/null || { echo "guard-invariants.sh needs jq (brew install jq); edit blocked." >&2; exit 2; }

input=$(cat)
file=$(jq -r '.tool_input.file_path // empty' <<<"$input")
[ -z "$file" ] && exit 0

# Normalise: absolute, symlinks resolved on the existing parent dir.
case "$file" in /*) ;; *) file="${CLAUDE_PROJECT_DIR:-$PWD}/$file" ;; esac
dir=$(dirname "$file")
while [ ! -d "$dir" ]; do dir=$(dirname "$dir"); done
file="$(cd "$dir" && pwd -P)${file#"$dir"}"
path="/${file#/}"
base=$(basename "$path")

content=$(jq -r '[.tool_input.content, .tool_input.new_string, (.tool_input.edits // [] | .[].new_string)] | map(select(. != null)) | join("\n")' <<<"$input")

block() { echo "Blocked ($1): $2" >&2; exit 2; }

# 1. .env
[[ "$base" == ".env" ]] && block ".env" ".env holds local config/secrets and is not edited by Claude. Edit .env-example instead, or ask the user to change .env."

# 2. MIG-1: a migration that exists on origin/main is immutable.
if [[ "$path" == */internal/adapter/outbound/postgres/migrations/*.sql ]]; then
  if top=$(git -C "$dir" rev-parse --show-toplevel 2>/dev/null); then
    top=$(cd "$top" && pwd -P)
    rel="${file#"$top"/}"
    if git -C "$top" cat-file -e "origin/main:$rel" 2>/dev/null; then
      block "MIG-1" "$base is already on main; migrations are additive only. Add a new NNNNNN_<name>.{up,down}.sql (next number after the highest in the directory) instead of changing it."
    fi
  fi
fi

is_prod_go=false
if [[ "$path" == *.go && "$path" != *_test.go && ( "$path" == */cmd/* || "$path" == */internal/* ) && "$path" != */test/* ]]; then
  is_prod_go=true
fi

# 3. RLS-6: non-LOCAL SET app.tenant_id.
if [[ ( "$path" == *.go || "$path" == *.sql ) && ( "$path" == */cmd/* || "$path" == */internal/* ) ]] \
  && { grep -iE '\bset[[:space:]]+"?app\.tenant_id"?[[:space:]]*(=|to\b)' <<<"$content" | grep -qviE '\bset[[:space:]]+local\b' \
       || grep -qiE "set_config[[:space:]]*\([[:space:]]*'app\.tenant_id'[^)]*,[[:space:]]*false[[:space:]]*\)" <<<"$content"; }; then
  block "RLS-6" "a session-level SET app.tenant_id leaks the tenant across PgBouncer backends. Use pgcommon.WithGUCSet inside RunInTx (SET LOCAL)."
fi

if $is_prod_go; then
  # 4. check-database-access
  if grep -q '"database/sql"' <<<"$content"; then
    block "check-database-access" "database/sql bypasses the pgcommon pool, GUC binding and tracing. Use pgx through pgcommon (internal/adapter/outbound/postgres)."
  fi
  if grep -Eq '\bpgxpool\.(New|NewWithConfig|Connect)[[:space:]]*\(|\bpgx\.Connect(Config)?[[:space:]]*\(' <<<"$content"; then
    block "check-database-access" "construct pools only via pgcommon.NewPool (internal/adapter/outbound/postgres/db.go) — never pgxpool directly."
  fi
  # 5. SNS/SQS SDK only in the process wiring files
  if ! [[ "$path" =~ /cmd/(server|ingest|worker|jobs)/main\.go$ ]] \
    && ! { [[ "$path" == */internal/adapter/inbound/feed/consumer.go ]] && ! grep -Eq '"github\.com/aws/aws-sdk-go-v2/service/sns' <<<"$content"; } \
    && grep -Eq '"github\.com/aws/aws-sdk-go-v2/service/(sns|sqs)(/[a-z0-9]+)*"' <<<"$content"; then
    block "events-bypass" "only cmd/{server,ingest,worker,jobs}/main.go may import the SNS/SQS SDK (to hand a client to platform-events). Publish via port.EventPublisher, consume via the registered platform-events handler."
  fi
  # 6. Outbox enqueue only in eventbus/publisher.go
  if [[ "$path" != */internal/adapter/outbound/eventbus/publisher.go ]] \
    && grep -v '^[[:space:]]*//' <<<"$content" | grep -Eq '\boutbox\.(Enqueue|EnqueueOrdered)[[:space:]]*\('; then
    block "events-platform" "outbox writes go only through eventbus.Publisher.Enqueue (internal/adapter/outbound/eventbus/publisher.go). Use port.EventPublisher from the tx context."
  fi
  # 7. Clean Architecture: core never imports an adapter.
  if [[ "$path" == */internal/core/* ]]; then
    hits=$(grep -Eo '"github\.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/[^"]*"' <<<"$content" || true)
    if [ -n "$hits" ]; then
      block "arch-lint" "internal/core must not import adapters ($(tr '\n' ' ' <<<"$hits")). Add a port interface in internal/core/port and implement it in the adapter."
    fi
  fi
  # 8. USG-INV-12: never write the ENT-D13 ceiling or the consumption counters.
  #    Key literals live only in the read-only readers (check-valkey-readonly.sh).
  if grep -Eq '"quota:' <<<"$content" \
    && ! [[ "$path" =~ /internal/adapter/outbound/valkey/(ceiling_reader|apicount_reader)\.go$ ]]; then
    block "USG-INV-12" "quota:* key names belong only in internal/adapter/outbound/valkey/{ceiling_reader,apicount_reader}.go, which read with Get/MGet (LLD §8.4.1, §18.3)."
  fi
  if grep -Eq '"quota:(tenant|usage):' <<<"$content" \
    && grep -Eq '\.(Set|SetNX|SetEX|SetEx|SetArgs|MSet|MSetNX|GetSet|GetDel|GetEx|Del|Unlink|Incr|IncrBy|IncrByFloat|Decr|DecrBy|Expire|ExpireAt|PExpire|PExpireAt|Persist|Rename|RenameNX|HSet|HDel|HIncrBy|Eval|EvalSha|EvalRO|Do|Pipelined|TxPipelined|Pipeline|TxPipeline|Run)[[:space:]]*\(' <<<"$content"; then
    block "USG-INV-12" "this service only reads quota:tenant:* and quota:usage:* (GET/MGET through the read-only ACL user, LLD §8.4.1, §18.3). Entitlements writes the ceiling; the Rate Limit Service writes the counters. A mismatch raises telemetry, never a write."
  fi
fi

exit 0
