package http

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/problem"
	"github.com/gin-gonic/gin"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
)

// Identity headers injected by the gateway and AuthZ Enrichment (LLD §10.1,
// §10.4).
const (
	headerUserID      = "x-user-id"
	headerTenantID    = "x-tenant-id"
	headerTenantRoles = "x-tenant-roles"

	roleTenantOwner      = "tenant_owner"
	roleTenantAdmin      = "tenant_admin"
	rolePlatformOperator = "platform_operator"

	nilTenant = "00000000-0000-0000-0000-000000000000"
)

var (
	probInsufficientRole = problem.MustType("usage", "insufficient-role", "Insufficient role", http.StatusForbidden, "INSUFFICIENT_ROLE")
	probTenantMismatch   = problem.MustType("usage", "tenant-mismatch", "Tenant mismatch", http.StatusForbidden, "TENANT_MISMATCH")
	probReasonRequired   = problem.MustType("usage", "reason-required", "Reason required", http.StatusBadRequest, "REASON_REQUIRED")
	probBelowZero        = problem.MustType("usage", "correction-below-zero", "Correction below zero", http.StatusBadRequest, "CORRECTION_BELOW_ZERO")
	probInvalidMonth     = problem.MustType("usage", "invalid-month", "Invalid month", http.StatusBadRequest, "INVALID_MONTH")
	probPeriodNotFound   = problem.MustType("usage", "period-not-found", "Period not found", http.StatusNotFound, "PERIOD_NOT_FOUND")
)

// UsageViewer is UM-T1 / UM-I1 (service.QueryService on the app pool).
type UsageViewer interface {
	View(ctx context.Context, tenantID string) (domain.UsageView, error)
}

// MonthViewer is UM-O1 (service.QueryService on the app pool).
type MonthViewer interface {
	MonthView(ctx context.Context, tenantID string, month time.Time) (port.MonthView, error)
}

// DriftLister is UM-O7 (service.QueryService on the sysPool, wired in cmd).
type DriftLister interface {
	SyncDrift(ctx context.Context, limit int) ([]port.DriftRow, error)
}

// Operator is UM-O4 and UM-O5 (service.OperatorService on the app pool).
type Operator interface {
	Correct(ctx context.Context, tenantID string, in service.CorrectionInput) (service.CorrectionResult, error)
	LimitSync(ctx context.Context, tenantID, reason string) (int64, error)
}

// UsageConfig wires UM-T1 and UM-I1.
type UsageConfig struct {
	Views UsageViewer
	// InternalPrincipals is INTERNAL_READ_PRINCIPALS: the mTLS principals
	// admitted to UM-I1 (§5.2).
	InternalPrincipals []string
}

// OperatorConfig wires UM-O1, UM-O4, UM-O5 and UM-O7.
type OperatorConfig struct {
	Months      MonthViewer
	Drift       DriftLister
	Ops         Operator
	Idempotency Idempotent
	Now         func() time.Time
	// Recon enables UM-O2 and UM-O3, Reports UM-O6 (both on the sysPool).
	Recon   Reconciler
	Reports TrialReporter
}

func registerUsageRoutes(engine *gin.Engine, u *UsageConfig, o *OperatorConfig) {
	if u != nil {
		engine.GET("/api/v1/tenants/:id/usage", tenantUsageHandler(*u))
		engine.GET("/api/v1/internal/tenants/:id/usage", internalUsageHandler(*u))
	}
	if o != nil {
		if o.Now == nil {
			o.Now = time.Now
		}
		op := engine.Group("/api/v1/operator", noStore)
		op.GET("/tenants/:id/usage", operatorTenant, monthViewHandler(*o))
		op.POST("/tenants/:id/usage/corrections", operatorTenant, correctionHandler(*o))
		op.POST("/tenants/:id/usage/limit-sync", operatorTenant, limitSyncHandler(*o))
		op.GET("/usage/sync-drift", operatorPlatform, syncDriftHandler(*o))
		if o.Recon != nil {
			op.POST("/usage/reconciliation-runs", operatorPlatform, reconStartHandler(*o))
			op.GET("/usage/reconciliation-runs/:run_id", operatorPlatform, reconRunHandler(*o))
		}
		if o.Reports != nil {
			op.GET("/usage/reports/trial-usage", operatorPlatform, trialReportHandler(*o))
		}
	}
}

func noStore(c *gin.Context) { c.Header("Cache-Control", "no-store") }

