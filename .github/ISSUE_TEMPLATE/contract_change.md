---
name: Cross-team contract change
about: A contract with Entitlements, the AI team, Platform edge, IAM, Billing, Audit Log or Finance needs to change or does not match
title: '[CONTRACT] '
labels: contract
assignees: ''
---

## Which contract

- [ ] Entitlements (ENT-I1, ENT-I3, UM-I2, the ENT-D13 Valkey keys, `TenantEntitlementsChanged`)
- [ ] AI team (the usage feed `gateway-usage-q`, the Gateway allow-list, `backend` values)
- [ ] Platform edge (gateway routes, the ingress configuration API, the rate-limit Valkey)
- [ ] IAM (lifecycle events, AuthZ enrichment headers)
- [ ] Billing (`UsagePeriodClosed`, UM-I1)
- [ ] Audit Log (AL-5 admission, the `usage-audit-q` filter)
- [ ] Finance (the Bedrock CUR export, `PROVIDER_MODEL_MAP`, thresholds)
- [ ] Our own contract (a route, `errorCode`, event, queue, env var, metric or Helm key) — see `VERSIONING.md`

## What the LLD / contract says, and what is true

Cite the LLD section (or the other team's document) and the code or message that disagrees. Say
which side you checked and at which commit.

## Proposed change and owner

Who changes what. This service does **not** change a contract owned elsewhere: report it to the
owner. A change to ours needs a `docs/lld/rev-0.6-pending.md` row and notice to the consumers.

## Impact and sequencing

- Consumers affected, and whether the change is breaking (`VERSIONING.md`)
- Order of deployment, feature flags that must match (`FEATURE_CONVERSION_RESET`), what blocks go-live
- Hand-off document to add under `docs/contract-findings/`
