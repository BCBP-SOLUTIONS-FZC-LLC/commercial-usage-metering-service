// Package entitlementsclient calls Entitlements: ENT-I1 (effective limits) and
// ENT-I3 (add-on drawdown) (LLD §18.1).
//
// Identity is the pod's mTLS principal (UM-OQ-3); x-service-token is sent
// only when configured, which is dev (no mesh, D-4). Errors are classified by
// errorCode, never by the problem type or detail (§18.1.1): only
// 404 NOT_FOUND on ENT-I1 is an unknown tenant; 404 ROUTE_NOT_FOUND, 405 and
// other 4xx are this service's defects.
package entitlementsclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// Defaults (LLD §12).
const (
	DefaultBaseURL = "http://commercial-entitlements.commercial.svc:8080"
	DefaultTimeout = 2 * time.Second
	// DefaultDrawdownTimeout bounds ENT-I3. Entitlements (f909150) now answers
	// without waiting on its IAM recompute, so 12 s is more generous than the
	// call needs; it is kept as headroom for a slow database (B-41, B-78).
	DefaultDrawdownTimeout = 12 * time.Second

	limitKeyTokens = "llm_token_quota_monthly"
	limitKeyBudget = "api_request_budget_monthly"
	limitKeyRPS    = "api_rate_limit_rps"

	// maxBody bounds what is read from a response (an ENT-I1 body is ~1 KiB).
	maxBody = 1 << 20
)

// Routes and outcomes for the requests metric (§11.2).
const (
	RouteENTI1 = "ent_i1"
	RouteENTI3 = "ent_i3"

	OutcomeOK          = "ok"
	OutcomeNotFound    = "not_found"
	OutcomeClientError = "client_error"
	OutcomeUnavailable = "unavailable"
	OutcomeTimeout     = "timeout"
	OutcomeInvalid     = "invalid"
)

// Observer records one call (commercial_usage_metering_entitlements_requests_total).
type Observer func(route, outcome string)

// Config configures the client.
type Config struct {
	BaseURL string        // ENTITLEMENTS_BASE_URL
	Timeout time.Duration // ENTITLEMENTS_TIMEOUT (ENT-I1)
	// DrawdownTimeout is ENTITLEMENTS_DRAWDOWN_TIMEOUT (ENT-I3).
	DrawdownTimeout time.Duration
	ServiceToken    string   // ENTITLEMENTS_SERVICE_TOKEN: dev only (D-4)
	Observe         Observer // optional
	Transport       http.RoundTripper
}

// Client implements port.EntitlementsClient.
type Client struct {
	base      *url.URL
	token     string
	http      *http.Client
	observe   Observer
	timeout   time.Duration
	ddTimeout time.Duration
}

var _ port.EntitlementsClient = (*Client)(nil)

