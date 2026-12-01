## Summary

<!-- One paragraph: what this PR does and why. List the LLD sections it implements (docs/lld/commercial-lld-usage-metering-service.md) and any deviation. -->

## Type of change

- [ ] Bug fix
- [ ] New feature / endpoint
- [ ] Domain model change
- [ ] Database migration (new `NNNNNN_<name>.{up,down}.sql`)
- [ ] Event contract change (`api/asyncapi.yaml` or `eventbus/schemas/`)
- [ ] Job change (`cmd/jobs/`)
- [ ] Helm / deployment configuration
- [ ] Refactoring / test coverage
- [ ] Documentation / observability

## Checklist

### Domain & invariants
- [ ] No USG-INV-* invariant violated (run the `invariant-reviewer` agent)
- [ ] `make arch-lint` passes: no adapter, gin, pgx or go-redis import in `internal/core/*`

### Database
- [ ] New migration file follows `NNNNNN_<name>.{up,down}.sql` naming (MIG-1)
- [ ] New tables have `ENABLE ROW LEVEL SECURITY`, `FORCE ROW LEVEL SECURITY`, `tenant_isolation` policy, `REVOKE ALL FROM PUBLIC`, and explicit `GRANT`
- [ ] Grants to `usage_app` / `usage_system` match LLD §4.3

### Events & cache
- [ ] New event type has a JSON Schema in `eventbus/schemas/` and entry in `api/asyncapi.yaml`
- [ ] New cache keys documented in `.claude/api-caching-events.md`
- [ ] No write to `quota:tenant:*` or `quota:usage:*` (USG-INV-12)

### API
- [ ] `make swag` run and `docs/swagger/` committed (or no handler annotations changed)
- [ ] New routes registered in `internal/adapter/inbound/http/router.go`

### Quality
- [ ] `make ci` passes locally (`tidy` + `fmt-check` + `vet` + `lint` + `arch-lint` + `check-metrics` + `invariant-checks` + `test-ci` + `coverage-gate` + `build`)
- [ ] `CHANGELOG.md` updated under `[Unreleased]`

## Migration notes

<!-- If this PR adds a migration: state what the migration does, whether it is backward-compatible with the current running version, and whether a job (`cmd/jobs --job=…`) must run after deploy. -->

## Test coverage

<!-- Describe which paths are covered by new/updated tests. If no tests added, explain why. -->

## Reviewer focus

<!-- Where should reviewers concentrate? E.g. "the RLS policy on the new table" or "the settlement request_id derivation". -->
