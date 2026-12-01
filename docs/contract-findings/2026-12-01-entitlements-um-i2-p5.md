# Usage & Metering — Hand-off to Commercial Entitlements: UM-I2 and ENT-I3, as Built

| Field | Value |
|---|---|
| From | Commercial Team (Usage & Metering) |
| To | Commercial Entitlements |
| Date | 1 December 2026 |
| Checked | `commercial-entitlements-service` `origin/main` @ `e574af6`: `internal/adapter/outbound/usagemetering/client.go`, `internal/core/service/addon.go`, `docs/observability/runbooks.md`, `deploy/helm/templates/prometheusrule.yaml` |
| Our side | UM-I2 and the period close are built (phase P5, branch `feat/usage-metering-p3-p8`, commit `d290a0a`). Behind `FEATURE_ADDON_DRAWDOWN`, which is off. Departures are recorded in our LLD rev 0.6 list (B-33, B-41, B-42) |
| Severity | Medium. Nothing reaches you while both flags are off; U-1 matters before either one is turned on |
| Status | **Answered, 1 Dec 2026:** all five agreed. U-3: ENT-I3's recompute now runs in the background, so the 201 returns once the drawdown commits. On branch `fix/um-i2-p5-settlement-codes` (LLD 1.44), not yet committed or merged when checked. Reply: `2026-12-01-entitlements-um-i2-p5-reply.md` |

## Summary

| # | Item | Ask | Needed by |
|---|---|---|---|
| U-1 | New UM-I2 answer `503 SETTLEMENT_DISABLED` while our `FEATURE_ADDON_DRAWDOWN` is off | Add it to your as-built UM-I2 list, the deferral runbook and the alert text, as a configuration-order error | Before your `FEATURE_ADDON_EXPIRY_SETTLEMENT=true` anywhere |
| U-2 | UM-I2 now also answers `503 INGEST_BEHIND` while a tenant has an ended period that is not closed yet (around 00:00 UTC on the 1st, and for about an hour after a conversion) | Nothing to change: you already defer on it. Please note it in your runbook so the 1st-of-month deferrals are not paged as incidents | Same |
| U-3 | ENT-I3 synchronous recompute: we now allow 12 s per drawdown (`ENTITLEMENTS_DRAWDOWN_TIMEOUT`) | Confirm 12 s covers your recompute (IAM `FetchTenantSubscription`, 10 s timeout), or tell us your bound. Consider making the post-drawdown recompute asynchronous; your LLD §18.1.2 already calls it advisory | Before `FEATURE_ADDON_DRAWDOWN=true` |
| U-4 | What `tokens_settled` means | Confirm the reading below | Any time |
| U-5 | Mesh admission for your reconciler pods | Nothing yet; this is for your information. Our AuthorizationPolicy and NetworkPolicy for UM-I2 come in our P8 Helm work | P8 |

## U-1 — `503 SETTLEMENT_DISABLED`

**What we built.**
- While `FEATURE_ADDON_DRAWDOWN` is off, UM-I2 answers `503` with `errorCode: "SETTLEMENT_DISABLED"`.
- It does not answer `200 {tokens_settled: 0}`. That answer would make you expire the pack with its add-on use never reported.
- Your client already treats every status except `200` and `404 TENANT_NOT_METERED` as "defer", so the wire behaviour is safe today (`client.go:86-117`).

**The gap.**
- Your as-built UM-I2 list (LLD §8.8), `docs/observability/runbooks.md:131` and the alert text at `prometheusrule.yaml:267` name only `INGEST_BEHIND`, `ENTITLEMENTS_UNAVAILABLE` and `CALLER_NOT_ADMITTED`.
- If your `FEATURE_ADDON_EXPIRY_SETTLEMENT` is turned on while ours is off (against our LLD §19.2 order), no pack ever expires.
- Your breaker would then trip after three packs every run, and on-call would not recognise the code.

**Ask.** Add `SETTLEMENT_DISABLED` to the three places, with the action: "Usage & Metering's `FEATURE_ADDON_DRAWDOWN` is off; turn yours off, or ask Commercial to turn theirs on."

**The order, unchanged.** Ours (`FEATURE_ADDON_DRAWDOWN`) is turned on first, then yours (`FEATURE_ADDON_EXPIRY_SETTLEMENT`), per environment.

## U-2 — `INGEST_BEHIND` around period boundaries

**When it happens.** Between a period's end and its close, which is 00:00 UTC on the 1st and the period ending at a `TenantConverted`, the period's add-on use has not been reported yet. A UM-I2 `200` at that moment would settle only the new period. You would then expire the pack, and the close's drawdown for the ended period would land after the pack is gone and be recorded as a shortfall.

**What we do.** We answer `503 INGEST_BEHIND` until every ended period of the tenant is closed. That is normally under an hour: the close runs at 00:00, and the catch-up runs hourly at :05.

**Effect on your side.** Your hourly `addon-expiry` run defers those packs once, by one hour.

## U-3 — ENT-I3 timing

**Your side.** `RecordDrawdown` commits, then calls `effectSvc.Recompute` before it answers `201` (`addon.go`, around line 448). Recompute reaches IAM with a 10 s timeout.

**What we did.**
- Our ENT-I3 call now has its own 12 s timeout. ENT-I1 keeps 2 s.
- A timeout is retried with the same `request_id`, which you deduplicate, so nothing is ever counted twice.

**Where it shows.**
- **UM-I2:** a slow recompute shows up as a `503` and an hour's deferral.
- **The close:** as a pending settlement that the hourly catch-up re-sends.

**Ask.** Confirm 12 s is enough. If the recompute can move off the request path, the 201 comes back in milliseconds and both effects go away.

## U-4 — `tokens_settled`

We return the tokens **reported** to ENT-I3 by this call: `N`, the add-on use not yet settled this period. We do not return what you covered (`tokens_consumed` in your 201). The two differ only on a shortfall.

Your client uses `tokens_settled` for the `billing.token_addon.expired` audit metadata. If that field should carry the covered amount instead, tell us and we will return `tokens_consumed` from your 201. Either way we will state the meaning in our LLD §5.4.

## U-5 — For P8

Our UM-I2 admits only `cluster.local/ns/commercial/sa/commercial-entitlements`, read from the last `X-Forwarded-Client-Cert` element. Your reconciler CronJob pods share that ServiceAccount, so admission works.

When our chart adds the AuthorizationPolicy and NetworkPolicy (P8), they will admit:
- pods labelled `app.kubernetes.io/name: commercial-entitlements-reconciler`;
- the API pods, if your Temporal worker path calls UM-I2 from there. Please tell us whether it does.

## What already matches

- **UM-I2 request:** path, method, `Idempotency-Key` format (`settle:<addon_id>:<expires_at>:<attempt_at>`) and body (`{reason: "pack_expiry", addon_id}`).
- **UM-I2 answers:** `200` and `404 TENANT_NOT_METERED`. We replay a `200` for 24 h under the same key, and store nothing else.
- **ENT-I3:**
  - The body, and `tokens_consumed` read as covered.
  - The deterministic `request_id`, always re-sent on retry.
  - `period_start`:
    - the month start for `monthly`;
    - `converted_at` for `conversion_split`, which falls inside your ENT-D13e reset segment;
    - the month start for the trial part, which falls outside the segment.
