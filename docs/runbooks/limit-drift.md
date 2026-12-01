# Limit drift, propagation slow, restores held

Alerts: `UsageMeteringLimitPropagationSlow` (SEV-2), `UsageMeteringLimitVersionDrift` (SEV-2), `UsageMeteringLimitRenderFailing` (SEV-2), `UsageMeteringRestoreHeld` (SEV-3). LLD §20.2.

This service renders Entitlements' limits to the ingress (`ingress_api`) and, once UM-OQ-11 is agreed, the Gateway allow-list (`gateway_model_tier`). It never computes a limit (USG-INV-2).

1. **Find the tenants and target:** UM-O7.
   ```bash
   GET /api/v1/operator/usage/sync-drift?limit=100     # platform_operator, x-tenant-id = nil UUID
   ```
   It lists targets whose acknowledged version trails the desired one, and `gateway_tokens` rows with a ceiling mismatch (`mismatch_since`), worst lag first.
2. **`render_applies_total{outcome="failed"|"timeout"}` with no `acknowledged`:** the configuration API or the enforcement replicas are not applying. Page the owner: the AI team for the Gateway, Platform edge for the ingress. `limit_sync_state.last_error` holds the last error per tenant and target.
3. **Force one tenant** after the target recovers: UM-O5.
   ```bash
   POST /api/v1/operator/tenants/:id/usage/limit-sync   {"reason": "..."}   Idempotency-Key: <uuid>
   ```
4. **Never edit the enforcement configuration by hand** while `FEATURE_LIMIT_RENDER=true`: the next render overwrites it, and a hand edit is not audited.
5. **Restores held:** a quota restore waits for the new limit to be acknowledged (or, for `llm_tokens`, for the ceiling read-back). It clears once steps 1 to 3 resolve the drift.

## Token ceiling mismatch or missing

`UsageMeteringTokenCeilingMismatch` (`lower`: SEV-2, routed to Entitlements; `higher`: SEV-3) and `UsageMeteringTokenCeilingMissing` (SEV-2: tenants are refused).

This service **cannot and must not fix the ceiling** (USG-INV-12). Entitlements writes it (ENT-D13).

1. UM-O7 shows which tenants have a mismatch (`mismatch_since`). Compare the values as `usage_system`:
   ```sql
   SELECT tenant_id, desired_value, observed_value, observed_at, mismatch_since
   FROM limit_sync_state WHERE target = 'gateway_tokens' AND mismatch_since IS NOT NULL ORDER BY mismatch_since;
   ```
2. **`lower` by exactly `S`** (settled add-on tokens): Entitlements isn't adding settled add-on tokens (UM-OQ-15).
3. **`missing` for an unlimited tenant:** D-11 (UM-OQ-14), the unlimited sentinel.
4. **Any other case:** page Entitlements on-call to recompute or rebuild the tenant's snapshot (Entitlements runbook), then run UM-O5 to re-check.
5. **Many tenants missing at once:** suspect a Valkey eviction or failover. Page the AI team on-call (and Platform Infrastructure for the shared Valkey, CD-60).
6. Never write the key by hand.
