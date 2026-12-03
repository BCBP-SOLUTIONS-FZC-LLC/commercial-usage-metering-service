package unit

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

func s(v string) *string { return &v }
func n(v int64) *int64   { return &v }

func validRaw() domain.RawUsageRecord {
	return domain.RawUsageRecord{
		CallID: s("6F9C1B2E-0000-4000-8000-0000000000AA"), TenantID: s(tA), TokensIn: n(10), TokensOut: n(20),
		Timestamp: s("2026-11-20T11:59:00.123456789Z"), ModelProfile: s("standard"), Backend: s("claude-sonnet"),
		Payer: s("tenant"),
	}
}

var policy = domain.IngestPolicy{MaxFutureSkew: 300 * time.Second, TaskClassMap: map[string]string{"standard": "chat"}}

func TestRecord_Valid(t *testing.T) {
	r, err := policy.Validate(validRaw(), now)
	require.NoError(t, err)
	assert.Equal(t, "6f9c1b2e-0000-4000-8000-0000000000aa", r.CallID, "lower-cased")
	assert.Equal(t, int64(30), r.Tokens())
	assert.Equal(t, "chat", r.TaskClass, "derived from TASK_CLASS_MAP")
	assert.Equal(t, time.Date(2026, 11, 20, 11, 59, 0, 123456000, time.UTC), r.OccurredAt, "microseconds")
	assert.Equal(t, domain.PayerTenant, r.Payer)
	assert.False(t, r.PayerMissing)
}

func TestRecord_TaskClassSentOrUnknown(t *testing.T) {
	raw := validRaw()
	raw.TaskClass = s("summarise")
	r, _ := policy.Validate(raw, now)
	assert.Equal(t, "summarise", r.TaskClass)
	raw = validRaw()
	raw.ModelProfile = s("other")
	r, _ = policy.Validate(raw, now)
	assert.Equal(t, domain.UnknownTaskClass, r.TaskClass)
}

func TestRecord_Payer(t *testing.T) {
	raw := validRaw()
	raw.Payer = nil
	r, err := policy.Validate(raw, now)
	require.NoError(t, err)
	assert.Equal(t, domain.PayerTenant, r.Payer, "missing payer counts as tenant")
	assert.True(t, r.PayerMissing)

	strict := policy
	strict.RequirePayer = true
	_, err = strict.Validate(raw, now)
	assert.Equal(t, domain.RejectPayerMissing, domain.RejectReasonOf(err))

	raw.Payer = s("platform")
	r, _ = policy.Validate(raw, now)
	assert.Equal(t, domain.PayerPlatform, r.Payer)
	raw.Payer = s("someone")
	_, err = policy.Validate(raw, now)
	assert.Equal(t, domain.RejectInvalid, domain.RejectReasonOf(err))
}

func TestRecord_Capability(t *testing.T) {
	raw := validRaw()
	raw.Capability = s(strings.Repeat("é", 100))
	r, err := policy.Validate(raw, now)
	require.NoError(t, err)
	assert.Equal(t, domain.CapabilityMaxLen, len([]rune(*r.Capability)), "64 characters, never mid-rune (USG-INV-10)")
}

func TestRecord_Rejections(t *testing.T) {
	cases := map[string]func(*domain.RawUsageRecord){
		"call_id missing":     func(r *domain.RawUsageRecord) { r.CallID = nil },
		"call_id not uuid":    func(r *domain.RawUsageRecord) { r.CallID = s("x") },
		"call_id bad chars":   func(r *domain.RawUsageRecord) { r.CallID = s("6f9c1b2e-0000-4000-8000-0000000000zz") },
		"tenant nil uuid":     func(r *domain.RawUsageRecord) { r.TenantID = s("00000000-0000-0000-0000-000000000000") },
		"negative tokens":     func(r *domain.RawUsageRecord) { r.TokensIn = n(-1) },
		"tokens missing":      func(r *domain.RawUsageRecord) { r.TokensOut = nil },
		"no timestamp":        func(r *domain.RawUsageRecord) { r.Timestamp = nil },
		"bad timestamp":       func(r *domain.RawUsageRecord) { r.Timestamp = s("yesterday") },
		"no model_profile":    func(r *domain.RawUsageRecord) { r.ModelProfile = s(" ") },
		"no backend":          func(r *domain.RawUsageRecord) { r.Backend = nil },
		"call_id not v4":      func(r *domain.RawUsageRecord) { r.CallID = s("6f9c1b2e-0000-7000-8000-0000000000aa") },
		"tokens_in too big":   func(r *domain.RawUsageRecord) { r.TokensIn = n(domain.MaxTokensPerCall + 1) },
		"tokens_out wraps":    func(r *domain.RawUsageRecord) { r.TokensOut = n(9223372036854775807) },
		"backend too long":    func(r *domain.RawUsageRecord) { r.Backend = s(strings.Repeat("b", domain.IdentifierMaxLen+1)) },
		"profile too long":    func(r *domain.RawUsageRecord) { r.ModelProfile = s(strings.Repeat("p", domain.IdentifierMaxLen+1)) },
		"task_class too long": func(r *domain.RawUsageRecord) { r.TaskClass = s(strings.Repeat("t", domain.TaskClassMaxLen+1)) },
	}
	for name, mutate := range cases {
		raw := validRaw()
		mutate(&raw)
		_, err := policy.Validate(raw, now)
		assert.Equal(t, domain.RejectInvalid, domain.RejectReasonOf(err), name)
	}
	raw := validRaw()
	raw.Timestamp = s(now.Add(301 * time.Second).Format(time.RFC3339))
	_, err := policy.Validate(raw, now)
	assert.Equal(t, domain.RejectFutureTime, domain.RejectReasonOf(err))
	raw.Timestamp = s(now.Add(299 * time.Second).Format(time.RFC3339))
	_, err = policy.Validate(raw, now)
	assert.NoError(t, err, "within MAX_FUTURE_SKEW")
	assert.Contains(t, (&domain.RejectError{Reason: domain.RejectDecode, Detail: "x"}).Error(), "decode")
	assert.Equal(t, domain.RejectReason(""), domain.RejectReasonOf(assert.AnError))
}

