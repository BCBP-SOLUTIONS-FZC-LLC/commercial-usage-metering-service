package ratelimitconfig

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// stubAPI is the §18.2 configuration API as Platform edge agreed it.
type stubAPI struct {
	mu       sync.Mutex
	puts     []string
	idem     []string
	deletes  []string
	active   bool
	revision string // as raw JSON
	status   int
	body     string
}

func (s *stubAPI) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.status != 0 {
			w.WriteHeader(s.status)
			_, _ = io.WriteString(w, s.body)
			return
		}
		switch {
		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/tenants"):
			b, _ := io.ReadAll(r.Body)
			s.puts = append(s.puts, r.URL.Path+" "+string(b))
			s.idem = append(s.idem, r.Header.Get("Idempotency-Key"))
			assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"revision":`+s.revision+`}`)
		case r.Method == http.MethodDelete:
			s.deletes = append(s.deletes, r.URL.Path)
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"revision":`+s.revision+`}`)
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/revisions/"):
			rev := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			_ = json.NewEncoder(w).Encode(map[string]any{"revision": json.RawMessage(rev), "replicas": []any{},
				"active_everywhere": s.active})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

const tenant = "aaaaaaaa-0000-4000-8000-000000000001"

func newRenderer(t *testing.T, s *stubAPI) *Renderer {
	srv := httptest.NewServer(s.handler(t))
	t.Cleanup(srv.Close)
	r, err := New(Config{IngressBaseURL: srv.URL + "/", GatewayBaseURL: srv.URL})
	require.NoError(t, err)
	return r
}

// §18.2: upsert, revision, active_everywhere (A-1), remove.
func TestIngressApplyStatusRemove(t *testing.T) {
	s := &stubAPI{revision: `451`, active: true}
	r := newRenderer(t, s)
	ctx := context.Background()
	assert.True(t, r.Configured(domain.TargetIngressAPI))
	budget := int64(50_000)
	rev, err := r.Apply(ctx, domain.TargetIngressAPI, "apply-1", []domain.DesiredValueFor{
		{TenantID: tenant, Value: domain.DesiredValue{Target: domain.TargetIngressAPI, RPS: 20, Budget: &budget}},
		{TenantID: "bbbbbbbb-0000-4000-8000-000000000002", Value: domain.DesiredValue{Target: domain.TargetIngressAPI, RPS: 5}},
	})
	require.NoError(t, err)
	assert.Equal(t, "451", rev)
	assert.Equal(t, "/v1/ingress/tenants "+
		`[{"tenant_id":"`+tenant+`","rps":20,"budget":50000},{"tenant_id":"bbbbbbbb-0000-4000-8000-000000000002","rps":5,"budget":null}]`,
		s.puts[0], "budget null is explicit, never absent")
	assert.Equal(t, []string{"apply-1"}, s.idem)

	active, err := r.Status(ctx, domain.TargetIngressAPI, "451")
	require.NoError(t, err)
	assert.True(t, active)
	s.active = false
	active, err = r.Status(ctx, domain.TargetIngressAPI, "451")
	require.NoError(t, err)
	assert.False(t, active)

	rev, err = r.Remove(ctx, domain.TargetIngressAPI, tenant)
	require.NoError(t, err)
	assert.Equal(t, "451", rev)
	assert.Equal(t, []string{"/v1/ingress/tenants/" + tenant}, s.deletes)
}

func TestGatewayApplyStringRevision(t *testing.T) {
	s := &stubAPI{revision: `"r-9"`, active: true}
	r := newRenderer(t, s)
	rev, err := r.Apply(context.Background(), domain.TargetGatewayModelTier, "k", []domain.DesiredValueFor{
		{TenantID: tenant, Value: domain.DesiredValue{Target: domain.TargetGatewayModelTier, Tier: "premium"}}})
	require.NoError(t, err)
	assert.Equal(t, "r-9", rev)
	assert.Equal(t, `/v1/gateway/tenants [{"tenant_id":"`+tenant+`","tier":"premium"}]`, s.puts[0])
}

// UM-OQ-11: the allow-list has no API yet; nothing is sent.
func TestNotConfigured(t *testing.T) {
	r, err := New(Config{})
	require.NoError(t, err)
	assert.False(t, r.Configured(domain.TargetGatewayModelTier))
	ctx := context.Background()
	_, err = r.Apply(ctx, domain.TargetGatewayModelTier, "k", nil)
	assert.ErrorIs(t, err, port.ErrTargetNotConfigured)
	_, err = r.Remove(ctx, domain.TargetIngressAPI, tenant)
	assert.ErrorIs(t, err, ErrNotConfigured)
	_, err = r.Status(ctx, domain.TargetIngressAPI, "1")
	assert.ErrorIs(t, err, ErrNotConfigured)
	_, err = New(Config{IngressBaseURL: "ftp://x"})
	assert.Error(t, err)
	_, err = New(Config{GatewayBaseURL: "http://"})
	assert.Error(t, err)
}

func TestErrors(t *testing.T) {
	ctx := context.Background()
	entry := []domain.DesiredValueFor{{TenantID: tenant, Value: domain.DesiredValue{Target: domain.TargetIngressAPI, RPS: 1}}}

	s := &stubAPI{status: http.StatusBadRequest, body: `{"error":"bad"}`}
	r := newRenderer(t, s)
	_, err := r.Apply(ctx, domain.TargetIngressAPI, "k", entry)
	assert.ErrorContains(t, err, "answered 400")
	_, err = r.Status(ctx, domain.TargetIngressAPI, "1")
	assert.ErrorContains(t, err, "answered 400")

	for _, rev := range []string{`1.5`, `""`, `null`, `{}`} {
		s := &stubAPI{revision: rev}
		_, err := newRenderer(t, s).Apply(ctx, domain.TargetIngressAPI, "k", entry)
		assert.Error(t, err, rev)
	}
	s = &stubAPI{status: http.StatusAccepted, body: `not json`}
	_, err = newRenderer(t, s).Apply(ctx, domain.TargetIngressAPI, "k", entry)
	assert.Error(t, err)

	// A status without active_everywhere, or for another revision, is not an ack.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/1") {
			_, _ = io.WriteString(w, `{"revision":1}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/2") {
			_, _ = io.WriteString(w, `{"revision":3,"active_everywhere":true}`)
			return
		}
		_, _ = io.WriteString(w, `{`)
	}))
	t.Cleanup(srv.Close)
	r2, err := New(Config{IngressBaseURL: srv.URL})
	require.NoError(t, err)
	for _, rev := range []string{"1", "2", "4"} {
		_, err = r2.Status(ctx, domain.TargetIngressAPI, rev)
		assert.Error(t, err, rev)
	}

	// Redirects are never followed; transport errors surface.
	redir := httptest.NewServer(http.RedirectHandler("http://example.invalid/", http.StatusFound))
	t.Cleanup(redir.Close)
	r3, err := New(Config{IngressBaseURL: redir.URL})
	require.NoError(t, err)
	_, err = r3.Remove(ctx, domain.TargetIngressAPI, tenant)
	assert.ErrorContains(t, err, "answered 302")
	r4, err := New(Config{IngressBaseURL: "http://127.0.0.1:1"})
	require.NoError(t, err)
	_, err = r4.Remove(ctx, domain.TargetIngressAPI, tenant)
	assert.Error(t, err)
}
