package http

import (
	"context"
	"errors"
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

const (
	entPrincipal = "cluster.local/ns/commercial/sa/commercial-entitlements"
	umTenant     = "aaaaaaaa-0000-4000-8000-000000000001"
	addonID      = "bbbbbbbb-0000-4000-8000-000000000002"
)

type fakeSettler struct {
	err    error
	calls  int
	tenant string
}

func (f *fakeSettler) Settle(ctx context.Context, tenantID string) (service.SettleResult, error) {
	f.calls++
	f.tenant, _ = port.TenantFrom(ctx)
	if f.err != nil {
		return service.SettleResult{}, f.err
	}
	return service.SettleResult{TenantID: tenantID, PeriodStart: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), TokensSettled: 250_000, SettledThisPeriod: 250_000}, nil
}

type memIdem struct {
	rec     map[string][3]any
	saveErr error
	readErr error
}

func (m *memIdem) Replay(_ context.Context, key string, hash []byte) (int, []byte, bool, error) {
	if m.readErr != nil {
		return 0, nil, false, m.readErr
	}
	r, ok := m.rec[key]
	if !ok {
		return 0, nil, false, nil
	}
	if string(r[0].([]byte)) != string(hash) {
		return 0, nil, false, service.ErrIdempotencyKeyReused
	}
	return r[1].(int), r[2].([]byte), true, nil
}

func (m *memIdem) Save(_ context.Context, key string, hash []byte, status int, body []byte) error {
	if m.saveErr != nil {
		return m.saveErr
	}
	m.rec[key] = [3]any{hash, status, body}
	return nil
}

func post(t *testing.T, h http.Handler, tenant, key, body, xfcc string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost,
		"/api/v1/internal/tenants/"+tenant+"/usage/addon-settlements", strings.NewReader(body))
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	if xfcc != "" {
		req.Header.Set(headerXFCC, xfcc)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func xfccFor(principal string) string {
	return `By=spiffe://cluster.local/ns/commercial/sa/commercial-usage-metering;Hash=abc;URI=spiffe://` + principal
}

// UM-I2 (LLD §5.4): mTLS principal only, Idempotency-Key, 24 h replay.
func TestSettlementRoute(t *testing.T) {
	s, idem := &fakeSettler{}, &memIdem{rec: map[string][3]any{}}
	h := newTestRouter(t, RouterConfig{Settlement: &SettlementConfig{Settler: s, Idempotency: idem, CallerPrincipal: entPrincipal}})
	body := `{"reason":"pack_expiry","addon_id":"` + addonID + `"}`
	key := "settle:" + addonID + ":2026-11-20T00:00:00Z:2026-11-20T10:00:00Z"

	w := post(t, h, umTenant, key, body, xfccFor(entPrincipal))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"tokens_settled":250000`)
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	assert.Equal(t, umTenant, s.tenant, "the path tenant is bound for RLS")

	w = post(t, h, umTenant, key, body, xfccFor(entPrincipal))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 1, s.calls, "replayed, not settled again")

	w = post(t, h, umTenant, key, `{"reason":"pack_expiry","addon_id":"cccccccc-0000-4000-8000-000000000003"}`, xfccFor(entPrincipal))
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Contains(t, w.Body.String(), "IDEMPOTENCY_KEY_REUSED")

	for name, c := range map[string]struct {
		tenant, key, body, xfcc, code string
		status                        int
	}{
		"no principal":    {umTenant, "k1", body, "", "CALLER_NOT_ADMITTED", 403},
		"other principal": {umTenant, "k1", body, xfccFor("cluster.local/ns/billing/sa/commercial-billing"), "CALLER_NOT_ADMITTED", 403},
		"bad tenant":      {"x", "k1", body, xfccFor(entPrincipal), "VALIDATION_FAILED", 400},
		"no key":          {umTenant, "", body, xfccFor(entPrincipal), "VALIDATION_FAILED", 400},
		"bad body":        {umTenant, "k1", `{`, xfccFor(entPrincipal), "VALIDATION_FAILED", 400},
		"bad reason":      {umTenant, "k1", `{"reason":"refund","addon_id":"` + addonID + `"}`, xfccFor(entPrincipal), "VALIDATION_FAILED", 400},
	} {
		w := post(t, h, c.tenant, c.key, c.body, c.xfcc)
		assert.Equal(t, c.status, w.Code, name)
		assert.Contains(t, w.Body.String(), c.code, name)
	}

	for err, want := range map[error]string{
		domain.ErrTenantNotMetered:        "TENANT_NOT_METERED",
		domain.ErrIngestBehind:            "INGEST_BEHIND",
		domain.ErrSettlementDisabled:      "SETTLEMENT_DISABLED",
		domain.ErrEntitlementsUnavailable: "ENTITLEMENTS_UNAVAILABLE",
		errors.New("db down"):             "",
	} {
		s.err = err
		w := post(t, h, umTenant, "fresh-"+want, body, xfccFor(entPrincipal))
		assert.GreaterOrEqual(t, w.Code, 400, want)
		assert.Contains(t, w.Body.String(), want)
	}
	s.err = nil
	assert.Len(t, idem.rec, 1, "only a 200 is stored")

	idem.saveErr = errors.New("db down")
	assert.Equal(t, http.StatusInternalServerError, post(t, h, umTenant, "k2", body, xfccFor(entPrincipal)).Code)
	idem.readErr = errors.New("db down")
	assert.Equal(t, http.StatusInternalServerError, post(t, h, umTenant, "k3", body, xfccFor(entPrincipal)).Code)

	// Unconfigured caller principal admits nobody; no Settlement: no route.
	h2 := newTestRouter(t, RouterConfig{Settlement: &SettlementConfig{Settler: s, Idempotency: idem}})
	assert.Equal(t, http.StatusForbidden, post(t, h2, umTenant, "k", body, xfccFor(entPrincipal)).Code)
	h3 := newTestRouter(t, RouterConfig{})
	assert.Equal(t, http.StatusNotFound, post(t, h3, umTenant, "k", body, xfccFor(entPrincipal)).Code)
}

func TestPrincipalFromXFCC(t *testing.T) {
	assert.Empty(t, principalFromXFCC(""))
	assert.Empty(t, principalFromXFCC("By=x;Hash=y"))
	assert.Equal(t, "cluster.local/ns/a/sa/b", principalFromXFCC(`URI=spiffe://cluster.local/ns/x/sa/y,By=z;URI="spiffe://cluster.local/ns/a/sa/b"`),
		"the last element, quoted value")
}
