# .github

Everything GitHub reads for this repository: the CI and release workflows, the scripts they call, the review and issue templates, the code-owner rules and the security policy. Every gate a workflow runs is also a `make` target, so a green `make ci` locally is the bar CI applies (`make help` lists them).

## Workflows

| Workflow | Trigger | What it does |
|---|---|---|
| [`ci.yml`](workflows/ci.yml) | push, pull request, manual | The pipeline: `Validate / Test` and `Validate / Quality` (the two reusable workflows below), image build with layer cache, Trivy CVE scan (CRITICAL/HIGH/UNKNOWN, fixed only, SARIF + CycloneDX SBOM), smoke tests, a PR summary comment, and on `main` the push to GHCR with provenance, SBOM and a Cosign signature |
| [`validate-test.yml`](workflows/validate-test.yml) | called by `ci.yml` and `release.yml` | Unit, Postgres and integration suites with `-race` and merged coverage, the 95 % coverage gate, event-schema sync (`schema-gov`), and the e2e suite as a parallel job |
| [`validate-quality.yml`](workflows/validate-quality.yml) | called by `ci.yml` and `release.yml` | `go mod verify`, the invariant and metric scripts, `go vet`, `golangci-lint`, `go-arch-lint`, Swagger drift, Helm lint and render with kubeconform and promtool, the Helm rules (`test/helm`) |
| [`changelog-check.yml`](workflows/changelog-check.yml) | pull request touching `internal/`, `api/`, `deploy/` or `cmd/` | Fails when `CHANGELOG.md` has no entry for the change |
| [`release.yml`](workflows/release.yml) | a `v*` tag, manual (`tag` input) | validate → build (tag matches HEAD, CHANGELOG section exists, `cmd/server` for five platforms) → docker (push under a `scan-<sha>` tag only, Trivy, SBOM, SLSA provenance, Cosign sign and verify, **then** the release tags and `latest`) → **deploy-gate** (stable tags only: Helm `--atomic` by digest to `production`, digest check of all three workloads, availability and 2-minute 5xx gate, automatic `helm rollback` on any failure) → publish the GitHub Release. **A stable tag deploys to production; a pre-release tag (`-rc`, `-beta`) is built, scanned, signed and published but not deployed** |
| [`freeze-watchdog.yml`](workflows/freeze-watchdog.yml) | daily 09:00 UTC, manual | Alerts when an environment's `SCHEMA_FREEZE` variable has been `true` too long. It guards the schema-registration workflow IAM services have; **this repository has no such workflow yet** (Glue registration in CI is LLD rev 0.6 B-70), so today it only reads a variable nothing sets |

## Scripts (`scripts/`)

| Script | Gate or purpose | `make` |
|---|---|---|
| `arch-lint.sh` | `go-arch-lint` component and vendor boundaries, plus the stdlib-only check for `internal/core` (LLD §3.2) | `arch-lint` |
| `check-rls-guc.sh` | RLS-6: the tenant GUC is bound only transaction-locally through pgcommon | `invariant-checks` |
| `check-valkey-readonly.sh` | USG-INV-12: no write to `quota:*` keys; the reader files call no write command | `invariant-checks` |
| `check-database-access.sh` | No `database/sql`, no bare pgx pool construction; pools only through pgcommon | `invariant-checks` |
| `check-outbox-access.sh` | `outbox_events` is touched only through platform-events | `invariant-checks` |
| `check-events-platform.sh` | platform-events seams: `outbox.Enqueue*`, `inbox` store and `Process` only where allowed | `invariant-checks` |
| `check-forbidden-events-bypass.sh` | No SNS/SQS SDK outside `cmd/server/main.go` | `invariant-checks` |
| `check-metric-naming.sh` | Metric names, prefixes and suffixes read from the gincommon constructors | `metrics-lint` |
| `metrics-registry-lint.sh`, `metricslint.sh` | Registry lint, `metricslint refs` over `deploy/` and the runbooks, inventory is current | `metrics-lint` |
| `metrics-inventory.py`, `metric-registry-doc.py` | Extract the metric definitions and render `docs/observability/metric-registry.md` | `metrics-registry` |
| `check-swagger-stale.sh` | Regenerate Swagger and fail on a diff | `swag-check` (and the pre-commit hook) |
| `coverage-gate.sh` | The 95 % statement gate (`COVERAGE_THRESHOLD`) | `coverage-gate` |
| `helm-check.sh` | Lint, render (base, dev, staging, prod with the pipeline values), kubeconform, promtool | `helm-check` |
| `smoke-tests.sh` | Image ≤ 200 MB and exits non-zero on missing env | `test-smoke` |
| `prepare-release-binary.sh`, `verify-release-tag.sh`, `verify-changelog-entry.sh`, `extract-release-notes.sh`, `create-github-release.sh` | Release: binaries and checksums, tag and CHANGELOG checks, notes, the GitHub Release | — |
| `docker-build-prep.sh`, `set-source-date-epoch.sh`, `set-build-cache-targets.sh`, `export-image-provenance.sh`, `log-image-digest.sh` | Reproducible image build and supply-chain metadata | — |
| `pr-summary.js` | The PR summary comment (called through `actions/github-script`) | — |

