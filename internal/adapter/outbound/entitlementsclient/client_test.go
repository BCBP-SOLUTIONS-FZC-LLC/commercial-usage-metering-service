package entitlementsclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

const tenant = "6f9c1b2e-0000-4000-8000-000000000001"

type recorder struct {
	mu   sync.Mutex
	seen []string
}

func (r *recorder) observe(route, outcome string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen = append(r.seen, route+"/"+outcome)
}

func newClient(t *testing.T, h http.HandlerFunc, cfg Config) (*Client, *recorder) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	rec := &recorder{}
	cfg.BaseURL = srv.URL
	cfg.Observe = rec.observe
	c, err := New(cfg)
	require.NoError(t, err)
	return c, rec
}

func problemJSON(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `{"type":"https://errors.company.com/platform/x","errorCode":"`+code+`"}`)
}

const entI1Body = `{
  "tenant_id": "` + tenant + `", "version": 44, "plan_code": "pro", "state": "trial",
  "feature_flags": [], "model_tier": "standard", "cause": "addon_change", "computed_at": "2026-11-30T10:00:00Z",
  "trial_profile": "trial-specific",
  "limits": {
    "llm_token_quota_monthly": {"value": 6000000, "addon_balance": 1000000},
    "api_request_budget_monthly": {"value": null},
    "api_rate_limit_rps": {"value": 20},
    "tender_limit": {"value": 10},
    "workflow_template_limit": {"value": 5}
  },
  "addon_eligibility": {"llm_tokens": {"eligible": true}},
  "a_future_field": {"x": 1}
}`

func TestEffectiveLimits_Parses(t *testing.T) {
	var got *http.Request
	c, rec := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		_, _ = io.WriteString(w, entI1Body)
	}, Config{})
	l, err := c.EffectiveLimits(WithCorrelationID(context.Background(), "corr-1"), tenant)
	require.NoError(t, err)

	assert.Equal(t, http.MethodGet, got.Method)
	assert.Equal(t, "/api/v1/internal/tenants/"+tenant+"/entitlements", got.URL.Path)
	assert.Equal(t, tenant, got.Header.Get("x-tenant-id"))
	assert.Equal(t, "corr-1", got.Header.Get("x-correlation-id"))
	assert.Empty(t, got.Header.Get("x-service-token"), "no token unless configured (D-4: dev only)")
	assert.Empty(t, got.Header.Get("Idempotency-Key"))

	assert.Equal(t, int64(44), l.Version)
	assert.Equal(t, domain.EntitlementActive, l.State, "trial is active")
	assert.Equal(t, "pro", l.PlanCode)
	assert.Equal(t, "standard", l.ModelTier)
	assert.Equal(t, "trial-specific", *l.TrialProfile)
	assert.Equal(t, int64(6_000_000), *l.TokenQuota)
	assert.Equal(t, int64(1_000_000), l.AddonBalance)
	assert.Nil(t, l.APIBudget, "null = unlimited")
	assert.Equal(t, int64(20), l.APIRateRPS)
	assert.Equal(t, []string{"ent_i1/ok"}, rec.seen)
}

func TestEffectiveLimits_AddonBalanceOmittedIsZero(t *testing.T) {
	body := strings.Replace(entI1Body, `"value": 6000000, "addon_balance": 1000000`, `"value": 5000000`, 1)
	c, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }, Config{})
	l, err := c.EffectiveLimits(context.Background(), tenant)
	require.NoError(t, err)
	assert.Zero(t, l.AddonBalance)
}

func TestEffectiveLimits_ServiceTokenWhenConfigured(t *testing.T) {
	var token string
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		token = r.Header.Get("x-service-token")
		_, _ = io.WriteString(w, entI1Body)
	}, Config{ServiceToken: "dev-token"})
	_, err := c.EffectiveLimits(context.Background(), tenant)
	require.NoError(t, err)
	assert.Equal(t, "dev-token", token)
}

