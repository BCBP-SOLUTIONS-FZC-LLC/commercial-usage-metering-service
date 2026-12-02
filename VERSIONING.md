# Versioning and releases

This repository is a **deployed Go microservice**, not a library other services `go get`. `internal/` packages and `internal/envx` are private to this process, and the `go.mod` module path exists so this repo's own code compiles, not for import by sibling repos. What is versioned is the **runtime contract** (routes, events, configuration, metrics), delivered as a **container image** (`ghcr.io/bcbp-solutions-fzc-llc/commercial-usage-metering`) and a **Helm chart** (`deploy/helm/`) whose workloads all run that one image: the `api`, `ingest` and `worker` Deployments, seven CronJobs and the `migrate` hook.

The layout (SemVer, image tags, maintainer process) follows the sibling Commercial and IAM services, with the differences this service needs: five commands in one image, a migrate hook, CronJobs that close money-relevant periods, and an in-pipeline deploy gate.

## Semantic versioning (SemVer)

We use [SemVer 2.0.0](https://semver.org/): `MAJOR.MINOR.PATCH` (for example `v1.2.3`).

| Bump | When you change | Examples |
|---|---|---|
| **MAJOR** | A breaking change to the runtime contract (below) | Removing or renaming a route (UM-*), changing a route's method or path, removing or renaming a response field or an `errorCode`; changing a produced event's `type` or a payload field name; renaming an owned queue or the inbox consumer name (`gateway-usage-q` and the others are `processed_events.consumer` values); a new **required** env var or renaming one; changing what a Helm value key means; renaming a metric or an alert; a change that makes the service incompatible with the previous release's data (a non-additive migration) |
| **MINOR** | A new backward-compatible capability | A new route (a new ID, never a reused one), an additive response field, a new produced or consumed event type, a new optional env var or Helm value, a new metric or alert, a new CronJob, a new `errorCode` on an existing route that callers treat as an error class they already handle |
| **PATCH** | A backward-compatible fix | A bug fix (a wrong calculation, a consumer reading the wrong field), a performance change, a dependency bump with no observable behaviour change, a security fix, a documentation-only correction |

### What counts as the runtime contract

This service has no Go package for another service to import: its public API is the wire and deployment contract every caller and operator depends on. The LLD (§5 routes, §7 events, §11 observability, §12 configuration, §17 error taxonomy) is the full statement; `docs/errors.md` and `api/asyncapi.yaml` are its machine-readable parts.

| In scope (SemVer applies) | Out of scope (may change without a MAJOR) |
|---|---|
| The 10 business routes: **UM-T1** `GET /api/v1/tenants/:id/usage`; **UM-I1** `GET /api/v1/internal/tenants/:id/usage`; **UM-I2** `POST /api/v1/internal/tenants/:id/usage/addon-settlements`; **UM-O1** to **UM-O7** under `/api/v1/operator/` — method, path, documented request and response field names, status codes and `Idempotency-Key` semantics (LLD §5; `docs/swagger/`) | `GET /swagger/*`, `GET /asyncapi` content shape: documentation surfaces, not a contract a caller should parse |
| The **RFC 9457 problem** shape (`type`, `title`, `status`, `instance`, `traceId`, `errorCode`, `timestamp`, optional `detail`, `validationErrors[{field, message}]`) and the service's **`errorCode` values and their statuses** — the 16 in `docs/errors.md` (`REASON_REQUIRED`, `TENANT_MISMATCH`, `TENANT_NOT_METERED`, `RUN_EXISTS`, `IDEMPOTENCY_KEY_REUSED`, `INGEST_BEHIND`, `DB_UNAVAILABLE`, …) plus the platform codes gincommon emits (`VALIDATION_FAILED`, `ROUTE_NOT_FOUND`, `METHOD_NOT_ALLOWED`, `UNAUTHORIZED`, `INTERNAL_ERROR`) | Exact `detail` and `validationErrors[].message` wording; the problem `type` URI's host (platform-wide) |
| The 4 **produced events** on `usage-events` — `TenantQuotaWarning`, `TenantQuotaExceeded`, `TenantQuotaRestored`, `UsagePeriodClosed` — their `type`, payload field names and the `EventType` message attribute; `UsagePeriodClosed`'s **revision** semantics (`revision + 1`, a newer envelope `time`) | Envelope internals the platform-events library owns (framing, trace headers); the Glue schema version ids |
| The **consumed contracts** this service depends on and publishes a pinned copy of: the usage record on `gateway-usage-q` (an envelope with a UUID `id`, `ModelCallCompleted`), `TenantEntitlementsChanged`, the IAM lifecycle events, `TenantMembershipsPurged` (`api/asyncapi.yaml`, `internal/adapter/outbound/eventbus/schemas/`) and the **owned queue names** `gateway-usage-q`, `entitlement-usage-q`, `tenant-usage-q`, `membership-usage-q` (which are also the `processed_events.consumer` values) | The internal handling of a consumed event (what we read from it beyond the fields documented as read) |
| **Quota semantics**: the 80 % warning default (`QUOTA_WARNING_PCT`), once-per-limit-value events, the restore gate (USG-INV-5), `result`/`contract` label names on the documented metrics | Internal evaluation order, batch sizes, debounce timing |
| **Required env var names and meanings** (`.env-example`, LLD §12): `DATABASE_URL`, `DATABASE_SYSTEM_URL`, `MIGRATION_DATABASE_URL`, `GATEWAY_USAGE_QUEUE_URL`, the three consumer queue URLs, `SNS_TOPIC_USAGE_EVENTS_ARN`, `ENTITLEMENTS_BASE_URL`, `FEATURE_CONVERSION_RESET` (which **must equal Entitlements'**) and the other documented variables | Env var **defaults** (unless a new default breaks an invariant or a caller-visible behaviour); the platform libraries' own variables (`PG_*`, `SQS_*`, `OUTBOX_*`) beyond what we document |
| **`deploy/helm/values.yaml`** top-level keys and shapes operators set: `image`, `serviceAccount`, `externalSecret`, `secretKeys`, `mesh`, `istio`, `api`, `ingest`, `worker`, `cronjobs`, `migrate`, `networkPolicy`, `gateway`, `metrics`, `serviceMonitor`, `prometheusRule`, `env` | Chart internals (`_helpers.tpl`, template structure, the exact names of rendered objects other than those other teams' policies match) |
| **Pod identity**: ServiceAccount `commercial-usage-metering` and pod label `app.kubernetes.io/name: commercial-usage-metering` on **every** pod (other services' policies match them exactly), the component labels `api`, `ingest`, `worker`, `jobs`, `migrate` | Pod names, replica counts, resource requests within the chart's documented ranges |
| **Prometheus metric and alert names**: the 26 `commercial_usage_metering_*` metrics (`docs/observability/metric-registry.md`) and the 16 `UsageMetering*` alerts, each with a runbook | Label cardinality within the registry's bounds, histogram buckets, runbook wording |
| `GET /livez`, `GET /readyz` existence and meaning | The detail of a failing readiness check |
| **CronJob names and schedules** (`period-close`, `period-close-catchup`, `late-usage-reclose`, `partition-maintenance`, `trial-usage-report`, `outbox-prune`, `processed-events-prune`) and their effect on closed totals | Per-job timeouts and concurrency |
| The **database schema** as seen by the migration chain: migrations are additive and two-release backward-compatible; a table another team reads (none today) would be contract | Table and column internals not named above |

**Retired IDs are never reused.** A retired route, event type or `errorCode` stays unregistered; reusing one would silently change the meaning for a caller that still knows the old one. **`OPTIMISTIC_LOCK_CONFLICT`** appears in LLD §5.5 but no route returns it today; introducing it is a MINOR, not a fix.

**Contracts owned elsewhere are not versioned here.** This service *consumes* Entitlements (ENT-I1, ENT-I3, the ENT-D13 Valkey keys), the AI team's feed, Platform edge's configuration APIs, IAM's lifecycle events and Audit Log's AL-5 admission. A disagreement with one of them is reported to its owner (`docs/contract-findings/`), never "fixed" by a version bump here.

### Money-relevant behaviour

Closed totals feed Billing, so some changes are breaking **even though no route or field changes**: a different rule for `A`, `N` or `addon_consumed` (LLD §8.5), the ENT-I3 `request_id` derivation (`UUIDv5(tenant | period_start | kind | seq)`), the period boundary or the conversion-reset rule (`FEATURE_CONVERSION_RESET`, `converted_at`), the late-record revision window, or `period_totals` immutability (USG-INV-9). These ship as a **MAJOR**, or as a MINOR behind a feature flag that defaults off, and always with a CHANGELOG note and a hand-off to Billing and Entitlements.

### Guarantees

- **Pre-`v1.0.0` (current status):** per [SemVer §4](https://semver.org/#spec-item-4), anything may change at any time while the major version is `0`. The service has never been deployed to any environment (see [CHANGELOG.md](CHANGELOG.md)), so changes so far, including the Problem Details body and the `outcome` → `result` / `route` → `contract` metric label renames, shipped without a deprecation period. From the first deployment on, treat the contract above as stable and use `v0.MINOR` for breaking changes with migration notes until `v1.0.0`.
- **MAJOR (once `v1` ships):** no breaking change to the runtime contract within `v1.x`. A breaking change ships as `v2.0.0` with migration notes in the CHANGELOG, a compatibility window agreed with the affected teams (Entitlements, Billing, Audit Log, the AI team, Platform edge), and, for a renamed metric or label, a period that emits both names (the observability standard's compatibility process).
- **MINOR:** safe to redeploy without changing caller URLs, event filters or Helm values, unless you opt into the new capability.
- **PATCH:** a drop-in image replacement; upgrade recommended for security fixes (every image is CVE-scanned, see below).
- **Schema:** migrations are additive and two-release backward-compatible (LLD §19.1), so the previous release's pods keep running against the new schema during a rollout, and a rollback of the image needs no schema rollback.

## Supported releases

| Version | Status | Image tag | Notes |
|---|---|---|---|
| *(none tagged)* | **Unreleased** | — | [CHANGELOG.md](CHANGELOG.md) lives entirely under `[Unreleased]`. The Helm chart is `version: 0.1.0-p8`, `appVersion: "0.1.0"`; bump both in lockstep with the first tag, and drop the `-p8` suffix (a phase marker, not part of the SemVer scheme here) |
| `< v0.1.0` | — | — | No tagged Git releases |

**This service is not yet safe to release even when `make ci` is green.** `CHANGELOG.md`'s "Known go-live dependencies (open)" lists what blocks a first deployment; the ones that decide whether to tag:

- **Entitlements must confirm `FEATURE_CONVERSION_RESET=true`** is deployed in the target environment (both default to `true`). With the flags different, a conversion splits our period while the Gateway counter is not reset.
- **Audit Log must confirm the `usage-audit-q` filter** for `UsagePeriodClosed` before period closes are enabled in a shared environment (D-33).
- **The AWS topology and the Glue registration** (topic, four queues with DLQs, subscriptions with raw delivery and the `EventType` filters, the `usage-events` schemas) must exist (LLD rev 0.6 B-70); the api refuses to start without its Glue schemas.
- **The AI team must say the feed is live** (and keep `INGEST_REQUIRE_PAYER` off until then); the Gateway allow-list renderer stays off until UM-OQ-11 is agreed.
- **The Entitlements contract test** (`test/integration/entitlements_contract_test.go`) must pass against the target environment's Entitlements. Last run against Entitlements `e574af6` (PR #28): all four tests passed ([results](docs/contract-findings/2026-12-01-entitlements-contract-test-results.md)).

There is no formal support-window policy yet, since nothing runs in production against a tagged release. Once a `v1.0.0` ships, this section will define how long a superseded major line receives security-only fixes.

## Consume a release

This service is **not** consumed via `go get`: do not add this module as a dependency of another Go service. It is consumed as a **container image** on the mesh (tenant `/api/v1/tenants/*`, internal `/api/v1/internal/*`, operator `/api/v1/operator/*`, produced events on `usage-events`), deployed with the **Helm chart**.

### Pull and verify the image

Once a tag exists:

```bash
docker pull ghcr.io/bcbp-solutions-fzc-llc/commercial-usage-metering:v0.1.0
```

**Today** only `main`-branch images are published (`ci.yml`, tags `main` and `sha-<short>`). Every pushed image carries SLSA provenance and an SBOM and is signed keylessly with Sigstore/Cosign (no long-lived key), by `ci.yml` on `main` and by `release.yml` on a tag. Verify before deploying:

```bash
# main-branch builds (current; signed by ci.yml's push job)
cosign verify \
  --certificate-identity-regexp "^https://github\.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/.github/workflows/.*@refs/heads/(main|master)$" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  ghcr.io/bcbp-solutions-fzc-llc/commercial-usage-metering@<digest>

# tagged releases (signed by release.yml's docker job)
cosign verify \
  --certificate-identity-regexp "^https://github\.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/.github/workflows/.*@refs/tags/.*$" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  ghcr.io/bcbp-solutions-fzc-llc/commercial-usage-metering@<digest>
```

See [README.md § CI](README.md#ci) and [CONTRIBUTING.md § Deployment](CONTRIBUTING.md#deployment).

### Image tag scheme

`release.yml`'s `docker/metadata-action` step produces, per tag push:

| Tag pattern | Produced for | Example (from `v1.2.3`) |
|---|---|---|
| `vMAJOR.MINOR.PATCH` | Every release | `v1.2.3` |
| `vMAJOR.MINOR` | Every release | `v1.2` |
| `vMAJOR` | Every release | `v1` |
| `latest` | Stable releases only (no pre-release suffix) | `latest` |

Separately, `ci.yml` pushes the image on every merge to `main` with the branch name and `sha-<short>` tags, and the binary reports `main.buildVersion` = the commit SHA. **Pin production by a release tag or digest**, not `latest` or a `main` build.

| Pin style | Use when |
|---|---|
| `vMAJOR.MINOR.PATCH` | Production; exact reproducibility (recommended; also enables digest verification) |
| `vMAJOR.MINOR` | Accept PATCH updates automatically |
| `vMAJOR` | Accept MINOR and PATCH updates automatically; not recommended before `v1.0.0` |
| `latest` / a `main` build | Local and dev experiments only; never production |

### Deploy via Helm

```bash
helm upgrade commercial-usage-metering ./deploy/helm \
  --install --atomic --wait --timeout=10m \
  --namespace commercial \
  -f deploy/helm/values-prod.yaml \
  -f pipeline-values.yaml          # image.tag, the IRSA role, the Postgres and AWS-endpoint CIDRs
```

`image.tag` (`deploy/helm/values.yaml`) defaults to the chart's `appVersion` (`Chart.yaml`) when empty. Chart `version` and `appVersion` are bumped **manually** with the Git tag (see the maintainer process); they are not derived from it. Staging and prod renders **refuse to render** without the release pipeline's IRSA role and `networkPolicy.postgresCIDRs` (`test/helm/testdata/values-pipeline.yaml` shows the shape; `deploy/iam/README.md` the policy). Kubernetes ≥ 1.30 and Istio ≥ 1.24 are required (`kubeVersion` in `Chart.yaml`; native sidecars, the `preStop` sleep action).

The chart deploys the `api`, `ingest` and `worker` Deployments, **seven** CronJobs (`cmd/jobs --job=<name>`) and the `migrate` Job as a `post-install,pre-upgrade` hook, all from the same image. The hook applies the schema before the new pods start; because migrations are additive and two-release backward-compatible, an `--atomic` rollback of the pods is safe.

## Maintainer release process

`.github/workflows/release.yml` implements **validate → build → docker (CVE scan, sign) → deploy-gate → publish**. Read this before you tag: the **deploy gate is part of a stable release and is not skippable** — it deploys the just-published image (pinned by digest) to the `production` environment, so a stable tag is a production deployment decision, not only a version. Pre-release tags (`-rc`, `-beta`) skip the gate.

When cutting a tagged release:

1. **Merge** all changes for the release to `main`. Confirm the go-live dependencies in "Supported releases" are resolved (or no longer apply) and that the target environment's owners have confirmed their side (Entitlements, Audit Log, the AI team, Platform edge). Tagging over them ships a contract those teams have not caught up with.
2. **Update `CHANGELOG.md`:** move the `[Unreleased]` entries into a new `## [X.Y.Z] - YYYY-MM-DD` section. `release.yml`'s `build` job runs `.github/scripts/verify-changelog-entry.sh`, which fails the release if the section is missing, so cut it *before* tagging. Note breaking changes for API consumers and other teams explicitly.
3. **Bump `deploy/helm/Chart.yaml`'s `version` and `appVersion`** to `X.Y.Z` (and drop the `-p8` suffix for the first real tag).
4. **Run `make ci` locally** to confirm everything is green before tagging:
   ```bash
   make ci   # tidy, fmt-check, vet, lint, arch-lint, check-metrics, invariant-checks, test-ci (race), coverage-gate (95 %), build
   make metrics-lint && make helm-check && make test-helm
   ```
5. **Re-run the Entitlements contract test** against the target environment's Entitlements (`ENTITLEMENTS_CONTRACT_URL` and `_DB`; see CONTRIBUTING).
6. **Create and push an annotated tag**, which triggers `release.yml`:
   ```bash
   git tag -a v0.1.0 -m "v0.1.0"
   git push origin v0.1.0
   ```
7. **The release workflow** runs:
   - `validate-test` and `validate-quality`: the same reusable gates `ci.yml` uses, re-run at the exact tagged commit (the 95 % coverage gate, `go-arch-lint`, the invariant and metric scripts, Swagger drift, Helm render and the access matrix, `promtool`).
   - `build`: verifies the tag matches the checkout (`verify-release-tag.sh`), verifies the CHANGELOG entry exists, and cross-compiles the **`cmd/server`** binary for five platforms (`linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`, `windows/amd64`) with a `.sha256` each. The image carries all five commands; the standalone binary is the api only.
   - `docker`: builds and pushes the semver-tagged image (tag scheme above), scans it with Trivy (fails the release on CRITICAL/HIGH), generates a CycloneDX SBOM and SLSA provenance, signs with Cosign and verifies the signature.
   - `deploy-gate` (stable tags only; needs `KUBECONFIG_B64`, `PROMETHEUS_URL` and the `USAGE_METERING_*` environment variables, now including `USAGE_METERING_OPERATOR_JWT_ISSUER` and `USAGE_METERING_OPERATOR_JWKS_URI`; **fails loudly if any is missing**): `helm upgrade --install --atomic` to the `commercial` namespace with `values-prod.yaml` and pipeline values (image tag, IRSA role, CIDRs), verifies the deployed digest equals what was signed, waits for the `api`, `ingest` and `worker` rollouts, then a 2-minute Prometheus check that the 5xx rate stays under 1 %; on failure it runs `helm rollback`.
   - `publish`: creates the GitHub Release with the CHANGELOG section as notes, the binaries, checksums, SBOM and provenance attached. Runs only if `build`, `docker` and `deploy-gate` all succeeded.
8. **After the release:** confirm the first `period-close` window is healthy before the 1st of the month (the CronJobs are in the release), and the feed, limit and ceiling alerts are quiet.
9. **Notify consumers:** Entitlements (UM-I2 caller, ENT-I1/ENT-I3 counterpart, `FEATURE_CONVERSION_RESET`), Billing (`UsagePeriodClosed` revisions, UM-I1), Audit Log (`usage-audit-q` filter, AL-5 admission), the AI team (the feed envelope, the Gateway allow-list), Platform edge (gateway routes UM-T1 and UM-O1 to UM-O7, the configuration APIs), Finance (reconciliation and the trial report), Notification (`TenantQuota*`), and the frontend if UM-T1's body changed. Hand-offs live in `docs/contract-findings/`.

### Pre-release tags (optional)

| Tag pattern | Meaning |
|---|---|
| `v1.1.0-rc.1` | Release candidate; not for production unless approved |
| `v1.1.0-beta.1` | Early integration testing |

Both match the `v[0-9]*.[0-9]*.[0-9]*-*` tag trigger and produce a signed, scanned image, but **never a `latest` tag**, and `release.yml` **does not run the deploy gate for them**: a pre-release is built, scanned, signed and published, not deployed. A stable tag is the production deployment decision.

## Compatibility matrix

| commercial-usage-metering | Go (`go.mod`) | Platform libraries | Counterparts it is tested against | Platform |
|---|---|---|---|---|
| Unreleased (`main`) | `1.26.11` | `platform-gincommon/v2` v2.8.0, `platform-pgcommon/v2` v2.1.0, `platform-events/v2` v2.4.0, `platform-audit` v0.1.2 | Entitlements `e574af6` (PR #28) contract test; the AI team's forwarder message (`internal/adapter/inbound/feed/testdata/`, from their `eventcommon` 0.4.0, which tracks platform-events v2.2.1: not tested on a real queue); `platform-schemagov` 0.4 (`SCHEMA_GOV_IMAGE`) | Kubernetes ≥ 1.30, Istio ≥ 1.24, PostgreSQL 17 (compose; RDS in the platform), Valkey 8 (the rate-limit Valkey, read-only) |

None of those libraries is re-exported: a consumer of this *service* never needs them as a direct dependency. Callers depend on the HTTP and event contract, not on any Go package here. This service has no IAM client (USG-INV-11) and no Keycloak dependency.

Platform library bumps are PATCH or MINOR here when nothing observable changes, and a CHANGELOG entry either way. A library change that alters the wire contract (an envelope field, a metric name, an error body) is assessed against the contract table: it can force a MAJOR.

## Related files

| File | Purpose |
|---|---|
| [CHANGELOG.md](./CHANGELOG.md) | History per version (currently entirely `[Unreleased]`, with the open go-live dependencies) |
| [README.md](./README.md) | Mental model, API and event overview, local development, configuration, CI |
| [CONTRIBUTING.md](./CONTRIBUTING.md#deployment) | Branch, PR and commit rules; the deployment pipeline |
| [ARCHITECTURE.md](./ARCHITECTURE.md) | Layers, flows, invariants, failure domains, threat model |
| [docs/lld/commercial-lld-usage-metering-service.md](./docs/lld/commercial-lld-usage-metering-service.md) | The runtime contract in full (rev 0.5, approved) |
| [docs/lld/rev-0.6-pending.md](./docs/lld/rev-0.6-pending.md) | Changes found while building, applied to the LLD at its next revision |
| [docs/errors.md](./docs/errors.md) | The error catalog (a contract) |
| [docs/observability/metric-registry.md](./docs/observability/metric-registry.md) | The metric inventory (a contract) |
| [docs/runbooks/](./docs/runbooks/README.md) | One runbook per alert |
| [api/asyncapi.yaml](./api/asyncapi.yaml), [docs/swagger/](./docs/swagger/) | Event and HTTP contracts |
| [.github/workflows/ci.yml](./.github/workflows/ci.yml) | Image build, Trivy, smoke tests, push to GHCR on `main` |
| [.github/workflows/release.yml](./.github/workflows/release.yml) | Tag-triggered release (validate → build → docker → deploy-gate → publish) |
| [deploy/helm/Chart.yaml](./deploy/helm/Chart.yaml) | Chart `version` and `appVersion` |
| [go.mod](./go.mod) | Module path and Go version: not a consumable package |
