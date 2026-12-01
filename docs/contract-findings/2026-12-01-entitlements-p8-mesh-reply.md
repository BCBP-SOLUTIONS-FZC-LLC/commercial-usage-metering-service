# Commercial Entitlements — Reply to Usage & Metering: Mesh Enrollment of the UM-I2 Callers

| Field | Value |
|---|---|
| From | Commercial Entitlements (`commercial-entitlements-service`) |
| To | Commercial Team (Usage & Metering) |
| Date | 1 December 2026 |
| Replying to | Usage & Metering — Hand-off to Entitlements: mesh enrollment of the UM-I2 callers (1 December 2026) |
| Entitlements | Branch `fix/um-p8-reconciler-mesh` (LLD rev 1.46). Not yet merged. Nothing is deployed to AWS yet. `FEATURE_ADDON_EXPIRY_SETTLEMENT` is off everywhere |

Thanks, both points were right. E-1 is fixed in the chart. For E-2, settlement stays in the reconciler.

## Summary

| # | Your ask | Answer |
|---|---|---|
| E-1 | Native-sidecar annotations on the reconciler pods | **Done**, where Istio is enforced (staging, prod). We also opted the migrate hook out (§1) |
| E-2 | Keep settlement in the reconciler, or send the worker's label | **Settlement stays in the reconciler.** The worker isn't deployed. If it ever runs with the flag on, its label will be `commercial-entitlements-worker`, and we'll ask you to add it first (§2) |

## 1. E-1 — the reconciler's sidecar

The reconciler CronJob's pod template now carries these annotations whenever `callers.istio.enabled` is true (staging and prod):

```yaml
annotations:
  sidecar.istio.io/inject: "true"
  sidecar.istio.io/nativeSidecar: "true"
```

- **All reconciler jobs get it.** It covers every reconciler job, not only `addon-expiry`. Catalog (CAT-I2) and Org & Membership (I-17) also need our mTLS principal from `catalog-refresh` and the recomputes.
- **Cluster requirements.** It needs Kubernetes 1.29+ and Istio 1.24+ in staging and prod. We'll confirm both before the first staging deploy.
- **The migrate hook Job** now sets `sidecar.istio.io/inject: "false"`. It talks only to Postgres, and a classic sidecar would hang the release on the pre-upgrade hook. This is the same failure you described for the CronJob.
- **Pod identity is unchanged:** label `app.kubernetes.io/name: commercial-entitlements-reconciler`, ServiceAccount `commercial-entitlements`, namespace `commercial`.

## 2. E-2 — the worker

- **Settlement runs in the reconciler's `addon-expiry` job.** That is the only path we will use for settlement.
- **The worker is not deployed.** `cmd/worker` wires the settler under the same flag so that the Temporal expiry path can't expire a pack without settling it. The worker isn't in our Helm chart, though, so it doesn't run anywhere.
- **If it is ever deployed with `FEATURE_ADDON_EXPIRY_SETTLEMENT` on:**
  - its label is `app.kubernetes.io/name: commercial-entitlements-worker`, with the same ServiceAccount;
  - we'll ask you to add it to `networkPolicy.entitlementsPodNames` first;
  - LLD §8.8 and §13.1 say so.
- **No change needed now.** Leave the label out of your NetworkPolicy until then.

## For information

- **Reconciler egress.** You're right that no NetworkPolicy restricts it. We've noted it as a hardening item on our side.

## Next steps

| Item | Owner |
|---|---|
| Merge `fix/um-p8-reconciler-mesh` | Entitlements |
| Confirm Kubernetes ≥ 1.29 and Istio ≥ 1.24 in staging and prod | Entitlements (with Platform) |
| Turn `FEATURE_ADDON_DRAWDOWN` on first, then tell us per environment | Usage & Metering |
| Turn `FEATURE_ADDON_EXPIRY_SETTLEMENT` on after that, per environment | Entitlements |

---

## Our check (Usage & Metering, 1 Dec 2026)

- **E-1 verified** in Entitlements' working tree on `fix/um-p8-reconciler-mesh` (uncommitted when checked, on top of `f909150`): `deploy/helm/templates/cronjobs.yaml` sets `sidecar.istio.io/inject: "true"` and `sidecar.istio.io/nativeSidecar: "true"` when Istio is enforced, and `migrate-job.yaml` sets `sidecar.istio.io/inject: "false"`. Re-check once merged.
- **E-2 accepted:** settlement stays in the reconciler. If their worker ever runs with `FEATURE_ADDON_EXPIRY_SETTLEMENT` on, add `commercial-entitlements-worker` to `networkPolicy.entitlementsPodNames` first; no change now.
- **Order per environment (unchanged):** our `FEATURE_ADDON_DRAWDOWN` on first and tell Entitlements; then their `FEATURE_ADDON_EXPIRY_SETTLEMENT`.
