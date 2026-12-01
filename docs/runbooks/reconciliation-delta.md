# Reconciliation delta (`UsageMeteringReconciliationDelta`, SEV-3)

The last completed reconciliation run for a provider has findings over FN-1: a gap above 2 % of the provider's figure **or** above 1,000,000 tokens. LLD §20.6, §8.11.

1. **Open the run:** `GET /api/v1/operator/usage/reconciliation-runs/:run_id` (UM-O3). Findings are sorted over-threshold first, by backend and day, by backend for the month, and by unmapped model.
2. **`unmapped_model` findings:** a provider model id isn't in `PROVIDER_MODEL_MAP`. The AI team gives the `backend` value, and Finance and Product approve the provider id (a new family needs Product approval). Then re-run the month with a **new key** (`…-2026-11-r2.csv`): a key whose run completed can't run again.
3. **Backend and day gaps:** compare them with collector restarts, forwarder incidents and DLQ redrives on those days.
4. **A confirmed gap with a known tenant:** record a UM-O4 correction with `reconciliation_finding_id`.
5. **Otherwise:** record the run as explained in the Finance review.

The gauge lives in the api pod that ran the run and resets when the pod restarts (B-58). The durable record is UM-O3.

**A run stuck in `running`:** after twice `RECON_RUN_TIMEOUT` (20 min) a new UM-O2 start with the same source takes it over, and an api restart marks it failed (B-57).