// LLD §8.4 step 2, §18.1.1: classification is by status and errorCode.
func TestEffectiveLimits_ErrorClassification(t *testing.T) {
	cases := []struct {
		status  int
		code    string
		want    error
		outcome string
	}{
		{404, "NOT_FOUND", domain.ErrTenantUnknown, "not_found"},
		{404, "ROUTE_NOT_FOUND", domain.ErrEntitlementsRejected, "client_error"},
		{404, "", domain.ErrEntitlementsRejected, "client_error"},
		{405, "METHOD_NOT_ALLOWED", domain.ErrEntitlementsRejected, "client_error"},
		{400, "BAD_REQUEST", domain.ErrEntitlementsRejected, "client_error"},
		{401, "UNAUTHORIZED", domain.ErrEntitlementsRejected, "client_error"},
		{403, "FORBIDDEN", domain.ErrEntitlementsRejected, "client_error"},
		{409, "CONFLICT", domain.ErrEntitlementsRejected, "client_error"}, // ENT-I1: a 4xx is a defect (§8.4 step 2)
		{429, "", domain.ErrEntitlementsRejected, "client_error"},
		{500, "INTERNAL_ERROR", domain.ErrEntitlementsUnavailable, "unavailable"},
		{503, "SERVICE_UNAVAILABLE", domain.ErrEntitlementsUnavailable, "unavailable"},
		{302, "", domain.ErrEntitlementsUnavailable, "unavailable"},
		{422, "", domain.ErrEntitlementsRejected, "client_error"},
	}
	for _, tc := range cases {
		c, rec := newClient(t, func(w http.ResponseWriter, _ *http.Request) { problemJSON(w, tc.status, tc.code) }, Config{})
		_, err := c.EffectiveLimits(context.Background(), tenant)
		assert.ErrorIs(t, err, tc.want, "%d %s", tc.status, tc.code)
		assert.Equal(t, []string{"ent_i1/" + tc.outcome}, rec.seen, "%d %s", tc.status, tc.code)
	}
}

func TestEffectiveLimits_ContractBreaches(t *testing.T) {
	cases := map[string]string{
		"rps null (CD-2)":       strings.Replace(entI1Body, `"api_rate_limit_rps": {"value": 20}`, `"api_rate_limit_rps": {"value": null}`, 1),
		"rps missing":           strings.Replace(entI1Body, `"api_rate_limit_rps": {"value": 20},`, ``, 1),
		"budget value key gone": strings.Replace(entI1Body, `"api_request_budget_monthly": {"value": null}`, `"api_request_budget_monthly": {}`, 1),
		"quota value key gone":  strings.Replace(entI1Body, `{"value": 6000000, "addon_balance": 1000000}`, `{"addon_balance": 1000000}`, 1),
		"quota not an integer":  strings.Replace(entI1Body, `"value": 6000000`, `"value": "6000000"`, 1),
		"token quota missing":   strings.Replace(entI1Body, `"llm_token_quota_monthly": {"value": 6000000, "addon_balance": 1000000},`, ``, 1),
		"budget missing":        strings.Replace(entI1Body, `"api_request_budget_monthly": {"value": null},`, ``, 1),
		"no version":            strings.Replace(entI1Body, `"version": 44,`, ``, 1),
		"unknown state":         strings.Replace(entI1Body, `"state": "trial"`, `"state": "gone"`, 1),
		"other tenant":          strings.Replace(entI1Body, tenant, "6f9c1b2e-0000-4000-8000-000000000999", 1),
		"balance above value":   strings.Replace(entI1Body, `"addon_balance": 1000000`, `"addon_balance": 9000000`, 1),
		"not json":              `<html>`,
	}
	for name, body := range cases {
		c, rec := newClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }, Config{})
		_, err := c.EffectiveLimits(context.Background(), tenant)
		assert.ErrorIs(t, err, domain.ErrInvalidEntitlements, name)
		assert.Equal(t, []string{"ent_i1/invalid"}, rec.seen, name)
	}
}

func TestEffectiveLimits_Timeout(t *testing.T) {
	c, rec := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}, Config{Timeout: 50 * time.Millisecond})
	_, err := c.EffectiveLimits(context.Background(), tenant)
	assert.ErrorIs(t, err, domain.ErrEntitlementsUnavailable)
	assert.Equal(t, []string{"ent_i1/timeout"}, rec.seen)
}

func TestEffectiveLimits_TransportFailure(t *testing.T) {
	rec := &recorder{}
	c, err := New(Config{BaseURL: "http://127.0.0.1:1", Observe: rec.observe, Timeout: time.Second})
	require.NoError(t, err)
	_, err = c.EffectiveLimits(context.Background(), tenant)
	assert.ErrorIs(t, err, domain.ErrEntitlementsUnavailable)
	assert.Equal(t, []string{"ent_i1/unavailable"}, rec.seen)
}