// New builds a client.
func New(cfg Config) (*Client, error) {
	raw := cfg.BaseURL
	if raw == "" {
		raw = DefaultBaseURL
	}
	base, err := url.Parse(strings.TrimRight(raw, "/"))
	if err != nil || base.Scheme == "" || base.Host == "" {
		return nil, fmt.Errorf("entitlementsclient: invalid base URL %q", raw)
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ddTimeout := cfg.DrawdownTimeout
	if ddTimeout <= 0 {
		ddTimeout = DefaultDrawdownTimeout
	}
	rt := cfg.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}
	observe := cfg.Observe
	if observe == nil {
		observe = func(string, string) {}
	}
	return &Client{
		base:      base,
		token:     cfg.ServiceToken,
		timeout:   timeout,
		ddTimeout: ddTimeout,
		http: &http.Client{
			// Per call, by route (do): ENT-I1 short, ENT-I3 longer.
			Transport: traceTransport{rt},
			// Never follow a redirect: a 3xx would turn the ENT-I3 POST into a
			// GET and carry x-service-token to another host. A 3xx is answered
			// as unavailable and retried.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		observe: observe,
	}, nil
}

// limitValue is one ENT-I1 limit. Value is raw so that a missing key (a
// contract breach) is told apart from null (unlimited): reading {} as
// unlimited would render no limit at all (USG-INV-6).
type limitValue struct {
	Value        json.RawMessage `json:"value"`
	AddonBalance int64           `json:"addon_balance"`
}

// value returns the limit: nil for JSON null (unlimited), an error when the
// key is missing or not an integer.
func (v *limitValue) value(key string) (*int64, error) {
	if v == nil || len(v.Value) == 0 {
		return nil, fmt.Errorf("%w: %s.value missing", domain.ErrInvalidEntitlements, key)
	}
	if string(v.Value) == "null" {
		return nil, nil
	}
	var n int64
	if err := json.Unmarshal(v.Value, &n); err != nil {
		return nil, fmt.Errorf("%w: %s.value not an integer", domain.ErrInvalidEntitlements, key)
	}
	return &n, nil
}

// effectiveSet is the part of the ENT-I1 body this service reads; unknown
// fields are ignored (§18.1.1).
type effectiveSet struct {
	TenantID     string                 `json:"tenant_id"`
	Version      *int64                 `json:"version"`
	PlanCode     string                 `json:"plan_code"`
	State        string                 `json:"state"`
	ModelTier    string                 `json:"model_tier"`
	TrialProfile *string                `json:"trial_profile"`
	Limits       map[string]*limitValue `json:"limits"`
}

// validTenant refuses a tenant id that is not a UUID before any call: a bad
// path could come back as 404 and look like an unknown tenant.
func (c *Client) validTenant(route, tenantID string) error {
	if _, err := uuid.Parse(tenantID); err != nil {
		c.observe(route, OutcomeClientError)
		return fmt.Errorf("%w: tenant id %q is not a UUID", domain.ErrEntitlementsRejected, tenantID)
	}
	return nil
}

// EffectiveLimits reads ENT-I1.
func (c *Client) EffectiveLimits(ctx context.Context, tenantID string) (domain.EffectiveLimits, error) {
	if err := c.validTenant(RouteENTI1, tenantID); err != nil {
		return domain.EffectiveLimits{}, err
	}
	var body effectiveSet
	err := c.do(ctx, RouteENTI1, http.MethodGet, "/api/v1/internal/tenants/"+url.PathEscape(tenantID)+"/entitlements",
		tenantID, "", nil, http.StatusOK, &body)
	if err != nil {
		return domain.EffectiveLimits{}, err
	}
	limits, err := toLimits(tenantID, body)
	if err != nil {
		c.observe(RouteENTI1, OutcomeInvalid)
		return domain.EffectiveLimits{}, err
	}
	c.observe(RouteENTI1, OutcomeOK)
	return limits, nil
}

func toLimits(tenantID string, b effectiveSet) (domain.EffectiveLimits, error) {
	if b.Version == nil {
		return domain.EffectiveLimits{}, fmt.Errorf("%w: no version", domain.ErrInvalidEntitlements)
	}
	if b.TenantID != "" && !strings.EqualFold(b.TenantID, tenantID) {
		return domain.EffectiveLimits{}, fmt.Errorf("%w: tenant %s answered for %s", domain.ErrInvalidEntitlements, b.TenantID, tenantID)
	}
	state, err := domain.ParseEntitlementState(b.State)
	if err != nil {
		return domain.EffectiveLimits{}, err
	}
	tokens := b.Limits[limitKeyTokens]
	tokenQuota, err := tokens.value(limitKeyTokens)
	if err != nil {
		return domain.EffectiveLimits{}, err
	}
	budget, err := b.Limits[limitKeyBudget].value(limitKeyBudget)
	if err != nil {
		return domain.EffectiveLimits{}, err
	}
	rps, err := b.Limits[limitKeyRPS].value(limitKeyRPS)
	if err != nil {
		return domain.EffectiveLimits{}, err
	}
	if rps == nil {
		// CD-2: the rate is never unlimited; a null is never rendered.
		return domain.EffectiveLimits{}, fmt.Errorf("%w: %s null (CD-2)", domain.ErrInvalidEntitlements, limitKeyRPS)
	}
	out := domain.EffectiveLimits{
		TenantID:     tenantID,
		Version:      *b.Version,
		State:        state,
		PlanCode:     b.PlanCode,
		TrialProfile: b.TrialProfile,
		ModelTier:    b.ModelTier,
		TokenQuota:   tokenQuota,
		AddonBalance: tokens.AddonBalance,
		APIBudget:    budget,
		APIRateRPS:   *rps,
	}
	return out, out.Validate()
}

type drawdownBody struct {
	LimitKey       string `json:"limit_key"`
	TokensConsumed int64  `json:"tokens_consumed"`
	PeriodStart    string `json:"period_start"`
	RequestID      string `json:"request_id"`
}

type drawdownResponse struct {
	ID             string    `json:"id"`
	TokensConsumed *int64    `json:"tokens_consumed"`
	RequestID      string    `json:"request_id"`
	RecordedAt     time.Time `json:"recorded_at"`
}

// RecordDrawdown calls ENT-I3 (§18.1.2). The request id is both the body's
// request_id and the Idempotency-Key header.
func (c *Client) RecordDrawdown(ctx context.Context, d domain.Drawdown) (domain.DrawdownResult, error) {
	if err := c.validTenant(RouteENTI3, d.TenantID); err != nil {
		return domain.DrawdownResult{}, err
	}
	if d.Tokens <= 0 {
		// N = 0 makes no call (§8.6 step 3); Entitlements would answer 400.
		return domain.DrawdownResult{}, fmt.Errorf("%w: tokens must be > 0", domain.ErrEntitlementsRejected)
	}
	if d.RequestID == "" {
		return domain.DrawdownResult{}, fmt.Errorf("%w: request_id required (USG-INV-8)", domain.ErrEntitlementsRejected)
	}
	reqBody := drawdownBody{
		LimitKey:       limitKeyTokens,
		TokensConsumed: d.Tokens,
		PeriodStart:    domain.DBTime(d.PeriodStart).Format(time.RFC3339Nano),
		RequestID:      d.RequestID,
	}
	var resp drawdownResponse
	err := c.do(ctx, RouteENTI3, http.MethodPost, "/api/v1/internal/tenants/"+url.PathEscape(d.TenantID)+"/entitlements/drawdown",
		d.TenantID, d.RequestID, reqBody, http.StatusCreated, &resp)
	if err != nil {
		return domain.DrawdownResult{}, err
	}
	// A 201 is trusted only if it names this request and says what was
	// covered: recording 0 covered from a partial body would lower Sc for
	// good. An untrustworthy 201 is retried with the same id (USG-INV-8).
	if resp.ID == "" || resp.TokensConsumed == nil || *resp.TokensConsumed < 0 || *resp.TokensConsumed > d.Tokens ||
		!strings.EqualFold(resp.RequestID, d.RequestID) {
		c.observe(RouteENTI3, OutcomeInvalid)
		return domain.DrawdownResult{}, fmt.Errorf("%w: drawdown response does not confirm request %s", domain.ErrEntitlementsUnavailable, d.RequestID)
	}
	c.observe(RouteENTI3, OutcomeOK)
	return domain.DrawdownResult{DrawdownID: resp.ID, TokensCovered: *resp.TokensConsumed, RecordedAt: resp.RecordedAt}, nil
}

// problem is the RFC 9457 error body; only errorCode is used.
type problem struct {
	ErrorCode string `json:"errorCode"`
}

// do performs one call and decodes a wantStatus response into out. Any other
// response is classified and observed; it returns a wrapped domain sentinel.
func (c *Client) do(ctx context.Context, route, method, path, tenantID, idemKey string, in any, wantStatus int, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("entitlementsclient: encode: %w", err)
		}
		body = bytes.NewReader(b)
	}
	limit := c.timeout
	if route == RouteENTI3 {
		limit = c.ddTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	req, err := http.NewRequestWithContext(context.WithValue(ctx, spanRouteKey{}, method+" "+route), method, c.base.String()+path, body)
	if err != nil {
		return fmt.Errorf("entitlementsclient: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("x-tenant-id", tenantID)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idemKey != "" {
		req.Header.Set("Idempotency-Key", idemKey)
	}
	if c.token != "" {
		req.Header.Set("x-service-token", c.token)
	}
	if id, ok := CorrelationID(ctx); ok {
		req.Header.Set("x-correlation-id", id)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		outcome := OutcomeUnavailable
		if isTimeout(err) {
			outcome = OutcomeTimeout
		}
		c.observe(route, outcome)
		return fmt.Errorf("%w: %s %s: %v", domain.ErrEntitlementsUnavailable, method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		c.observe(route, OutcomeUnavailable)
		return fmt.Errorf("%w: read body: %v", domain.ErrEntitlementsUnavailable, err)
	}

	if resp.StatusCode == wantStatus {
		if err := json.Unmarshal(raw, out); err != nil {
			c.observe(route, OutcomeInvalid)
			return fmt.Errorf("%w: decode %s: %v", invalidFor(route), route, err)
		}
		return nil
	}

	var p problem
	_ = json.Unmarshal(raw, &p)
	outcome, sentinel := classify(route, resp.StatusCode, p.ErrorCode)
	c.observe(route, outcome)
	return fmt.Errorf("%w: %s %s answered %d %s", sentinel, method, path, resp.StatusCode, p.ErrorCode)
}

// invalidFor: an undecodable ENT-I1 is a contract breach; an undecodable
// ENT-I3 201 leaves the outcome unknown, so the settlement is retried with
// the same request id, which is safe (USG-INV-8).
func invalidFor(route string) error {
	if route == RouteENTI3 {
		return domain.ErrEntitlementsUnavailable
	}
	return domain.ErrInvalidEntitlements
}

// enti3Rejected are the only ENT-I3 statuses that fail a settlement
// (§18.1.2, §4.2.6).
var enti3Rejected = map[int]bool{400: true, 401: true, 403: true, 404: true, 405: true}

// classify maps a non-success response.
//   - ENT-I1 (§8.4 step 2): 404 NOT_FOUND is an unknown tenant; 5xx and
//     timeouts are retried; every other 4xx (incl. 404 ROUTE_NOT_FOUND, 405,
//     409, 429) is a client defect.
//   - ENT-I3 (§18.1.2): 409 (and 408, 429), 5xx and timeouts are retried with
//     the same request id; 400/401/403/404/405 fail the settlement; any other
//     4xx is alerted as client_error but retried, never failed.
//   - Any 1xx/2xx/3xx other than the expected status is retried.
func classify(route string, status int, errorCode string) (outcome string, sentinel error) {
	switch {
	case route == RouteENTI1 && status == http.StatusNotFound && errorCode == "NOT_FOUND":
		return OutcomeNotFound, domain.ErrTenantUnknown
	case status >= 500:
		return OutcomeUnavailable, domain.ErrEntitlementsUnavailable
	case route == RouteENTI3 && (status == http.StatusConflict || status == http.StatusTooManyRequests || status == http.StatusRequestTimeout):
		// §18.1.2: a concurrent pack change; retry with the same request id.
		return OutcomeUnavailable, domain.ErrEntitlementsUnavailable
	case route == RouteENTI3 && status >= 400 && !enti3Rejected[status]:
		// Outside the contract: alert as a client error, but keep the
		// settlement pending and retry with the same id rather than fail it.
		return OutcomeClientError, domain.ErrEntitlementsUnavailable
	case status >= 400:
		return OutcomeClientError, domain.ErrEntitlementsRejected
	}
	// An unexpected 1xx/2xx/3xx is not what the contract says; retry later.
	return OutcomeUnavailable, domain.ErrEntitlementsUnavailable
}

func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var t interface{ Timeout() bool }
	return errors.As(err, &t) && t.Timeout()
}

type correlationKey struct{}

// WithCorrelationID makes calls made with ctx carry x-correlation-id.
func WithCorrelationID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, correlationKey{}, id)
}

// CorrelationID returns the id set by WithCorrelationID.
func CorrelationID(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(correlationKey{}).(string)
	return id, ok && id != ""
}

// spanRouteKey carries the span name: the route, never the path, which holds
// the tenant id (no high-cardinality span names).
type spanRouteKey struct{}

// traceTransport wraps each call in an OTel client span and propagates the
// W3C trace context (traceparent), as Entitlements' own clients do.
type traceTransport struct{ http.RoundTripper }

func (t traceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	name, _ := req.Context().Value(spanRouteKey{}).(string)
	if name == "" {
		name = req.Method + " entitlements"
	}
	ctx, span := gincommon.NewTracer("entitlementsclient").Start(req.Context(), name)
	defer span.End()
	gincommon.InjectTraceContext(ctx, req.Header)
	resp, err := t.RoundTripper.RoundTrip(req.WithContext(ctx))
	if err != nil {
		gincommon.RecordSpanError(ctx, err, "Entitlements request failed")
	}
	return resp, err
}
