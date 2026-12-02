package http

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
)

const operatorID = "dddddddd-0000-4000-8000-000000000004"

type fakeQueries struct {
	viewErr, monthErr, driftErr error
	tenant                      string
	month                       time.Time
	limit                       int
	totalsLimits                []byte
}

func (f *fakeQueries) View(ctx context.Context, tenantID string) (domain.UsageView, error) {
	f.tenant, _ = port.TenantFrom(ctx)
	return domain.UsageView{TenantID: tenantID}, f.viewErr
}

func (f *fakeQueries) MonthView(ctx context.Context, _ string, month time.Time) (port.MonthView, error) {
	f.tenant, _ = port.TenantFrom(ctx)
	f.month = month
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	limit := int64(10)
	cs := "ref"
	return port.MonthView{
		Periods: []port.MonthPeriod{{
			Period: domain.Period{Start: start, End: start.AddDate(0, 1, 0), Kind: domain.PeriodMonthly}, Status: domain.PeriodClosed,
			Counters: []port.CounterRow{{Key: port.CounterKey{Resource: domain.ResourceLLMTokens}, UsedTenant: 5,
				State: domain.CounterState{EvaluatedLimit: &limit}}},
			Totals: []port.TotalsRow{{Revision: 1, Limits: f.totalsLimits}},
		}},
		Corrections: []domain.Correction{{ID: "c1", Resource: domain.ResourceLLMTokens, Delta: -3, ShortfallRef: &cs}},
	}, f.monthErr
}

func (f *fakeQueries) SyncDrift(ctx context.Context, limit int) ([]port.DriftRow, error) {
	_, bound := port.TenantFrom(ctx)
	if bound {
		return nil, errors.New("a tenant must not be bound on UM-O7")
	}
	f.limit = limit
	return nil, f.driftErr
}

type fakeOps struct {
	correctErr, syncErr error
	in                  service.CorrectionInput
	calls               int
	reason              string
}

func (f *fakeOps) Correct(ctx context.Context, tenantID string, in service.CorrectionInput) (service.CorrectionResult, error) {
	f.calls++
	f.in = in
	if f.correctErr != nil {
		return service.CorrectionResult{}, f.correctErr
	}
	rev := 2
	return service.CorrectionResult{CorrectionID: in.ID, AppliedRevision: &rev}, nil
}

func (f *fakeOps) LimitSync(_ context.Context, _ string, reason string) (int64, error) {
	f.calls++
	f.reason = reason
	return 44, f.syncErr
}

func do(t *testing.T, h http.Handler, method, path string, hdr map[string]string, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), method, path, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func tenantHdr(roles string) map[string]string {
	return map[string]string{headerTenantID: umTenant, headerTenantRoles: roles, headerUserID: operatorID}
}

func opHdr(tenant string) map[string]string {
	return map[string]string{headerTenantID: tenant, headerTenantRoles: "offline_access,platform_operator", headerUserID: operatorID}
}