func drawdown() domain.Drawdown {
	return domain.Drawdown{
		TenantID:    tenant,
		PeriodStart: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
		Tokens:      400_000,
		RequestID:   domain.SettlementRequestID(tenant, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), domain.SettlementPeriodClose, 1),
	}
}

func TestRecordDrawdown_SendsTheContract(t *testing.T) {
	var got *http.Request
	var body map[string]any
	c, rec := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":"8a1c0000-0000-4000-8000-000000000001","tenant_id":"`+tenant+
			`","limit_key":"llm_token_quota_monthly","tokens_consumed":250000,"period_start":"2026-11-01T00:00:00Z","request_id":"`+
			drawdown().RequestID+`","recorded_at":"2026-12-01T00:01:00Z"}`)
	}, Config{})
	d := drawdown()
	res, err := c.RecordDrawdown(context.Background(), d)
	require.NoError(t, err)

	assert.Equal(t, http.MethodPost, got.Method)
	assert.Equal(t, "/api/v1/internal/tenants/"+tenant+"/entitlements/drawdown", got.URL.Path)
	assert.Equal(t, d.RequestID, got.Header.Get("Idempotency-Key"))
	assert.Equal(t, tenant, got.Header.Get("x-tenant-id"))
	assert.Equal(t, "application/json", got.Header.Get("Content-Type"))
	assert.Equal(t, map[string]any{
		"limit_key": "llm_token_quota_monthly", "tokens_consumed": float64(400_000),
		"period_start": "2026-11-01T00:00:00Z", "request_id": d.RequestID,
	}, body)

	assert.Equal(t, int64(250_000), res.TokensCovered, "covered after a shortfall (ENT-D9)")
	assert.Equal(t, "8a1c0000-0000-4000-8000-000000000001", res.DrawdownID)
	assert.Equal(t, time.Date(2026, 12, 1, 0, 1, 0, 0, time.UTC), res.RecordedAt)
	assert.Equal(t, []string{"ent_i3/ok"}, rec.seen)
}

// LLD §18.1.2: 409, 5xx, timeouts are retried with the same id; 400/401/403/404/405 are not.
func TestRecordDrawdown_ErrorClassification(t *testing.T) {
	cases := []struct {
		status int
		code   string
		want   error
	}{
		{409, "CONFLICT", domain.ErrEntitlementsUnavailable},
		{500, "INTERNAL_ERROR", domain.ErrEntitlementsUnavailable},
		{503, "SERVICE_UNAVAILABLE", domain.ErrEntitlementsUnavailable},
		{400, "VALIDATION_FAILED", domain.ErrEntitlementsRejected},
		{401, "UNAUTHORIZED", domain.ErrEntitlementsRejected},
		{403, "FORBIDDEN", domain.ErrEntitlementsRejected},
		{404, "NOT_FOUND", domain.ErrEntitlementsRejected},
		{404, "ROUTE_NOT_FOUND", domain.ErrEntitlementsRejected},
		{405, "METHOD_NOT_ALLOWED", domain.ErrEntitlementsRejected},
		{429, "", domain.ErrEntitlementsUnavailable},
		// Outside the contract: alerted, but retried rather than failed.
		{422, "", domain.ErrEntitlementsUnavailable},
		{410, "", domain.ErrEntitlementsUnavailable},
	}
	for _, tc := range cases {
		c, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) { problemJSON(w, tc.status, tc.code) }, Config{})
		_, err := c.RecordDrawdown(context.Background(), drawdown())
		assert.ErrorIs(t, err, tc.want, "%d %s", tc.status, tc.code)
		assert.False(t, errors.Is(err, domain.ErrTenantUnknown), "ENT-I3 never reports an unknown tenant")
	}
}

// A 201 that cannot be trusted leaves the outcome unknown: retried with the same id.
func TestRecordDrawdown_UntrustworthyCreated(t *testing.T) {
	rid := drawdown().RequestID
	for name, body := range map[string]string{
		"not json":           `{`,
		"no id":              `{"tokens_consumed":1,"request_id":"` + rid + `"}`,
		"covered > reported": `{"id":"x","tokens_consumed":500000,"request_id":"` + rid + `"}`,
		"negative covered":   `{"id":"x","tokens_consumed":-1,"request_id":"` + rid + `"}`,
		"covered missing":    `{"id":"x","request_id":"` + rid + `"}`,
		"other request":      `{"id":"x","tokens_consumed":1,"request_id":"6f9c1b2e-0000-4000-8000-0000000000ff"}`,
		"request missing":    `{"id":"x","tokens_consumed":1}`,
	} {
		c, rec := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, body)
		}, Config{})
		_, err := c.RecordDrawdown(context.Background(), drawdown())
		assert.ErrorIs(t, err, domain.ErrEntitlementsUnavailable, name)
		assert.Equal(t, []string{"ent_i3/invalid"}, rec.seen, name)
	}
}

