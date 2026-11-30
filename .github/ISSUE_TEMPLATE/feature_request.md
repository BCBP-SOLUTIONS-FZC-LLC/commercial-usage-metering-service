---
name: Feature request
about: Propose a new endpoint, event, job, metric or service behaviour
title: '[FEAT] '
labels: enhancement
assignees: ''
---

## Problem / motivation
What problem does this solve? Which consumers or use cases are affected?

## Proposed solution
Describe the API or behaviour change you'd like.

```go
// Example: new endpoint, payload struct or domain type
```

## Affected areas
- [ ] HTTP API (new or changed route)
- [ ] Domain model
- [ ] Database schema (new migration)
- [ ] Event contract (`api/asyncapi.yaml` + `eventbus/schemas/`)
- [ ] Limit sync, ceiling read-back or renderer
- [ ] Jobs (new or changed CronJob)
- [ ] Helm / deployment config

## Event contract impact
If this adds or changes an event, describe the consumers affected (Billing, Notification, Audit Log, the AI team).

## LLD alignment
Reference the LLD section (`docs/lld/commercial-lld-usage-metering-service.md`) this aligns with or proposes to add.

## Alternatives considered
Other approaches you evaluated and why you ruled them out.

## Acceptance criteria
- [ ]
- [ ]
- [ ]

## Additional context
Links to related issues, HLD sections, ADRs, or prior art.
