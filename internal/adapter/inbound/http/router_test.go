package http

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestRouter(t *testing.T, cfg RouterConfig) http.Handler {
	t.Helper()
	gin.SetMode(gin.TestMode)
	log, err := logger.NewLogger("dev")
	require.NoError(t, err)
	cfg.GinConfig = gincommon.Config{Logger: log, ServiceName: "commercial-usage-metering", Domain: "commercial", Environment: "test"}
	return NewRouter(cfg).Handler()
}

func get(t *testing.T, h http.Handler, method, path string, header http.Header) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), method, path, nil)
	for k, v := range header {
		req.Header[k] = v
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func failing(context.Context) error { return errors.New("dial tcp 10.0.0.1:5432: secret detail") }
func passing(context.Context) error { return nil }

func TestHealth_AllPass(t *testing.T) {
	h := newTestRouter(t, RouterConfig{
		Readiness: map[string]Pinger{"postgres": PingerFunc(passing), "absent": nil},
		Liveness:  map[string]Pinger{"process": PingerFunc(passing)},
	})
	for _, path := range []string{"/livez", "/readyz"} {
		w := get(t, h, http.MethodGet, path, nil)
		assert.Equal(t, http.StatusOK, w.Code, path)
		assert.JSONEq(t, `{"status":"ok"}`, w.Body.String(), path)
	}
}

func TestHealth_NoChecks(t *testing.T) {
	h := newTestRouter(t, RouterConfig{})
	assert.Equal(t, http.StatusOK, get(t, h, http.MethodGet, "/readyz", nil).Code)
}

func TestReadyz_FailingCheckNamesItWithoutTheError(t *testing.T) {
	h := newTestRouter(t, RouterConfig{Readiness: map[string]Pinger{"postgres": PingerFunc(failing)}})
	w := get(t, h, http.MethodGet, "/readyz", nil)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	pr := decodeProblem(t, w)
	assert.Equal(t, "readiness check failed: postgres", pr.Detail)
	assert.NotContains(t, w.Body.String(), "10.0.0.1")
}

func TestLivez_Failing(t *testing.T) {
	h := newTestRouter(t, RouterConfig{Liveness: map[string]Pinger{"process": PingerFunc(failing)}})
	assert.Equal(t, http.StatusServiceUnavailable, get(t, h, http.MethodGet, "/livez", nil).Code)
}

// LLD §5.5: a known route with the wrong method is 405, not 404.
func TestWrongMethodOnKnownRouteIs405(t *testing.T) {
	h := newTestRouter(t, RouterConfig{})
	assert.Equal(t, http.StatusMethodNotAllowed, get(t, h, http.MethodPost, "/readyz", nil).Code)
	assert.Equal(t, http.StatusNotFound, get(t, h, http.MethodGet, "/nope", nil).Code)
}

func TestDocs_DisabledByDefault(t *testing.T) {
	h := newTestRouter(t, RouterConfig{})
	assert.Equal(t, http.StatusNotFound, get(t, h, http.MethodGet, "/swagger/index.html", nil).Code)
}

func TestDocs_TokenGuard(t *testing.T) {
	h := newTestRouter(t, RouterConfig{Docs: DocsConfig{Enabled: true, AuthToken: "s3cret"}})
	assert.Equal(t, http.StatusUnauthorized, get(t, h, http.MethodGet, "/swagger/index.html", nil).Code)
	w := get(t, h, http.MethodGet, "/swagger/index.html", http.Header{"Authorization": {"Bearer s3cret"}})
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestDocs_OpenWithoutToken(t *testing.T) {
	h := newTestRouter(t, RouterConfig{Docs: DocsConfig{Enabled: true}})
	assert.Equal(t, http.StatusOK, get(t, h, http.MethodGet, "/swagger/index.html", nil).Code)
}

func TestAsyncAPISpecIsServed(t *testing.T) {
	h := newTestRouter(t, RouterConfig{})
	w := get(t, h, http.MethodGet, "/asyncapi", nil)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "TenantQuotaWarning")
}