func TestRecordDrawdown_RefusesWithoutCalling(t *testing.T) {
	called := false
	c, rec := newClient(t, func(http.ResponseWriter, *http.Request) { called = true }, Config{})
	zero := drawdown()
	zero.Tokens = 0
	_, err := c.RecordDrawdown(context.Background(), zero)
	assert.ErrorIs(t, err, domain.ErrEntitlementsRejected, "N = 0 makes no call")
	noID := drawdown()
	noID.RequestID = ""
	_, err = c.RecordDrawdown(context.Background(), noID)
	assert.ErrorIs(t, err, domain.ErrEntitlementsRejected, "a request id is mandatory (USG-INV-8)")
	assert.False(t, called)
	assert.Empty(t, rec.seen)
}

func TestNew(t *testing.T) {
	c, err := New(Config{})
	require.NoError(t, err)
	assert.Equal(t, DefaultBaseURL, c.base.String())
	assert.Equal(t, DefaultTimeout, c.timeout)
	assert.Equal(t, DefaultDrawdownTimeout, c.ddTimeout, "ENT-I3 waits for Entitlements' recompute (B-41)")
	c, err = New(Config{BaseURL: "http://x:8080/", Timeout: 3 * time.Second, DrawdownTimeout: 4 * time.Second})
	require.NoError(t, err)
	assert.Equal(t, 4*time.Second, c.ddTimeout)
	assert.Equal(t, "http://x:8080", c.base.String())
	for _, bad := range []string{"::", "no-scheme", "http://"} {
		_, err := New(Config{BaseURL: bad})
		assert.Error(t, err, bad)
	}
}

func TestCorrelationID(t *testing.T) {
	_, ok := CorrelationID(context.Background())
	assert.False(t, ok)
	_, ok = CorrelationID(WithCorrelationID(context.Background(), ""))
	assert.False(t, ok)
	id, ok := CorrelationID(WithCorrelationID(context.Background(), "c"))
	assert.True(t, ok)
	assert.Equal(t, "c", id)
}

// A tenant id that is not a UUID never reaches Entitlements: a bad path could
// come back as 404 and look like an unknown tenant.
func TestInvalidTenantIDIsAClientDefect(t *testing.T) {
	called := false
	c, rec := newClient(t, func(http.ResponseWriter, *http.Request) { called = true }, Config{})
	_, err := c.EffectiveLimits(context.Background(), "")
	assert.ErrorIs(t, err, domain.ErrEntitlementsRejected)
	d := drawdown()
	d.TenantID = "../x"
	_, err = c.RecordDrawdown(context.Background(), d)
	assert.ErrorIs(t, err, domain.ErrEntitlementsRejected)
	assert.False(t, called)
	assert.Equal(t, []string{"ent_i1/client_error", "ent_i3/client_error"}, rec.seen)
}

// Redirects are never followed: the POST would become a GET and the dev
// token would go to another host.
func TestRedirectIsNotFollowed(t *testing.T) {
	var other bool
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { other = true }))
	t.Cleanup(target.Close)
	c, rec := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/x", http.StatusFound)
	}, Config{ServiceToken: "dev-token"})
	_, err := c.RecordDrawdown(context.Background(), drawdown())
	assert.ErrorIs(t, err, domain.ErrEntitlementsUnavailable)
	assert.False(t, other, "the redirect target is never called")
	assert.Equal(t, []string{"ent_i3/unavailable"}, rec.seen)
}

// The ENT-I3 period_start is sent at Postgres precision (microseconds).
func TestRecordDrawdown_PeriodStartPrecision(t *testing.T) {
	var body map[string]any
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":"x","tokens_consumed":1,"request_id":"`+body["request_id"].(string)+`"}`)
	}, Config{})
	d := drawdown()
	d.PeriodStart = time.Date(2026, 11, 18, 9, 30, 0, 123456789, time.UTC)
	_, err := c.RecordDrawdown(context.Background(), d)
	require.NoError(t, err)
	assert.Equal(t, "2026-11-18T09:30:00.123456Z", body["period_start"])
}
