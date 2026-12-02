## Description

<!-- What this PR does and why, in a paragraph. Name the LLD sections it implements
     (docs/lld/commercial-lld-usage-metering-service.md) and any deviation: a deviation is a
     row in docs/lld/rev-0.6-pending.md (the approved LLD is not edited during the build). -->

---

## Type of change

- [ ] Bug fix
- [ ] New feature / route / job / metric
- [ ] Domain model or rule change (`internal/core/domain`)
- [ ] Refactor (no behaviour change)
- [ ] Database migration (`NNNNNN_<name>.{up,down}.sql`)
- [ ] Event contract change (`api/asyncapi.yaml`, `eventbus/schemas/`, or the usage-feed format)
- [ ] HTTP contract change (route, field, `errorCode`, problem type)
- [ ] Helm / deployment / network policy change
- [ ] Observability (metric, alert, runbook)
- [ ] Documentation or tests only
- [ ] **Breaking change** (see "Contract and versioning" below and `VERSIONING.md`)

---

## Testing

- [ ] Unit tests added or updated (`make test-unit`)
- [ ] Postgres / RLS tests added or updated (`make test-postgres`): a new table has RLS tests and a grant-matrix update
- [ ] Integration or e2e tests added or updated (`make test-integration`, `make test-e2e`)
- [ ] Helm tests updated if `deploy/` changed (`make test-helm`, `make helm-check`)
- [ ] All tests pass with the race detector (`make race`; `make ci` includes it)
- [ ] The Entitlements contract test was run if ENT-I1, ENT-I3, UM-I2 or the ENT-D13 keys are touched
- [ ] Manual testing done (describe below), if needed

---

## Checklist

### Code quality
- [ ] `make ci` passes locally: `tidy`, `fmt-check`, `vet`, `lint`, `arch-lint`, `check-metrics`, `invariant-checks`, `test-ci`, `coverage-gate` (95 %), `build`
- [ ] No debug output, commented-out code or hard-coded secrets, DSNs or tenant ids
- [ ] New exported symbols meant for reuse have godoc; a new package has a package comment

### Platform libraries only (LLD rev 0.6 B-76)
- [ ] Logs, metrics and traces go through platform-gincommon (no `log`, `slog`, `prometheus.New*`, OpenTelemetry tracer API)
- [ ] Database access goes through pgcommon (no `pgx`/`pgxpool`/`pgconn` import, no `database/sql`, no raw `Acquire`; `pgcommon.Tx`, `Rows`, `ErrNoRows`, `IsUnavailable`)
- [ ] Events, outbox, inbox, queues and Glue go through platform-events (no SQS/SNS SDK outside `cmd/server/main.go`, no hand-written receive loop, no raw outbox SQL)
- [ ] HTTP error bodies go through `gincommon.AbortWithProblem` (no `c.JSON` with a 4xx/5xx status)

### Domain and invariants (LLD §3.4)
- [ ] No USG-INV-* violated (run the `invariant-reviewer` agent): never enforces (1), never computes a limit (2), counts once (3), platform calls separate (4), restore only when admitted (5), last written stays (6), stale renders skipped (7), exactly-once ENT-I3 (8), closed totals immutable (9), no content or user (10), no IAM calls (11), never writes the token ceiling or counters (12)
- [ ] `make arch-lint` passes: nothing in `internal/core` imports an adapter, gin, pgx or go-redis
- [ ] A business write and its outbox row (and its AL-5 audit entry, where audited) share one transaction

### HTTP contract and errors
- [ ] New or changed route follows LLD §5.2 (group, guard, pool); the operator role and tenant checks run **before any database access**
- [ ] Errors use a type from `internal/adapter/inbound/http/problems.go`; an existing client-facing `errorCode` is unchanged; `docs/errors.md` updated for a new one
- [ ] `make swag` run and `docs/swagger/` committed (or no handler annotation changed)
- [ ] No `detail` carries `err.Error()`, SQL, tokens or tenant data