// hasRole reports whether the comma-joined roles header holds one of want
// (membership, not equality: AE-50).
func hasRole(header string, want ...string) bool {
	for _, r := range strings.Split(header, ",") {
		if slices.Contains(want, strings.TrimSpace(r)) {
			return true
		}
	}
	return false
}

// pathTenant validates :id and checks x-tenant-id equals it.
func pathTenant(c *gin.Context) (string, bool) {
	tenant, err := domain.ValidTenantID(c.Param("id"))
	if err != nil {
		abort(c, probValidation, "path parameter :id must be a UUID")
		return "", false
	}
	if !strings.EqualFold(strings.TrimSpace(c.GetHeader(headerTenantID)), tenant) {
		abort(c, probTenantMismatch, "x-tenant-id does not match the path tenant")
		return "", false
	}
	return tenant, true
}

// operatorCheck re-checks platform_operator before any database access and
// reads the operator from x-user-id (§10.4).
func operatorCheck(c *gin.Context) bool {
	if !hasRole(c.GetHeader(headerTenantRoles), rolePlatformOperator) {
		abort(c, probInsufficientRole, "platform_operator required")
		return false
	}
	user, err := domain.ValidTenantID(c.GetHeader(headerUserID))
	if err != nil {
		abort(c, probValidation, "x-user-id must be a UUID")
		return false
	}
	c.Set(headerUserID, user)
	return true
}

// operatorTenant guards UM-O1, UM-O4 and UM-O5: x-tenant-id is :id.
func operatorTenant(c *gin.Context) {
	if !operatorCheck(c) {
		return
	}
	tenant, ok := pathTenant(c)
	if !ok {
		return
	}
	c.Set(headerTenantID, tenant)
}

// operatorPlatform guards non-tenant operator routes: x-tenant-id is the nil
// UUID, which is never bound as a tenant (§4.3).
func operatorPlatform(c *gin.Context) {
	if !operatorCheck(c) {
		return
	}
	if strings.TrimSpace(c.GetHeader(headerTenantID)) != nilTenant {
		abort(c, probTenantMismatch, "x-tenant-id must be the nil UUID on a non-tenant route")
	}
}

func writeView(c *gin.Context, views UsageViewer, tenant string) {
	v, err := views.View(port.WithTenant(c.Request.Context(), tenant), tenant)
	switch {
	case errors.Is(err, domain.ErrTenantNotMetered):
		abort(c, probNotMetered, "tenant has no usage period yet")
	case err != nil:
		serverError(c, err)
	default:
		c.JSON(http.StatusOK, v)
	}
}

// tenantUsageHandler is UM-T1.
//
//	@Summary	Current period usage, limits and activation (UM-T1)
//	@Tags		tenant
//	@Produce	json
//	@Param		id				path		string	true	"Tenant id"
//	@Param		x-tenant-id		header		string	true	"Equals :id"
//	@Param		x-tenant-roles	header		string	true	"Comma-joined; tenant_owner or tenant_admin"
//	@Success	200				{object}	domain.UsageView
//	@Router		/api/v1/tenants/{id}/usage [get]
func tenantUsageHandler(cfg UsageConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if !hasRole(c.GetHeader(headerTenantRoles), roleTenantOwner, roleTenantAdmin) {
			abort(c, probInsufficientRole, "tenant_owner or tenant_admin required")
			return
		}
		tenant, ok := pathTenant(c)
		if !ok {
			return
		}
		writeView(c, cfg.Views, tenant)
	}
}

// internalUsageHandler is UM-I1: UM-T1's body for admitted mesh principals.
//
//	@Summary	Current period usage for Entitlements and Billing (UM-I1)
//	@Tags		internal
//	@Produce	json
//	@Param		id	path		string	true	"Tenant id"
//	@Success	200	{object}	domain.UsageView
//	@Router		/api/v1/internal/tenants/{id}/usage [get]
func internalUsageHandler(cfg UsageConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		p := principalFromXFCC(c.GetHeader(headerXFCC))
		if p == "" || !slices.Contains(cfg.InternalPrincipals, p) {
			abort(c, probNotAdmitted, "caller not in INTERNAL_READ_PRINCIPALS")
			return
		}
		tenant, err := domain.ValidTenantID(c.Param("id"))
		if err != nil {
			abort(c, probValidation, "path parameter :id must be a UUID")
			return
		}
		writeView(c, cfg.Views, tenant)
	}
}

