# Versioning and releases

This repository is a deployed service, not a library. What is versioned is the container image (`ghcr.io/bcbp-solutions-fzc-llc/commercial-usage-metering`), the Helm chart (`deploy/helm/`) and the runtime contract other services depend on. Versions are Git tags `vMAJOR.MINOR.PATCH` ([SemVer 2.0.0](https://semver.org/)), described in [CHANGELOG.md](CHANGELOG.md). A release tag needs a matching `## [x.y.z]` CHANGELOG section (`release.yml`).

## What counts as the runtime contract

| In scope (SemVer applies) | Out of scope |
|---|---|
| Routes UM-T1, UM-I1, UM-I2, UM-O1..UM-O7: method, path, request and response field names, `errorCode` values and statuses (LLD §5, §17) | `internal/*` packages and Go identifiers |
| Produced events on `usage-events` (`TenantQuotaWarning`, `TenantQuotaExceeded`, `TenantQuotaRestored`, `UsagePeriodClosed`) and their payload fields; owned queue names (LLD §7) | Envelope internals, Glue wire-format details |
| Required env var names and meanings (LLD §12) | Env var defaults, unless a new default breaks an invariant |
| Prometheus metric names `commercial_usage_metering_*` and the alert names (LLD §11) | Label cardinality, histogram buckets |
| Helm value keys operators set | Chart template structure |

| Bump | When |
|---|---|
| MAJOR | A breaking change to the contract above |
| MINOR | A new route, event, metric, optional env var or Helm value; an additive payload field |
| PATCH | A fix with no contract change |

Before `v1.0.0` anything may change (SemVer §4). The service has not been released.