### Events and the usage feed
- [ ] New or changed produced event: `api/asyncapi.yaml` updated and `make extract-schemas` run, schemas committed
- [ ] It is enqueued through `eventbus.Publisher` inside the business transaction (never published directly)
- [ ] A new `usage-events` type that should be audited was handed off to Audit Log **before** it is published; one Billing or Notification consume was handed off to them
- [ ] Consumed events: failure class decided (dead-letter vs retry); lifecycle events use the envelope `time`
- [ ] Usage feed change: the hand-off to the AI team (`docs/contract-findings/`) is updated; the pinned fixture in `inbound/feed/testdata/` still passes
- [ ] No write to `quota:tenant:*` or `quota:usage:*` (USG-INV-12)

### Database and migrations
- [ ] New migration has matching `.up.sql` and `.down.sql`; numbering is monotonic; **no migration already on `main` is edited**
- [ ] New tenant table: `ENABLE` and `FORCE ROW LEVEL SECURITY`, `tenant_isolation` policy, `REVOKE ALL FROM PUBLIC`, exact grants to `usage_app` / `usage_system` (LLD §4.3); `TestGrants_MatchTheMatrix` updated
- [ ] Additive and two-release backward-compatible (no destructive change in the same release as the last use); indexes on large tables `CONCURRENTLY`
- [ ] The tenant GUC is bound transaction-locally (`set_config(…, true)`); no session-level `SET app.tenant_id`
- [ ] `.claude/database-schema.md` updated for a new table, grant or invariant

### Observability
- [ ] New metric: gincommon constructor, `commercial_usage_metering_*`, `_total` / `_seconds` suffixes, bounded labels (never `tenant_id`, `call_id`; not `outcome` or `route`: use `result`, `contract`); `make metrics-registry` run; added to `TestScrapeComplies`
- [ ] New alert names a runbook under `docs/runbooks/`; `make metrics-lint` passes
- [ ] No content, user id or email logged (USG-INV-10)

### Security
- [ ] No new cross-tenant data path; RLS tests added or updated
- [ ] New config fields are in `.env-example`, the README table and the right process's `secretKeys.*`; a required one is checked at start
- [ ] A new caller, path or egress peer changed the LLD §10.2 table, the NetworkPolicy and `test/helm/access_matrix_test.go` together

### Cross-team contracts
- [ ] No contract owned elsewhere (Entitlements, the AI team, Platform edge, IAM, Billing, Audit Log) is changed here; a disagreement is reported (`contract-checker` agent, `docs/contract-findings/`)
- [ ] `FEATURE_CONVERSION_RESET` still equals Entitlements' (both `true`)

### Contract and versioning (`VERSIONING.md`)
- [ ] Breaking change to a route, `errorCode`, event, owned queue name, required env var, Helm key, metric or alert name: called out below, with the consumers notified
- [ ] Money-relevant behaviour (add-on formulas, ENT-I3 `request_id`, period boundary, conversion reset, late-record window, closed-total immutability) is unchanged, or the change is flagged for Billing and Entitlements

### Documentation
- [ ] `CHANGELOG.md` `[Unreleased]` updated, a dated section, newest first (`changelog-check.yml` fails a PR touching `internal/`, `api/`, `deploy/` or `cmd/` without it)
- [ ] `docs/lld/rev-0.6-pending.md` updated for any difference from the approved LLD
- [ ] README, `ARCHITECTURE.md`, `.claude/CLAUDE.md` updated if routes, env vars, flows, rules or invariants changed
- [ ] The three review agents were run on the diff (`invariant-reviewer`, `docs-consistency-reviewer`, `contract-checker`)

---

## Migration notes

<!-- If this PR adds a migration: what it does, whether it is backward-compatible with the version
     running now, and whether a job (`cmd/jobs --job=...`) must run after deploy. -->

## Reviewer focus

<!-- Where reviewers should concentrate, e.g. "the RLS policy on the new table", "the settlement
     request_id derivation", "the dead-letter vs retry split in the new handler". -->

## Related issue

Closes #<issue-id>

---

## Deployment notes

<!-- Anything operators or other teams must know: migration steps, new required env vars or secrets,
     Helm value changes, a breaking contract change, a feature flag that must match another service's,
     go-live dependencies touched (see CHANGELOG "Known go-live dependencies"). -->