// UM-T1 and UM-I1 (§5.2): roles by membership, x-tenant-id == :id, the
// path tenant bound for RLS; UM-I1 by mTLS principal.
func TestUsageRoutes(t *testing.T) {
	q := &fakeQueries{}
	h := newTestRouter(t, RouterConfig{Usage: &UsageConfig{Views: q, InternalPrincipals: []string{entPrincipal}}})
	path := "/api/v1/tenants/" + umTenant + "/usage"

	w := do(t, h, http.MethodGet, path, tenantHdr("tenant_member, tenant_admin"), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, umTenant, q.tenant)
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))

	for name, c := range map[string]struct {
		hdr    map[string]string
		path   string
		status int
		code   string
	}{
		"member only": {tenantHdr("tenant_member"), path, 403, "INSUFFICIENT_ROLE"},
		"mismatch": {map[string]string{headerTenantID: addonID, headerTenantRoles: "tenant_owner"}, path, 403,
			"TENANT_MISMATCH"},
		"bad id": {tenantHdr("tenant_owner"), "/api/v1/tenants/x/usage", 400, "VALIDATION_FAILED"},
	} {
		w := do(t, h, http.MethodGet, c.path, c.hdr, "")
		assert.Equal(t, c.status, w.Code, name)
		assert.Contains(t, w.Body.String(), c.code, name)
	}

	q.viewErr = domain.ErrTenantNotMetered
	w = do(t, h, http.MethodGet, path, tenantHdr("tenant_owner"), "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "TENANT_NOT_METERED")
	q.viewErr = errors.New("db down")
	w = do(t, h, http.MethodGet, path, tenantHdr("tenant_owner"), "")
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	q.viewErr = fmt.Errorf("%w: conn refused", domain.ErrDBUnavailable)
	w = do(t, h, http.MethodGet, path, tenantHdr("tenant_owner"), "")
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Contains(t, w.Body.String(), "DB_UNAVAILABLE")
	q.viewErr = nil

	ipath := "/api/v1/internal/tenants/" + umTenant + "/usage"
	w = do(t, h, http.MethodGet, ipath, map[string]string{headerXFCC: xfccFor(entPrincipal)}, "")
	assert.Equal(t, http.StatusOK, w.Code)
	w = do(t, h, http.MethodGet, ipath, map[string]string{headerXFCC: xfccFor("cluster.local/ns/x/sa/y")}, "")
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "CALLER_NOT_ADMITTED")
	w = do(t, h, http.MethodGet, "/api/v1/internal/tenants/x/usage", map[string]string{headerXFCC: xfccFor(entPrincipal)}, "")
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func newOperatorRouter(t *testing.T) (http.Handler, *fakeQueries, *fakeOps, *memIdem) {
	t.Helper()
	q, ops, idem := &fakeQueries{totalsLimits: []byte(`{"entitlement_version":44}`)}, &fakeOps{}, &memIdem{rec: map[string][3]any{}}
	now := func() time.Time { return time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC) }
	h := newTestRouter(t, RouterConfig{Operator: &OperatorConfig{Months: q, Drift: q, Ops: ops, Idempotency: idem, Now: now}})
	return h, q, ops, idem
}

// §10.4: platform_operator re-checked by membership, x-user-id a UUID,
// x-tenant-id == :id on tenant routes and the nil UUID otherwise.
func TestOperatorGuards(t *testing.T) {
	h, _, ops, _ := newOperatorRouter(t)
	path := "/api/v1/operator/tenants/" + umTenant + "/usage"
	for name, c := range map[string]struct {
		hdr    map[string]string
		path   string
		status int
		code   string
	}{
		"no role":    {map[string]string{headerTenantID: umTenant, headerTenantRoles: "tenant_owner", headerUserID: operatorID}, path, 403, "INSUFFICIENT_ROLE"},
		"no user":    {map[string]string{headerTenantID: umTenant, headerTenantRoles: "platform_operator"}, path, 400, "VALIDATION_FAILED"},
		"mismatch":   {opHdr(addonID), path, 403, "TENANT_MISMATCH"},
		"drift tid":  {opHdr(umTenant), "/api/v1/operator/usage/sync-drift", 403, "TENANT_MISMATCH"},
		"bad tenant": {opHdr(umTenant), "/api/v1/operator/tenants/x/usage", 400, "VALIDATION_FAILED"},
	} {
		w := do(t, h, http.MethodGet, c.path, c.hdr, "")
		assert.Equal(t, c.status, w.Code, name)
		assert.Contains(t, w.Body.String(), c.code, name)
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"), name)
	}
	w := do(t, h, http.MethodGet, "/api/v1/operator/usage/sync-drift",
		map[string]string{headerTenantID: nilTenant, headerTenantRoles: "tenant_owner", headerUserID: operatorID}, "")
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "INSUFFICIENT_ROLE")
	w = do(t, h, http.MethodPost, path+"/corrections", withKey(opHdr(umTenant), "big"), `{"reason":"`+strings.Repeat("x", 1<<15)+`"}`)
	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code, "body over 16 KiB")
	w = do(t, h, http.MethodPost, path+"/limit-sync", withKey(opHdr(umTenant), "big"), strings.Repeat("x", 1<<15))
	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
	w = do(t, h, http.MethodPost, path+"/corrections", opHdr(addonID), `{}`)
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Zero(t, ops.calls, "rejected before any service call")
}

