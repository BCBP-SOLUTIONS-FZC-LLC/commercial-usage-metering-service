// Package ratelimitconfig is the LimitRenderer (LLD §18.2): it writes tenant
// entries to the enforcement points' configuration APIs and polls a
// revision until every replica runs it.
//
//   - ingress_api → domain "ingress" (Platform edge; contract agreed,
//     UM-OQ-11, 30 Nov 2026): {tenant_id, rps, budget|null}.
//   - gateway_model_tier → domain "gateway" (the AI team's model allow-list;
//     contract still open, UM-OQ-11): {tenant_id, tier}. Until it is agreed
//     the domain has no base URL and every call returns ErrNotConfigured.
//
// The token ceiling is not here: it is Entitlements' (ENT-D13).
package ratelimitconfig

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// ErrNotConfigured is returned for a target whose configuration API has no
// base URL (the Gateway allow-list, until UM-OQ-11 is agreed).
var ErrNotConfigured = port.ErrTargetNotConfigured

// Config sets each domain's base URL; an empty one leaves the domain
// unconfigured.
type Config struct {
	IngressBaseURL string        // RATELIMIT_CONFIG_BASE_URL
	GatewayBaseURL string        // GATEWAY_CONFIG_BASE_URL
	Timeout        time.Duration // per request; default 5 s
	HTTPClient     *http.Client  // optional; redirects are never followed
}

// Renderer implements port.LimitRenderer.
type Renderer struct {
	http *http.Client
	base map[domain.RenderTarget]string
}

var _ port.LimitRenderer = (*Renderer)(nil)

// New returns a renderer.
func New(cfg Config) (*Renderer, error) {
	r := &Renderer{base: map[domain.RenderTarget]string{}}
	for target, raw := range map[domain.RenderTarget]string{
		domain.TargetIngressAPI:       cfg.IngressBaseURL,
		domain.TargetGatewayModelTier: cfg.GatewayBaseURL,
	} {
		raw = strings.TrimRight(strings.TrimSpace(raw), "/")
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("ratelimitconfig: %s base URL %q is not an http(s) URL", target, raw)
		}
		r.base[target] = raw + "/v1/" + domainOf(target)
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	c := cfg.HTTPClient
	if c == nil {
		c = &http.Client{}
	}
	cc := *c
	cc.Timeout = timeout
	cc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	r.http = &cc
	return r, nil
}

func domainOf(t domain.RenderTarget) string {
	if t == domain.TargetIngressAPI {
		return "ingress"
	}
	return "gateway"
}

// Configured reports whether target has a configuration API.
func (r *Renderer) Configured(t domain.RenderTarget) bool { return r.base[t] != "" }

type ingressEntry struct {
	TenantID string `json:"tenant_id"`
	RPS      int64  `json:"rps"`
	Budget   *int64 `json:"budget"` // null = no API budget, explicit (§18.2)
}

type gatewayEntry struct {
	TenantID string `json:"tenant_id"`
	Tier     string `json:"tier"`
}

// Apply upserts the entries (PUT /v1/{domain}/tenants) and returns the
// revision. The idempotency key makes a retried apply a no-op.
func (r *Renderer) Apply(ctx context.Context, target domain.RenderTarget, idempotencyKey string, entries []domain.DesiredValueFor) (string, error) {
	base, ok := r.base[target]
	if !ok {
		return "", ErrNotConfigured
	}
	var body any
	switch target {
	case domain.TargetIngressAPI:
		list := make([]ingressEntry, len(entries))
		for i, e := range entries {
			list[i] = ingressEntry{TenantID: e.TenantID, RPS: e.Value.RPS, Budget: e.Value.Budget}
		}
		body = list
	case domain.TargetGatewayModelTier:
		list := make([]gatewayEntry, len(entries))
		for i, e := range entries {
			list[i] = gatewayEntry{TenantID: e.TenantID, Tier: e.Value.Tier}
		}
		body = list
	case domain.TargetGatewayTokens:
		return "", ErrNotConfigured // never rendered (USG-INV-12); no base URL either
	}
	b, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	return r.revisionCall(ctx, http.MethodPut, base+"/tenants", b, idempotencyKey)
}

// Remove deletes one tenant's entry (DELETE /v1/{domain}/tenants/{id}).
func (r *Renderer) Remove(ctx context.Context, target domain.RenderTarget, tenantID string) (string, error) {
	base, ok := r.base[target]
	if !ok {
		return "", ErrNotConfigured
	}
	return r.revisionCall(ctx, http.MethodDelete, base+"/tenants/"+url.PathEscape(tenantID), nil, "")
}

// Status reports active_everywhere for a revision (GET
// /v1/{domain}/revisions/{revision}): true only when every replica runs it
// (A-1).
func (r *Renderer) Status(ctx context.Context, target domain.RenderTarget, revision string) (bool, error) {
	base, ok := r.base[target]
	if !ok {
		return false, ErrNotConfigured
	}
	resp, err := r.do(ctx, http.MethodGet, base+"/revisions/"+url.PathEscape(revision), nil, "")
	if err != nil {
		return false, err
	}
	defer drain(resp)
	if resp.StatusCode != http.StatusOK {
		return false, statusErr(resp)
	}
	var out struct {
		Revision         json.RawMessage `json:"revision"`
		ActiveEverywhere *bool           `json:"active_everywhere"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return false, fmt.Errorf("ratelimitconfig: revision status: %w", err)
	}
	if out.ActiveEverywhere == nil {
		return false, errors.New("ratelimitconfig: revision status without active_everywhere")
	}
	if rev, err := revisionText(out.Revision); err != nil || rev != revision {
		return false, fmt.Errorf("ratelimitconfig: status for revision %q answered for %q", revision, rev)
	}
	return *out.ActiveEverywhere, nil
}

func (r *Renderer) revisionCall(ctx context.Context, method, u string, body []byte, idem string) (string, error) {
	resp, err := r.do(ctx, method, u, body, idem)
	if err != nil {
		return "", err
	}
	defer drain(resp)
	if resp.StatusCode != http.StatusAccepted {
		return "", statusErr(resp)
	}
	var out struct {
		Revision json.RawMessage `json:"revision"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", fmt.Errorf("ratelimitconfig: %s response: %w", method, err)
	}
	rev, err := revisionText(out.Revision)
	if err != nil {
		return "", err
	}
	return rev, nil
}

// revisionText accepts an integer revision (Platform edge: e.g. 451) or a
// string one (the allow-list may use another form); it is stored as text.
func revisionText(raw json.RawMessage) (string, error) {
	var n json.Number
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return "", errors.New("ratelimitconfig: response without revision")
	}
	switch t := v.(type) {
	case json.Number:
		n = t
		if _, err := strconv.ParseInt(n.String(), 10, 64); err != nil {
			return "", fmt.Errorf("ratelimitconfig: revision %s is not an integer", n)
		}
		return n.String(), nil
	case string:
		if strings.TrimSpace(t) == "" {
			return "", errors.New("ratelimitconfig: empty revision")
		}
		return t, nil
	}
	return "", errors.New("ratelimitconfig: response without revision")
}

func (r *Renderer) do(ctx context.Context, method, u string, body []byte, idem string) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idem != "" {
		req.Header.Set("Idempotency-Key", idem)
	}
	resp, err := r.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ratelimitconfig: %s: %w", method, err)
	}
	return resp, nil
}

func statusErr(resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return fmt.Errorf("ratelimitconfig: %s %s answered %d: %s", resp.Request.Method, resp.Request.URL.Path, resp.StatusCode,
		strings.TrimSpace(string(b)))
}

func drain(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	_ = resp.Body.Close()
}