// monthBody is UM-O1's response.
type monthBody struct {
	TenantID    string               `json:"tenant_id"`
	Month       string               `json:"month"`
	Periods     []monthPeriodBody    `json:"periods"`
	Settlements []port.SettlementRow `json:"settlements"`
	Corrections []correctionBody     `json:"corrections"`
	Sync        []port.DriftRow      `json:"sync"`
}

type monthPeriodBody struct {
	Start    time.Time     `json:"start"`
	End      time.Time     `json:"end"`
	Kind     string        `json:"kind"`
	Status   string        `json:"status"`
	Counters []counterBody `json:"counters"`
	Totals   []totalsBody  `json:"totals"`
}

type counterBody struct {
	Resource       string `json:"resource"`
	Used           int64  `json:"used"`
	State          string `json:"state"`
	EvaluatedLimit *int64 `json:"evaluated_limit"`
	RestorePending bool   `json:"restore_pending"`
}

type totalsBody struct {
	port.TotalsRow
	Limits json.RawMessage `json:"limits" swaggertype:"object"`
}

type correctionBody struct {
	CorrectionID    string    `json:"correction_id"`
	PeriodStart     time.Time `json:"period_start"`
	Resource        string    `json:"resource"`
	Delta           int64     `json:"delta"`
	Reason          string    `json:"reason"`
	ShortfallRef    *string   `json:"shortfall_ref"`
	FindingID       *string   `json:"reconciliation_finding_id"`
	OperatorID      string    `json:"operator_id"`
	AppliedRevision *int      `json:"applied_revision"`
}

func toMonthBody(tenant string, month time.Time, v port.MonthView) monthBody {
	out := monthBody{TenantID: tenant, Month: month.Format("2006-01"), Settlements: v.Settlements, Sync: v.Sync,
		Periods: []monthPeriodBody{}, Corrections: []correctionBody{}}
	if out.Settlements == nil {
		out.Settlements = []port.SettlementRow{}
	}
	if out.Sync == nil {
		out.Sync = []port.DriftRow{}
	}
	for _, p := range v.Periods {
		mp := monthPeriodBody{Start: p.Period.Start.UTC(), End: p.Period.End.UTC(), Kind: string(p.Period.Kind),
			Status: string(p.Status), Counters: []counterBody{}, Totals: []totalsBody{}}
		for _, r := range p.Counters {
			mp.Counters = append(mp.Counters, counterBody{Resource: string(r.Key.Resource), Used: r.UsedTenant,
				State: string(r.State.State), EvaluatedLimit: r.State.EvaluatedLimit, RestorePending: r.State.RestorePending})
		}
		for _, t := range p.Totals {
			mp.Totals = append(mp.Totals, totalsBody{TotalsRow: t, Limits: json.RawMessage(t.Limits)})
		}
		out.Periods = append(out.Periods, mp)
	}
	for _, c := range v.Corrections {
		out.Corrections = append(out.Corrections, correctionBody{CorrectionID: c.ID, PeriodStart: c.PeriodStart.UTC(),
			Resource: string(c.Resource), Delta: c.Delta, Reason: c.Reason, ShortfallRef: c.ShortfallRef,
			FindingID: c.FindingID, OperatorID: c.OperatorID, AppliedRevision: c.AppliedRevision})
	}
	return out
}

// monthViewHandler is UM-O1.
//
//	@Summary	A tenant's usage for a month: counters, closed totals, settlements, corrections, sync (UM-O1)
//	@Tags		operator
//	@Produce	json
//	@Param		id		path		string	true	"Tenant id"
//	@Param		month	query		string	false	"YYYY-MM; default the current month"
//	@Success	200		{object}	monthBody
//	@Router		/api/v1/operator/tenants/{id}/usage [get]
func monthViewHandler(cfg OperatorConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant := c.GetString(headerTenantID)
		month, err := service.ParseMonth(c.Query("month"), cfg.Now())
		if err != nil {
			abort(c, probInvalidMonth, "month must be YYYY-MM and not in the future")
			return
		}
		v, err := cfg.Months.MonthView(port.WithTenant(c.Request.Context(), tenant), tenant, month)
		switch {
		case errors.Is(err, domain.ErrPeriodNotFound):
			abort(c, probPeriodNotFound, "tenant has no period in that month")
		case err != nil:
			serverError(c, err)
		default:
			c.JSON(http.StatusOK, toMonthBody(tenant, month, v))
		}
	}
}

