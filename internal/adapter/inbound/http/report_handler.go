package http

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
)

var ()

// Reconciler is UM-O2 and UM-O3 (service.ReconService on the sysPool).
type Reconciler interface {
	Start(ctx context.Context, req service.ReconRequest) (string, error)
	Run(ctx context.Context, runID string) (domain.ReconRun, error)
}

// TrialReporter is UM-O6 (service.TrialReportService on the sysPool).
type TrialReporter interface {
	Report(ctx context.Context, month time.Time) (domain.TrialReport, error)
}

// reconRequest is UM-O2's body (§5.4).
type reconRequest struct {
	Month      string `json:"month"`
	Provider   string `json:"provider"`
	SourceKind string `json:"source_kind"`
	SourceRef  string `json:"source_ref"`
	Reason     string `json:"reason"`
}

// reconStarted is UM-O2's 202 body.
type reconStarted struct {
	RunID string `json:"run_id"`
}

// reconStartHandler is UM-O2.
//
//	@Summary	Start a usage-versus-provider-invoice reconciliation run (UM-O2)
//	@Tags		operator
//	@Accept		json
//	@Produce	json
//	@Param		Idempotency-Key	header		string			true	"Replayed for 24 h"
//	@Param		body			body		reconRequest	true	"Run"
//	@Success	202				{object}	reconStarted
//	@Router		/api/v1/operator/usage/reconciliation-runs [post]
func reconStartHandler(cfg OperatorConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		body, ok := readBody(c)
		if !ok {
			return
		}
		var req reconRequest
		if !bindBody(c, body, &req) {
			return
		}
		if strings.TrimSpace(req.Reason) == "" {
			abort(c, probReasonRequired, "reason is required")
			return
		}
		idempotent(c, cfg.Idempotency, "UM-O2", "", body, func(ctx context.Context, _ string) (int, any, bool) {
			id, err := cfg.Recon.Start(ctx, service.ReconRequest{Month: req.Month, Provider: req.Provider,
				SourceKind: req.SourceKind, SourceRef: req.SourceRef, Reason: req.Reason, OperatorID: c.GetString(headerUserID)})
			switch {
			case errors.Is(err, domain.ErrReasonRequired):
				abort(c, probReasonRequired, "reason is required")
			case errors.Is(err, domain.ErrInvalidMonth):
				abort(c, probInvalidMonth, "month must be YYYY-MM and already ended")
			case errors.Is(err, domain.ErrInvalidSource):
				invalid(c, field("source_ref", err.Error()))
			case errors.Is(err, domain.ErrRunExists):
				abort(c, probRunExists, "a run for this month and source exists; use a new source_ref")
			case err != nil:
				serverError(c, err)
			default:
				return http.StatusAccepted, reconStarted{RunID: id}, true
			}
			return 0, nil, false
		})
	}
}

// reconRunHandler is UM-O3.
//
//	@Summary	Reconciliation run result and findings (UM-O3)
//	@Tags		operator
//	@Produce	json
//	@Param		run_id	path		string	true	"Run id"
//	@Success	200		{object}	domain.ReconRun
//	@Router		/api/v1/operator/usage/reconciliation-runs/{run_id} [get]
func reconRunHandler(cfg OperatorConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := domain.ValidTenantID(c.Param("run_id"))
		if err != nil {
			invalid(c, field("run_id", "must be a UUID"))
			return
		}
		r, err := cfg.Recon.Run(c.Request.Context(), id)
		switch {
		case errors.Is(err, domain.ErrRunNotFound):
			abort(c, probRunNotFound, "no such reconciliation run")
		case err != nil:
			serverError(c, err)
		default:
			c.JSON(http.StatusOK, r)
		}
	}
}

// trialCSVHeader is UM-O6's CSV layout (§8.13).
var trialCSVHeader = []string{"tenant_id", "plan_code", "trial_profile", "trial_tokens_total", "trial_profile_tokens_used",
	"addon_tokens_used", "second_allocation", "tokens_after_boundary", "addons_exhausted_before_conversion", "converted_at",
	"tokens_by_backend"}

// trialReportHandler is UM-O6: JSON, or text/csv when the caller accepts it.
//
//	@Summary	Trial usage report (UM-O6)
//	@Tags		operator
//	@Produce	json
//	@Produce	text/csv
//	@Param		month	query		string	false	"YYYY-MM; default the previous month"
//	@Success	200		{object}	domain.TrialReport
//	@Router		/api/v1/operator/usage/reports/trial-usage [get]
func trialReportHandler(cfg OperatorConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		now := cfg.Now()
		raw := c.Query("month")
		if raw == "" {
			raw = domain.MonthStart(now).AddDate(0, -1, 0).Format("2006-01")
		}
		month, err := service.ParseMonth(raw, now)
		if err != nil {
			abort(c, probInvalidMonth, "month must be YYYY-MM and not in the future")
			return
		}
		r, err := cfg.Reports.Report(c.Request.Context(), month)
		switch {
		case errors.Is(err, domain.ErrReportMissing):
			abort(c, probReportNotFound, "no trial usage report for that month yet")
			return
		case err != nil:
			serverError(c, err)
			return
		}
		if !strings.Contains(c.GetHeader("Accept"), "text/csv") {
			c.JSON(http.StatusOK, r)
			return
		}
		c.Header("Content-Disposition", `attachment; filename="trial-usage-`+r.Month+`.csv"`)
		c.Status(http.StatusOK)
		c.Writer.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w := csv.NewWriter(c.Writer)
		_ = w.Write(trialCSVHeader)
		for _, row := range r.Rows {
			_ = w.Write(trialCSVRow(row))
		}
		w.Flush()
	}
}

// csvSafe neutralises spreadsheet formula injection: a text cell that starts
// with =, +, -, @, tab or CR would be executed by Excel or Sheets when an
// operator opens the export, so it is prefixed with an apostrophe. The values
// come from Entitlements and IAM, not from users, but an export that is opened
// in a spreadsheet should not depend on that.
func csvSafe(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}

func trialCSVRow(r domain.TrialRow) []string {
	profile, converted := "", ""
	if r.TrialProfile != nil {
		profile = csvSafe(*r.TrialProfile)
	}
	if r.ConvertedAt != nil {
		converted = r.ConvertedAt.UTC().Format(time.RFC3339)
	}
	backends := make([]string, 0, len(r.TokensByBackend))
	for b := range r.TokensByBackend {
		backends = append(backends, b)
	}
	sort.Strings(backends)
	ordered := make(map[string]int64, len(backends))
	for _, b := range backends {
		ordered[b] = r.TokensByBackend[b]
	}
	byBackend, _ := json.Marshal(ordered)
	i := func(v int64) string { return strconv.FormatInt(v, 10) }
	return []string{csvSafe(r.TenantID), csvSafe(r.PlanCode), profile, i(r.TrialTokensTotal), i(r.TrialProfileTokensUsed), i(r.AddonTokensUsed),
		strconv.FormatBool(r.SecondAllocation), i(r.TokensAfterBoundary), strconv.FormatBool(r.AddonsExhaustedBeforeConversion),
		converted, string(byBackend)}
}