func TestQuotaThresholdEvent(t *testing.T) {
	p := domain.MonthlyPeriodFor(now)
	ev := domain.QuotaThresholdEvent(tA, domain.ResourceLLMTokens, domain.QuotaEvent{Type: domain.EventQuotaExceeded, Limit: 10, Used: 12}, 80, p, domain.PlanInfo{PlanCode: "pro", IsTrial: true})
	assert.Equal(t, domain.EventTypeQuotaExceeded, ev.Type)
	pl := ev.Payload.(domain.QuotaThresholdPayload)
	assert.Equal(t, 100, pl.ThresholdPct)
	assert.True(t, pl.IsTrial)
	assert.Equal(t, p.Start, pl.PeriodStart)
}

func TestEvaluateAt_ConfiguredWarningPct(t *testing.T) {
	assert.Equal(t, domain.QuotaWarned, domain.EvaluateAt(domain.CounterState{}, 70, lim(100), 70).Counter.State)
	assert.Equal(t, domain.QuotaNone, domain.EvaluateAt(domain.CounterState{}, 69, lim(100), 70).Counter.State)
	assert.Equal(t, domain.QuotaNone, domain.EvaluateAt(domain.CounterState{}, 79, lim(100), 0).Counter.State, "invalid pct falls back to 80")
}

// MAX_PAST_AGE: a record older than the late-record window can no longer be
// re-closed, so it is dead-lettered instead of opening an old period.
func TestRecord_PastAgeClamp(t *testing.T) {
	p := policy
	p.LateWindow = 336 * time.Hour
	// now is 2026-11-20. An October record's period ended on 1 Nov: 19 days
	// ago, beyond the 14-day window plus a day.
	raw := validRaw()
	raw.Timestamp = s("2026-10-03T10:00:00Z")
	_, err := p.Validate(raw, now)
	assert.Equal(t, domain.RejectPastTime, domain.RejectReasonOf(err))
	// A record 19 days old whose period is still open (November) is countable:
	// age alone is not the test.
	raw.Timestamp = s("2026-11-01T00:00:00Z")
	_, err = p.Validate(raw, now)
	assert.NoError(t, err, "its period is still open")
	// The October record with a wider window is accepted.
	p.LateWindow = 30 * 24 * time.Hour
	raw.Timestamp = s("2026-10-03T10:00:00Z")
	_, err = p.Validate(raw, now)
	assert.NoError(t, err, "inside a 30-day window")
	_, err = policy.Validate(func() domain.RawUsageRecord {
		r := validRaw()
		r.Timestamp = s(now.Add(-8000 * time.Hour).Format(time.RFC3339))
		return r
	}(), now)
	assert.NoError(t, err, "MaxPastAge 0 means no lower bound")
}

func TestRecord_FreeTextIsCut(t *testing.T) {
	raw := validRaw()
	raw.CorrelationID = s(strings.Repeat("c", domain.CorrelationIDMaxLen+50))
	raw.Residency = s(strings.Repeat("r", domain.ResidencyMaxLen+10))
	r, err := policy.Validate(raw, now)
	require.NoError(t, err)
	assert.Len(t, *r.CorrelationID, domain.CorrelationIDMaxLen)
	assert.Len(t, *r.Residency, domain.ResidencyMaxLen)
}

func TestRecord_RejectsNUL(t *testing.T) {
	for name, set := range map[string]func(*domain.RawUsageRecord){
		"model_profile":  func(r *domain.RawUsageRecord) { r.ModelProfile = s("a\x00b") },
		"backend":        func(r *domain.RawUsageRecord) { r.Backend = s("a\x00b") },
		"task_class":     func(r *domain.RawUsageRecord) { r.TaskClass = s("a\x00b") },
		"capability":     func(r *domain.RawUsageRecord) { r.Capability = s("a\x00b") },
		"correlation_id": func(r *domain.RawUsageRecord) { r.CorrelationID = s("a\x00b") },
		"residency":      func(r *domain.RawUsageRecord) { r.Residency = s("a\x00b") },
	} {
		raw := validRaw()
		set(&raw)
		_, err := policy.Validate(raw, now)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), "NUL", name)
	}
}
