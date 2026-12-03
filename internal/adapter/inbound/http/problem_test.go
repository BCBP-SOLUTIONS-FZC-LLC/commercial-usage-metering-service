package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/problem"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

// decodeProblem checks the RFC 9457 envelope every error response carries
// (media type, status in the body, a type, title, code and trace id) and
// returns it. Decoding is platform-gincommon's.
func decodeProblem(t *testing.T, w *httptest.ResponseRecorder) *problem.Problem {
	t.Helper()
	assert.True(t, problem.IsProblemContentType(w.Header().Get("Content-Type")), "Content-Type %q", w.Header().Get("Content-Type"))
	pr, err := problem.Decode(strings.NewReader(w.Body.String()))
	require.NoError(t, err, w.Body.String())
	assert.Equal(t, w.Code, pr.Status, "status in the body")
	assert.NotEmpty(t, pr.Type)
	assert.NotEmpty(t, pr.Title)
	assert.NotEmpty(t, pr.ErrorCode)
	assert.NotEmpty(t, pr.TraceID)
	return pr
}

// Every error, including the router's own 404 and 405, is a problem.
func TestProblem_RouterErrors(t *testing.T) {
	h := newTestRouter(t, RouterConfig{})
	pr := decodeProblem(t, get(t, h, http.MethodGet, "/nope", nil))
	assert.Equal(t, "ROUTE_NOT_FOUND", pr.ErrorCode)
	pr = decodeProblem(t, get(t, h, http.MethodPost, "/readyz", nil))
	assert.Equal(t, "METHOD_NOT_ALLOWED", pr.ErrorCode)
}

func TestProblem_DocsTokenIs401(t *testing.T) {
	h := newTestRouter(t, RouterConfig{Docs: DocsConfig{Enabled: true, AuthToken: "s3cret"}})
	w := get(t, h, http.MethodGet, "/swagger/index.html", nil)
	require.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Equal(t, "UNAUTHORIZED", decodeProblem(t, w).ErrorCode)
}

// A panic in a handler is a generic 500: no panic text, no internal detail.
func TestProblem_PanicIsGeneric500(t *testing.T) {
	h := newTestRouter(t, RouterConfig{Readiness: map[string]Pinger{"postgres": PingerFunc(func(context.Context) error { panic("secret panic: dial tcp 10.0.0.1:5432") })}})
	w := get(t, h, http.MethodGet, "/readyz", nil)
	require.Equal(t, http.StatusInternalServerError, w.Code)
	pr := decodeProblem(t, w)
	assert.Equal(t, "INTERNAL_ERROR", pr.ErrorCode)
	assert.Empty(t, pr.Detail)
	assert.NotContains(t, w.Body.String(), "secret")
	assert.NotContains(t, w.Body.String(), "10.0.0.1")
}

// A body that is not valid JSON is a 400 with a field-level validation error
// from gincommon; an oversize one is 413.
func TestProblem_BodyErrors(t *testing.T) {
	h, _, ops, _ := newOperatorRouter(t)
	path := "/api/v1/operator/tenants/" + umTenant + "/usage/corrections"
	w := do(t, h, http.MethodPost, path, withKey(opHdr(umTenant), "k1"), `{not json`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "VALIDATION_FAILED", decodeProblem(t, w).ErrorCode)

	w = do(t, h, http.MethodPost, path, withKey(opHdr(umTenant), "k2"), `{"reason":"r","month":"2026-10","resource":"llm_tokens","delta":0}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	pr := decodeProblem(t, w)
	assert.Equal(t, "VALIDATION_FAILED", pr.ErrorCode)
	require.NotEmpty(t, pr.ValidationErrors)
	assert.Equal(t, "delta", pr.ValidationErrors[0].Field)

	w = do(t, h, http.MethodPost, path, withKey(opHdr(umTenant), "k3"), strings.Repeat("x", 1<<15))
	require.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
	decodeProblem(t, w)
	assert.Zero(t, ops.calls, "no service call for a rejected body")
}

// Business errors keep their client-facing codes.
func TestProblem_BusinessCodesPreserved(t *testing.T) {
	h, _, _, _ := newOperatorRouter(t)
	path := "/api/v1/operator/tenants/" + umTenant + "/usage/corrections"
	w := do(t, h, http.MethodPost, path, withKey(opHdr(umTenant), "k4"), `{"month":"2026-10","resource":"llm_tokens","delta":5}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "REASON_REQUIRED", decodeProblem(t, w).ErrorCode)
}

// Cross-tenant access is 403 TENANT_MISMATCH, as before.
func TestProblem_TenantMismatchIs403(t *testing.T) {
	h, _, _, _ := newOperatorRouter(t)
	path := "/api/v1/operator/tenants/" + umTenant + "/usage/corrections"
	w := do(t, h, http.MethodPost, path, withKey(opHdr(addonID), "k5"), `{}`)
	require.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "TENANT_MISMATCH", decodeProblem(t, w).ErrorCode)
}

// A reason too long for the AL-5 metadata is a 400 naming the field, never a
// committed change with a dropped audit entry (Audit Log caps metadata at 8 KiB).
func TestProblem_ReasonTooLong(t *testing.T) {
	h, _, ops, _ := newOperatorRouter(t)
	path := "/api/v1/operator/tenants/" + umTenant + "/usage/corrections"
	for i, reason := range []string{strings.Repeat("é", domain.ReasonMaxRunes+1), "bad\\u0000nul"} {
		body := `{"reason":"` + reason + `","month":"2026-10","resource":"llm_tokens","delta":5}`
		w := do(t, h, http.MethodPost, path, withKey(opHdr(umTenant), "k"+string(rune('a'+i))), body)
		require.Equal(t, http.StatusBadRequest, w.Code, reason[:4])
		pr := decodeProblem(t, w)
		assert.Equal(t, "VALIDATION_FAILED", pr.ErrorCode)
		require.NotEmpty(t, pr.ValidationErrors)
		assert.Equal(t, "reason", pr.ValidationErrors[0].Field)
	}
	assert.Zero(t, ops.calls)
}
