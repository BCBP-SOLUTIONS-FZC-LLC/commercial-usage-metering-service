package http

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/problem"
	"github.com/gin-gonic/gin"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
)

const headerXFCC = "X-Forwarded-Client-Cert"

// Problem types of this service (LLD §5.5, §17).
var ()

// Settler is UM-I2's service (service.SettlementService).
type Settler interface {
	Settle(ctx context.Context, tenantID string) (service.SettleResult, error)
}

// Idempotent replays responses (service.Idempotency).
type Idempotent interface {
	Replay(ctx context.Context, key string, hash []byte) (int, []byte, bool, error)
	Save(ctx context.Context, key string, hash []byte, status int, body []byte) error
}

// SettlementConfig wires UM-I2.
type SettlementConfig struct {
	Settler     Settler
	Idempotency Idempotent
	// CallerPrincipal is SETTLEMENT_CALLER_PRINCIPAL: the only admitted
	// mTLS principal (Entitlements, §5.2).
	CallerPrincipal string
}

// principalFromXFCC returns the mTLS principal ("cluster.local/ns/<ns>/sa/<sa>")
// from the last element of X-Forwarded-Client-Cert (as Entitlements B-2).
func principalFromXFCC(h string) string {
	if h == "" {
		return ""
	}
	elems := strings.Split(h, ",")
	for _, pair := range strings.Split(elems[len(elems)-1], ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(pair), "=")
		if ok && strings.EqualFold(k, "URI") {
			return strings.TrimPrefix(strings.Trim(v, `"`), "spiffe://")
		}
	}
	return ""
}

type settleBody struct {
	Reason  string `json:"reason"`
	AddonID string `json:"addon_id"`
}

func abort(c *gin.Context, t problem.Type, detail string) {
	gincommon.AbortWithProblem(c, problem.NewError(t, detail))
}

// invalid answers 400 with field-level validationErrors (the platform's
// validation-failed problem); the messages never echo the rejected value.
func invalid(c *gin.Context, fields ...problem.FieldError) {
	gincommon.AbortWithProblem(c, problem.NewValidationError(fields...))
}

func field(name, message string) problem.FieldError {
	return problem.FieldError{Field: name, Message: message}
}

// bindBody decodes an already-read JSON body through gincommon, which maps a
// malformed, empty or mistyped body to validationErrors and an oversize one
// to 413. It reports whether the handler may continue.
func bindBody(c *gin.Context, body []byte, obj any) bool {
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	if err := gincommon.ShouldBindJSON(c, obj); err != nil {
		gincommon.AbortWithProblem(c, err)
		return false
	}
	return true
}

// serverError answers 503 DB_UNAVAILABLE for a lost database connection
// (the caller retries) and 500 for anything else (§5.5).
func serverError(c *gin.Context, err error) {
	if errors.Is(err, domain.ErrDBUnavailable) {
		abort(c, probDBUnavailable, "database unavailable; retry later")
		return
	}
	gincommon.AbortWithProblem(c, problem.NewInternalError(err))
}

// settlementHandler is UM-I2, POST /api/v1/internal/tenants/:id/usage/addon-settlements
// (LLD §5.4, §8.7).
//
//	@Summary	Settle add-on consumption before a pack expires (UM-I2)
//	@Tags		internal
//	@Param		id				path		string	true	"Tenant id"
//	@Param		Idempotency-Key	header		string	true	"settle:<addon_id>:<expires_at>:<attempt_at>"
//	@Success	200				{object}	service.SettleResult
//	@Router		/api/v1/internal/tenants/{id}/usage/addon-settlements [post]
func settlementHandler(cfg SettlementConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if cfg.CallerPrincipal == "" || principalFromXFCC(c.GetHeader(headerXFCC)) != cfg.CallerPrincipal {
			abort(c, probNotAdmitted, "only Entitlements may call this route")
			return
		}
		tenant, err := domain.ValidTenantID(c.Param("id"))
		if err != nil {
			invalid(c, field("id", "must be a UUID"))
			return
		}
		idem := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
		if idem == "" || len(idem) > 255 {
			invalid(c, field("Idempotency-Key", "is required"))
			return
		}
		var body settleBody
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<14)
		if err := gincommon.ShouldBindJSON(c, &body); err != nil {
			gincommon.AbortWithProblem(c, err)
			return
		}
		var bad []problem.FieldError
		if body.Reason != "pack_expiry" {
			bad = append(bad, field("reason", "must be pack_expiry"))
		}
		if _, err := domain.ValidTenantID(body.AddonID); err != nil {
			bad = append(bad, field("addon_id", "must be a UUID"))
		}
		if len(bad) > 0 {
			invalid(c, bad...)
			return
		}
		ctx := port.WithTenant(c.Request.Context(), tenant)
		key := "UM-I2:" + tenant + ":" + idem
		h := sha256.Sum256([]byte(tenant + "\n" + body.Reason + "\n" + strings.ToLower(body.AddonID)))

		status, stored, found, err := cfg.Idempotency.Replay(ctx, key, h[:])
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

		res, err := cfg.Settler.Settle(ctx, tenant)
		switch {
		case errors.Is(err, domain.ErrTenantNotMetered):
			abort(c, probNotMetered, "tenant is not metered")
		case errors.Is(err, domain.ErrIngestBehind):
			abort(c, probIngestBehind, "usage ingest is behind; retry later")
		case errors.Is(err, domain.ErrSettlementDisabled):
			abort(c, probSettleOff, "add-on drawdown is disabled")
		case errors.Is(err, domain.ErrEntitlementsUnavailable):
			abort(c, probEntUnavail, "Entitlements unavailable; retry later")
		case err != nil:
			serverError(c, err)
		default:
			out, _ := json.Marshal(res)
			// Only a 200 is stored: a retry after a 503 must settle anew.
			if err := cfg.Idempotency.Save(ctx, key, h[:], http.StatusOK, out); err != nil {
				serverError(c, err)
				return
			}
			c.Data(http.StatusOK, "application/json", out)
		}
	}
}