## Templates and policy

| File | Purpose |
|---|---|
| [`pull_request_template.md`](pull_request_template.md) | The PR checklist: platform libraries only, invariants, HTTP and event contracts, migrations, observability, security, cross-team contracts, versioning, documentation |
| [`ISSUE_TEMPLATE/bug_report.md`](ISSUE_TEMPLATE/bug_report.md), [`feature_request.md`](ISSUE_TEMPLATE/feature_request.md), [`contract_change.md`](ISSUE_TEMPLATE/contract_change.md), [`config.yml`](ISSUE_TEMPLATE/config.yml) | Issue forms; blank issues are off, with links to the security policy and the runbooks |
| [`CODEOWNERS`](CODEOWNERS) | Review rules: the commercial team by default, plus the platform team for contracts, migrations, the system pool, the Valkey readers, the chart, the lint and architecture config and the release automation |
| [`SECURITY.md`](SECURITY.md) | Reporting and response timeline; the service's sensitive areas (RLS, the system pool, UM-I2, settlements, the read-only Valkey keys, no content) |
| [`dependabot.yml.disabled`](dependabot.yml.disabled) | A ready Dependabot config (gomod with the private-module registry, docker, actions), **disabled**; rename it to enable |

## Secrets and variables the workflows read

| Name | Kind | Used by | Purpose |
|---|---|---|---|
| `GO_PRIVATE_TOKEN` | secret | ci, validate-*, release | Read access to the private `platform-*` modules and the `platform-schemagov` tool (also the Docker build secret `go_private_token`) |
| `CI_REPO_READ_TOKEN` | secret (optional) | all checkouts | Falls back to `github.token` |
| `GITHUB_TOKEN` | automatic | ci, release, freeze-watchdog | GHCR login, release creation, step summaries |
| `KUBECONFIG_B64` | secret | release `deploy-gate` | The production cluster (passed through `env:`, never interpolated into shell text); **the release fails loudly without it** |
| `PROMETHEUS_URL` | variable | release `deploy-gate` | The 5xx health gate; the release fails without it |
| `K8S_NAMESPACE` | variable (optional) | release | Default `commercial` |
| `USAGE_METERING_IRSA_ROLE_ARN`, `USAGE_METERING_POSTGRES_CIDRS` | variables | release | Required: the chart refuses to render prod without them |
| `USAGE_METERING_OPERATOR_JWT_ISSUER`, `USAGE_METERING_OPERATOR_JWKS_URI` | variables | release | Required: the platform-realm JWT provider for the operator routes (`gateway.operator.jwt`); the chart refuses a staging or prod render without them |
| `USAGE_METERING_AWS_ENDPOINT_CIDRS`, `USAGE_METERING_VALKEY_CIDRS` | variables (optional) | release | Network policy egress |
| `SLACK_WEBHOOK_URL` | secret (optional) | freeze-watchdog | Escalation |
| `SCHEMA_FREEZE` | environment variable | freeze-watchdog | Set to `true` to freeze schema registration (no workflow acts on it here yet) |

## Action pinning

Every action in `workflows/` is pinned to a full commit SHA with the version as a trailing comment (`uses: owner/repo@<sha> # v1.2.3`), so a moved or hijacked tag cannot change what runs with `packages: write`, `id-token: write` or the production kubeconfig. To bump one: resolve the new tag with `gh api repos/OWNER/REPO/commits/<tag> --jq .sha`, replace the SHA and the comment together, and read the action's release notes first. The release also never leaves a vulnerable image tagged: images are pushed under `scan-<sha>`, scanned by digest, and tagged only afterwards.

## When you change something here

- A workflow or script: update this README, and run the same target locally (`make ci`, `make metrics-lint`, `make helm-check`, `make test-helm`) before pushing. The release workflow deploys to production: change it only with the platform team's review (CODEOWNERS enforces it).
- A new invariant gate: add the script, call it from `make invariant-checks` and `validate-quality.yml`, and list it above.
- A new required secret or variable: add it to the table above, to `CONTRIBUTING.md` and to `VERSIONING.md`'s release process.