// correctionRequest is UM-O4's body (§5.4).
type correctionRequest struct {
	Month        string  `json:"month"`
	PeriodStart  *string `json:"period_start"`
	Resource     string  `json:"resource"`
	Delta        *int64  `json:"delta"`
	Reason       string  `json:"reason"`
	ShortfallRef *string `json:"shortfall_ref"`
	FindingID    *string `json:"reconciliation_finding_id"`
}

// idempotent runs fn once per Idempotency-Key and replays its stored
// response for 24 h (§5.1). Only a success is stored.
func idempotent(c *gin.Context, idem Idempotent, route, tenant string, body []byte,
	fn func(ctx context.Context, key string) (int, any, bool)) {
	raw := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if raw == "" || len(raw) > 255 {
		abort(c, probValidation, "Idempotency-Key is required")
		return
	}
	// idempotency_records is global: the tenant is part of the key, so two
	// tenants' keys never collide (§4.2.13). A non-tenant route (UM-O2)
	// binds no tenant and keys on the route alone.
	ctx, key := c.Request.Context(), route+":"+raw
	if tenant != "" {
		ctx, key = port.WithTenant(ctx, tenant), route+":"+tenant+":"+raw
	}
	h := sha256.Sum256(append([]byte(tenant+"\n"), body...))
	status, stored, found, err := idem.Replay(ctx, key, h[:])
	switch {
	case errors.Is(err, service.ErrIdempotencyKeyReused):
		abort(c, probKeyReused, "Idempotency-Key already used for a different request")
		return
	case err != nil:
		serverError(c, err)
		return
	case found:
		c.Data(status, "application/json", stored)
		return
	}
	status, res, ok := fn(ctx, raw)
	if !ok {
		return
	}
	out, _ := json.Marshal(res)
	if err := idem.Save(ctx, key, h[:], status, out); err != nil {
		serverError(c, err)
		return
	}
	c.Data(status, "application/json", out)
}

func readBody(c *gin.Context) ([]byte, bool) {
	b, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<14))
	if err != nil {
		abort(c, probValidation, "body too large or unreadable")
		return nil, false
	}
	return b, true
}

func optionalUUID(s *string) (*string, bool) {
	if s == nil || strings.TrimSpace(*s) == "" {
		return nil, true
	}
	v, err := domain.ValidTenantID(*s)
	if err != nil {
		return nil, false
	}
	return &v, true
}

// correctionHandler is UM-O4.
//
//	@Summary	Record a metering correction (UM-O4)
//	@Tags		operator
//	@Accept		json
//	@Produce	json
//	@Param		id				path		string				true	"Tenant id"
//	@Param		Idempotency-Key	header		string				true	"Replayed for 24 h"
//	@Param		body			body		correctionRequest	true	"Correction"
//	@Success	201				{object}	service.CorrectionResult
//	@Router		/api/v1/operator/tenants/{id}/usage/corrections [post]
func correctionHandler(cfg OperatorConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant := c.GetString(headerTenantID)
		body, ok := readBody(c)
		if !ok {
			return
		}
		var req correctionRequest
		if err := json.Unmarshal(body, &req); err != nil {
			abort(c, probValidation, "body must be a JSON object")
			return
		}
		if strings.TrimSpace(req.Reason) == "" {
			abort(c, probReasonRequired, "reason is required")
			return
		}
		month, err := service.ParseMonth(req.Month, cfg.Now())
		if err != nil || req.Month == "" {
			abort(c, probInvalidMonth, "month must be YYYY-MM and not in the future")
			return
		}
		in := service.CorrectionInput{Month: month, Resource: domain.Resource(req.Resource), Reason: req.Reason,
			OperatorID: c.GetString(headerUserID)}
		if req.Delta == nil || *req.Delta == 0 {
			abort(c, probValidation, "delta must be a non-zero integer")
			return
		}
		in.Delta = *req.Delta
		if req.PeriodStart != nil {
			ps, err := time.Parse(time.RFC3339Nano, *req.PeriodStart)
			if err != nil {
				abort(c, probValidation, "period_start must be RFC 3339")
				return
			}
			ps = ps.UTC()
			in.PeriodStart = &ps
		}
		var okS, okF bool
		in.ShortfallRef, okS = optionalUUID(req.ShortfallRef)
		in.FindingID, okF = optionalUUID(req.FindingID)
		if !okS || !okF {
			abort(c, probValidation, "shortfall_ref and reconciliation_finding_id must be UUIDs or null")
			return
		}
		idempotent(c, cfg.Idempotency, "UM-O4", tenant, body, func(ctx context.Context, key string) (int, any, bool) {
			in.ID = domain.CorrectionID(tenant, key)
			res, err := cfg.Ops.Correct(ctx, tenant, in)
			switch {
			case errors.Is(err, domain.ErrReasonRequired):
				abort(c, probReasonRequired, "reason is required")
			case errors.Is(err, domain.ErrInvalidCorrection):
				abort(c, probValidation, "resource must be llm_tokens or api_requests and delta non-zero")
			case errors.Is(err, domain.ErrPeriodNotFound):
				abort(c, probPeriodNotFound, "tenant has no such period in that month")
			case errors.Is(err, domain.ErrCorrectionBelowZero):
				abort(c, probBelowZero, "the correction would take the period total below zero")
			case errors.Is(err, service.ErrIdempotencyKeyReused):
				abort(c, probKeyReused, "Idempotency-Key already used for a different correction")
			case err != nil:
				serverError(c, err)
			default:
				return http.StatusCreated, res, true
			}
			return 0, nil, false
		})
	}
}

