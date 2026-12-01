# Reply: Finance and Product to Usage & Metering, reconciliation follow-up (UM-OQ-13)

| Field | Value |
|---|---|
| **To** | Commercial Team (Usage & Metering) |
| **From** | Finance; Product |
| **Date** | 1 December 2026 |
| **Replying to** | `usage-metering-note-to-finance-reconciliation-follow-up.md` (1 Dec 2026) |
| **Outcome** | All four points resolved; no design change |

| # | Decision | Our side |
|---|---|---|
| 1 | Threshold: keep HLD FN-1, a finding when the variance exceeds 2 % of provider usage **or** 1,000,000 tokens. The earlier MAX proposal is withdrawn; no HLD change | No change; the code already does this (`ReconThresholds.Over`) |
| 2 | The AI team owns the `backend` side of `PROVIDER_MODEL_MAP`: the exact values the usage feed sends. Finance and Product approve the provider ids. Include inference-profile prefixes (`apac.anthropic.*`) and legacy ids (`anthropic.claude-3-5-sonnet-*`) where needed | Ask to the AI team drafted: `usage-metering-note-to-ai-team-provider-model-map.md` |
| 3 | Re-runs approved with revision-suffixed keys: `…-2026-11.csv`, `…-2026-11-r2.csv`, `-r3`; the first has no suffix. Each run records its key; runs are immutable. Separate buckets per environment; non-production never reads production exports | No code change (any key in the bucket is accepted, one run per key). Recorded in B-55; P8 sets the bucket per environment |
| 4 | Option (a): Finance applies "purchased only" by joining Billing's trial-purchase records by `tenant_id`; our metric and flag stay as they are; no Entitlements change | `addon_exhausted_tenants_pct` documented as an upper bound that includes grants (B-61) |

UM-OQ-13 now waits on: the AI team's backend values, Finance's sample month, and one end-to-end run with no schema or mapping errors.