// UM-O1 and UM-O7.
func TestOperatorReads(t *testing.T) {
	h, q, _, _ := newOperatorRouter(t)
	path := "/api/v1/operator/tenants/" + umTenant + "/usage"

	w := do(t, h, http.MethodGet, path+"?month=2026-11", opHdr(umTenant), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, umTenant, q.tenant, "path tenant bound")
	assert.Equal(t, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), q.month)
	body := w.Body.String()
	assert.Contains(t, body, `"month":"2026-11"`)
	assert.Contains(t, body, `"limits":{"entitlement_version":44}`)
	assert.Contains(t, body, `"evaluated_limit":10`)
	assert.Contains(t, body, `"shortfall_ref":"ref"`)
	assert.Contains(t, body, `"settlements":[]`)

	w = do(t, h, http.MethodGet, path, opHdr(umTenant), "")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), q.month, "default: current month")

	for _, m := range []string{"2027-01", "11-2026", "2026-13"} {
		w = do(t, h, http.MethodGet, path+"?month="+m, opHdr(umTenant), "")
		assert.Equal(t, http.StatusBadRequest, w.Code, m)
		assert.Contains(t, w.Body.String(), "INVALID_MONTH", m)
	}
	q.monthErr = domain.ErrPeriodNotFound
	w = do(t, h, http.MethodGet, path, opHdr(umTenant), "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "PERIOD_NOT_FOUND")
	q.monthErr = errors.New("db down")
	w = do(t, h, http.MethodGet, path, opHdr(umTenant), "")
	assert.Equal(t, http.StatusInternalServerError, w.Code)

	dpath := "/api/v1/operator/usage/sync-drift"
	w = do(t, h, http.MethodGet, dpath, opHdr(nilTenant), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"items":[]}`, w.Body.String())
	assert.Equal(t, 100, q.limit)
	w = do(t, h, http.MethodGet, dpath+"?limit=7", opHdr(nilTenant), "")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 7, q.limit)
	w = do(t, h, http.MethodGet, dpath+"?limit=0", opHdr(nilTenant), "")
	assert.Equal(t, http.StatusBadRequest, w.Code)
	q.driftErr = errors.New("db down")
	w = do(t, h, http.MethodGet, dpath, opHdr(nilTenant), "")
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func withKey(h map[string]string, key string) map[string]string {
	out := map[string]string{"Idempotency-Key": key}
	for k, v := range h {
		out[k] = v
	}
	return out
}

// UM-O4 (§5.4, §8.12): reason required, a deterministic correction_id from
// the key, 201, replayed for 24 h; the service's errors map to §5.5.
func TestCorrectionRoute(t *testing.T) {
	h, _, ops, idem := newOperatorRouter(t)
	path := "/api/v1/operator/tenants/" + umTenant + "/usage/corrections"
	body := `{"month":"2026-11","resource":"llm_tokens","delta":-120000,"reason":"Duplicate batch","shortfall_ref":null,` +
		`"reconciliation_finding_id":"` + addonID + `"}`

	w := do(t, h, http.MethodPost, path, withKey(opHdr(umTenant), "k1"), body)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Equal(t, domain.CorrectionID(umTenant, "k1"), ops.in.ID)
	assert.Equal(t, operatorID, ops.in.OperatorID)
	assert.Equal(t, int64(-120000), ops.in.Delta)
	require.NotNil(t, ops.in.FindingID)
	assert.Nil(t, ops.in.ShortfallRef)
	assert.Contains(t, w.Body.String(), `"applied_revision":2`)

	w = do(t, h, http.MethodPost, path, withKey(opHdr(umTenant), "k1"), body)
	assert.Equal(t, http.StatusCreated, w.Code)
	assert.Equal(t, 1, ops.calls, "replayed")
	w = do(t, h, http.MethodPost, path, withKey(opHdr(umTenant), "k1"), strings.Replace(body, "-120000", "-1", 1))
	assert.Equal(t, http.StatusConflict, w.Code)

	for name, c := range map[string]struct {
		key, body, code string
		status          int
	}{
		"no key":        {"", body, "VALIDATION_FAILED", 400},
		"bad json":      {"k2", `{`, "VALIDATION_FAILED", 400},
		"no reason":     {"k2", `{"month":"2026-11","resource":"llm_tokens","delta":1,"reason":" "}`, "REASON_REQUIRED", 400},
		"no month":      {"k2", `{"resource":"llm_tokens","delta":1,"reason":"r"}`, "INVALID_MONTH", 400},
		"zero delta":    {"k2", `{"month":"2026-11","resource":"llm_tokens","delta":0,"reason":"r"}`, "VALIDATION_FAILED", 400},
		"bad start":     {"k2", `{"month":"2026-11","resource":"llm_tokens","delta":1,"reason":"r","period_start":"x"}`, "VALIDATION_FAILED", 400},
		"bad shortfall": {"k2", `{"month":"2026-11","resource":"llm_tokens","delta":1,"reason":"r","shortfall_ref":"x"}`, "VALIDATION_FAILED", 400},
	} {
		w := do(t, h, http.MethodPost, path, withKey(opHdr(umTenant), c.key), c.body)
		assert.Equal(t, c.status, w.Code, name)
		assert.Contains(t, w.Body.String(), c.code, name)
	}

	ps := `{"month":"2026-11","resource":"llm_tokens","delta":1,"reason":"r","period_start":"2026-11-14T10:00:00Z"}`
	w = do(t, h, http.MethodPost, path, withKey(opHdr(umTenant), "k3"), ps)
	assert.Equal(t, http.StatusCreated, w.Code)
	require.NotNil(t, ops.in.PeriodStart)
	assert.Equal(t, time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC), *ops.in.PeriodStart)

	for err, want := range map[error]string{
		domain.ErrReasonRequired:                     "REASON_REQUIRED",
		domain.ErrInvalidCorrection:                  "VALIDATION_FAILED",
		domain.ErrPeriodNotFound:                     "PERIOD_NOT_FOUND",
		domain.ErrCorrectionBelowZero:                "CORRECTION_BELOW_ZERO",
		service.ErrIdempotencyKeyReused:              "IDEMPOTENCY_KEY_REUSED",
		fmt.Errorf("%w: x", domain.ErrDBUnavailable): "DB_UNAVAILABLE",
		errors.New("db down"):                        "",
	} {
		ops.correctErr = err
		w := do(t, h, http.MethodPost, path, withKey(opHdr(umTenant), "fresh-"+want), body)
		assert.GreaterOrEqual(t, w.Code, 400, want)
		assert.Contains(t, w.Body.String(), want)
	}
	ops.correctErr = nil
	assert.Len(t, idem.rec, 2, "only successes are stored")
	assert.Contains(t, keys(idem.rec), "UM-O4:"+umTenant+":k1", "the tenant is part of the stored key")

	idem.saveErr = errors.New("db down")
	w = do(t, h, http.MethodPost, path, withKey(opHdr(umTenant), "k9"), body)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	idem.saveErr, idem.readErr = nil, errors.New("db down")
	w = do(t, h, http.MethodPost, path, withKey(opHdr(umTenant), "k10"), body)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func keys(m map[string][3]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// UM-O5 (§5.4, B-47): reason required, 202 {desired_version}.
func TestLimitSyncRoute(t *testing.T) {
	h, _, ops, _ := newOperatorRouter(t)
	path := "/api/v1/operator/tenants/" + umTenant + "/usage/limit-sync"

	w := do(t, h, http.MethodPost, path, withKey(opHdr(umTenant), "s1"), `{"reason":"runbook 20.2"}`)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	assert.JSONEq(t, `{"desired_version":44}`, w.Body.String())
	assert.Equal(t, "runbook 20.2", ops.reason)

	w = do(t, h, http.MethodPost, path, withKey(opHdr(umTenant), "s2"), `{"reason":""}`)
	assert.Contains(t, w.Body.String(), "REASON_REQUIRED")
	w = do(t, h, http.MethodPost, path, withKey(opHdr(umTenant), "s2"), `[`)
	assert.Contains(t, w.Body.String(), "VALIDATION_FAILED")

	for err, want := range map[error]string{
		domain.ErrReasonRequired:   "REASON_REQUIRED",
		domain.ErrTenantNotMetered: "TENANT_NOT_METERED",
		errors.New("db down"):      "",
	} {
		ops.syncErr = err
		w := do(t, h, http.MethodPost, path, withKey(opHdr(umTenant), "fresh-"+want), `{"reason":"r"}`)
		assert.GreaterOrEqual(t, w.Code, 400, want)
		assert.Contains(t, w.Body.String(), want)
	}
}
