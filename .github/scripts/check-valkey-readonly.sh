#!/usr/bin/env bash
# USG-INV-12 gate (LLD §3.4, §8.4.1, §18.3): this service never writes the
# ENT-D13 token ceiling (quota:tenant:*, Entitlements') or the consumption
# counters (quota:usage:*, the Rate Limit Service's). It only reads them.
#
# 1. A "quota:" key literal may appear in production Go only in the read-only
#    reader files listed in READERS.
# 2. Those files may call no Valkey write or scripting command.
# The rate-limit Valkey ACL (GET/MGET only) makes this structural in AWS; this
# gate keeps the code honest before it gets there.
set -euo pipefail
cd "$(dirname "$0")/../.."

READERS_RE='^internal/adapter/outbound/valkey/(ceiling_reader|apicount_reader)\.go$'
WRITE_RE='\.(Set|SetNX|SetEX|SetEx|SetArgs|MSet|MSetNX|GetSet|GetDel|GetEx|Del|Unlink|Incr|IncrBy|IncrByFloat|Decr|DecrBy|Expire|ExpireAt|PExpire|PExpireAt|Persist|Rename|RenameNX|HSet|HDel|HIncrBy|Eval|EvalSha|EvalRO|Do|Pipelined|TxPipelined|Pipeline|TxPipeline)[[:space:]]*\(|\bScript\b.*\.Run[[:space:]]*\('

fail=0
while IFS= read -r f; do
  [[ "$f" == *_test.go ]] && continue
  if ! [[ "$f" =~ $READERS_RE ]]; then
    echo "::error file=$f::quota: key literal outside the read-only readers (USG-INV-12). Only internal/adapter/outbound/valkey/{ceiling_reader,apicount_reader}.go may name these keys."
    grep -n '"quota:' "$f" || true
    fail=1
  fi
done < <(grep -rlE '"quota:' --include='*.go' cmd/ internal/ 2>/dev/null || true)

while IFS= read -r f; do
  [[ "$f" =~ $READERS_RE ]] || continue
  if hits=$(grep -nE "$WRITE_RE" "$f"); then
    echo "::error file=$f::Valkey write or script command in a read-only reader (USG-INV-12). Use Get/MGet only."
    echo "$hits"
    fail=1
  fi
done < <(find internal/adapter/outbound/valkey -name '*.go' ! -name '*_test.go' 2>/dev/null || true)

[ "$fail" -eq 0 ] || exit 1
echo "  ✔  Valkey read-only check passed (USG-INV-12)"