// limitSyncRequest is UM-O5's body.
type limitSyncRequest struct {
	Reason string `json:"reason"`
}

// limitSyncResponse is UM-O5's 202 body.
type limitSyncResponse struct {
	DesiredVersion int64 `json:"desired_version"`
}

// limitSyncHandler is UM-O5. The worker re-reads ENT-I1, re-renders and
// reads the ceiling back; this answers 202 (B-47).
//
//	@Summary	Force an ENT-I1 re-read and re-render for one tenant (UM-O5)
//	@Tags		operator
//	@Accept		json
//	@Produce	json
//	@Param		id				path		string				true	"Tenant id"
//	@Param		Idempotency-Key	header		string				true	"Replayed for 24 h"
//	@Param		body			body		limitSyncRequest	true	"Reason"
//	@Success	202				{object}	limitSyncResponse
//	@Router		/api/v1/operator/tenants/{id}/usage/limit-sync [post]
func limitSyncHandler(cfg OperatorConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		tenant := c.GetString(headerTenantID)
		body, ok := readBody(c)
		if !ok {
			return
		}
		var req limitSyncRequest
		if err := json.Unmarshal(body, &req); err != nil {
			abort(c, probValidation, "body must be {\"reason\": \"…\"}")
			return
		}
		if strings.TrimSpace(req.Reason) == "" {
			abort(c, probReasonRequired, "reason is required")
			return
		}
		idempotent(c, cfg.Idempotency, "UM-O5", tenant, body, func(ctx context.Context, _ string) (int, any, bool) {
			v, err := cfg.Ops.LimitSync(ctx, tenant, req.Reason)
			switch {
			case errors.Is(err, domain.ErrReasonRequired):
				abort(c, probReasonRequired, "reason is required")
			case errors.Is(err, domain.ErrTenantNotMetered):
				abort(c, probNotMetered, "tenant is not metered")
			case err != nil:
				serverError(c, err)
			default:
				return http.StatusAccepted, limitSyncResponse{DesiredVersion: v}, true
			}
			return 0, nil, false
		})
	}
}

// driftBody is UM-O7's response.
type driftBody struct {
	Items []port.DriftRow `json:"items"`
}

// syncDriftHandler is UM-O7 (sysPool: it spans tenants).
//
//	@Summary	Tenants whose acknowledged version lags, by target (UM-O7)
//	@Tags		operator
//	@Produce	json
//	@Param		limit	query		int	false	"1–1000, default 100"
//	@Success	200		{object}	driftBody
//	@Router		/api/v1/operator/usage/sync-drift [get]
func syncDriftHandler(cfg OperatorConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		limit := 100
		if raw := c.Query("limit"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > 1000 {
				abort(c, probValidation, "limit must be 1–1000")
				return
			}
			limit = n
		}
		rows, err := cfg.Drift.SyncDrift(c.Request.Context(), limit)
		if err != nil {
			serverError(c, err)
			return
		}
		if rows == nil {
			rows = []port.DriftRow{}
		}
		c.JSON(http.StatusOK, driftBody{Items: rows})
	}
}
