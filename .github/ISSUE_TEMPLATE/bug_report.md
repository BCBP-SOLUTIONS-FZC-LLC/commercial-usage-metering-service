---
name: Bug report
about: Report a defect in the commercial-usage-metering service (HTTP API, event publishing, caching, reconciler, or database layer)
title: '[BUG] '
labels: bug
assignees: ''
---

## Description
A clear description of the bug.

## Service version
`github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service` — tag / commit SHA:

## Go version
`go version goX.Y.Z ...`

## Environment
- [ ] Local dev (`make run`)
- [ ] Docker Compose (`make docker-up`)
- [ ] Staging
- [ ] Production

## Affected area
- [ ] HTTP API (route: UM-T1 / UM-I1 / UM-I2 / UM-O1..UM-O7)
- [ ] Usage ingest (`gateway-usage-q`)
- [ ] Event consumption (`entitlement-usage-q` / `tenant-usage-q` / `membership-usage-q`)
- [ ] Event publishing (`usage-events`: quota warning / exceeded / restored, `UsagePeriodClosed`)
- [ ] Limit sync or token-ceiling read-back (worker)
- [ ] Period close / settlement (job: `period-close` / `period-close-catchup` / `late-usage-reclose` / other)
- [ ] Database / migrations
- [ ] Outbox or audit relay

## Steps to reproduce
1.
2.
3.

## Expected behaviour
What you expected to happen.

## Actual behaviour
What actually happened. Include error messages, HTTP status codes, log output, or stack traces.

```
// paste relevant log output or error here
```

## Minimal reproduction
```go
// paste the smallest snippet or curl command that triggers the bug
```

## Additional context
Any other relevant context (Postgres version, PgBouncer mode, VALKEY_URL set, feature flags, related issues, tenant ID if safe to share).
