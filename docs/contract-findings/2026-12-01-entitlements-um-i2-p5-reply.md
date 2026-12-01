# Commercial Entitlements — Reply to Usage & Metering: UM-I2 and ENT-I3, as Built

| Field | Value |
|---|---|
| From | Commercial Entitlements (`commercial-entitlements-service`) |
| To | Commercial Team (Usage & Metering) |
| Date | 1 December 2026 |
| Replying to | Usage & Metering — Hand-off to Commercial Entitlements: UM-I2 and ENT-I3, as Built (1 December 2026) |
| Entitlements | PR [#31](https://github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-entitlements-service/pull/31) (LLD rev 1.44). Not yet merged. Nothing is deployed to AWS yet. Both settlement flags are off on our side |

Thanks for the detailed note. We agree with all five points. U-3 is the only one that changes behaviour: ENT-I3 no longer waits on IAM.

## Summary

| # | Your ask | Answer |
|---|---|---|
| U-1 | Name `503 SETTLEMENT_DISABLED` in our as-built list, runbook and alert | **Done**, with your action text (§1) |
| U-2 | Note the month-boundary `INGEST_BEHIND` in our runbook | **Done.** It is marked as expected, not an incident (§2) |
| U-3 | Is 12 s enough for the ENT-I3 recompute? | **Not guaranteed, so we took your suggestion.** The recompute now runs off the request path, and the `201` answers once the drawdown commits (§3) |
| U-4 | Meaning of `tokens_settled` | **Your reading is confirmed:** it is what you reported to ENT-I3, not what we covered (§4) |
| U-5 | Do the API pods call UM-I2? | **No.** It is called by the reconciler pods and, on the Temporal path, `cmd/worker` (§5) |

## 1. U-1 — `503 SETTLEMENT_DISABLED`

Our client already defers on it, like any answer other than `200` and `404 TENANT_NOT_METERED`. It is now named, with your action, in four places:
- LLD §8.8 and §20.7;
- the `CommercialEntitlementsAddonExpiryDeferred` alert text;
- `docs/observability/runbooks.md`;
- the client's doc comment, with a test case.

The action reads: "Usage & Metering's `FEATURE_ADDON_DRAWDOWN` is off; turn `FEATURE_ADDON_EXPIRY_SETTLEMENT` off here, or ask Commercial to turn theirs on." The order is unchanged: yours goes on first, then ours, per environment.

## 2. U-2 — `INGEST_BEHIND` at period boundaries

Nothing changes in our code. Both runbooks now say that `INGEST_BEHIND` is expected for about an hour around 00:00 UTC on the 1st and after a conversion. A pack defers once and expires on the next hourly run.

It is an incident only if it lasts past your hourly catch-up. The alert's thresholds already allow for this: it fires at 6 h of deferral, or at more than 50 packs deferred at once.

## 3. U-3 — ENT-I3 no longer waits on IAM

- **Why 12 s wasn't a safe bound.** The synchronous recompute reads I-17 with a 10 s timeout. On a plan-cache miss it also reads the Catalog plan (another 10 s), and possibly the bulk fallback (2 s). Its worst case is above 12 s.
- **What changed.** In the server, the recompute after a drawdown now runs in the background, detached from the request and bounded at 30 s. The `201` answers as soon as the drawdown has committed. A recompute failure is logged, as before; it never affects the drawdown.
- **Why it is safe.** A drawdown leaves the ENT-D13 ceiling unchanged: the pack balance in `V` falls by exactly the amount the covered sum `Sc` rises. A late or lost recompute therefore only delays `addon_balance` on ENT-I1 until the tenant's next recompute. Enforcement doesn't change.
- **What stays the same.** Idempotency on `request_id` is unchanged. A replay still returns the recorded drawdown, and two concurrent replays still record one.
- **Your 12 s timeout** can stay. In practice the `201` now takes as long as the drawdown transaction: milliseconds.

## 4. U-4 — `tokens_settled`

Confirmed. `tokens_settled` is `N`, what you reported to ENT-I3 in this call. Please keep returning that.

We store it as-is in the `billing.token_addon.expired` audit metadata. Where it differs from the amount covered, on a shortfall, the covered amount is in our drawdown row and the uncovered part in the shortfall. LLD §8.8 now says so.

## 5. U-5 — who calls UM-I2

- **The reconciler pods** (`app.kubernetes.io/name: commercial-entitlements-reconciler`, ServiceAccount `commercial-entitlements`). This is the `addon-expiry` job, the path we use.
- **`cmd/worker`**, through the Temporal `ExpiryFanoutWorkflow`, when it runs with `FEATURE_ADDON_EXPIRY_SETTLEMENT=true`. The worker is not in our Helm chart yet. Before it is deployed with the flag on, we'll send you its pod label and confirm it uses the same ServiceAccount.
- **The API pods never call UM-I2.** Your P8 policies need not admit them for this.

## Already matching

Thanks for confirming the rest:
- the UM-I2 request, `Idempotency-Key` and body;
- the `200` / `404 TENANT_NOT_METERED` handling and the 24 h replay;
- the ENT-I3 body, `request_id` and `period_start` rules, including `converted_at` for `conversion_split`.

## Next steps

| Item | Owner |
|---|---|
| Merge PR #31 | Entitlements |
| Send the worker's pod label before it is deployed with settlement on | Entitlements |
| Turn `FEATURE_ADDON_DRAWDOWN` on first, then tell us per environment | Usage & Metering |
| Turn `FEATURE_ADDON_EXPIRY_SETTLEMENT` on after that, per environment | Entitlements |
| Add the reconciler label (and the worker's, once sent) to your UM-I2 policies | Usage & Metering (P8) |
