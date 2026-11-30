# Security Policy

## Supported Versions

| Version | Supported |
|---------|-----------|
| 1.x     | ✅ Active |

Older major versions are not patched. Deploy the latest 1.x image.

## Reporting a Vulnerability

**Do not open a public GitHub issue for security vulnerabilities.**

Email: vijay@bcbpsolutions.com
Subject: `[commercial-usage-metering] Security vulnerability`

Include in your report:
- Description of the vulnerability and the affected component (HTTP handler, RLS policy, event payload, cache, CronJob, etc.)
- Steps to reproduce
- Potential impact (tenant data leakage, RLS bypass, quota bypass, privilege escalation, DoS, etc.)
- Suggested fix or patch (if any)

### Response timeline

| Step | Target |
|------|--------|
| Initial acknowledgement | 48 hours |
| Severity assessment | 5 business days |
| Patch release (critical/high) | 14 days |
| Public disclosure | After patch ships |

We follow responsible disclosure. Reporters will be credited in release notes unless anonymity is requested.

## Scope

Areas of particular sensitivity in this service (LLD §3.4, §10):

- **Row-Level Security (RLS)**: tenant isolation at the Postgres layer. A bypass would expose another tenant's usage, quota state and settlements.
- **GUC binding**: `app.tenant_id` is set per transaction through pgcommon (`SET LOCAL`). A wrong value would read or write another tenant's rows.
- **sysPool (`usage_system`, BYPASSRLS)**: used only by ingest, the worker, the jobs and non-tenant operator routes. Any other use is a defect.
- **Internal routes**: UM-I2 (`POST …/usage/addon-settlements`) is admitted only for Entitlements' mTLS principal. A bypass could settle add-on consumption early.
- **Add-on settlements**: every ENT-I3 call carries a deterministic `request_id` (USG-INV-8). A replay with a new id would report consumption twice.
- **Valkey ceiling keys**: this service only reads `quota:tenant:*` and `quota:usage:*` through a read-only ACL user (USG-INV-12). Any write is a defect.
- **No content, no user**: prompts, answers, user ids and emails are never stored, logged or emitted (USG-INV-10).
