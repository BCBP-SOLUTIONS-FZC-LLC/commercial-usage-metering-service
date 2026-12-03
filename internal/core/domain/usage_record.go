package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// RejectReason is why a usage record is not ingested (LLD §7.3.1); the
// ingest_rejected_total{reason} label (§11.2).
type RejectReason string

// Reject reasons. Every rejected record goes to the DLQ at once (§7.4).
const (
	RejectDecode       RejectReason = "decode"            // not JSON, or no record in it
	RejectContent      RejectReason = "content"           // a prompt/answer field (USG-INV-10)
	RejectInvalid      RejectReason = "invalid"           // a required field missing or malformed
	RejectFutureTime   RejectReason = "future_time_clamp" // timestamp too far ahead
	RejectPastTime     RejectReason = "past_time_clamp"   // its period ended longer ago than the late-record window (cannot be re-closed)
	RejectPayerMissing RejectReason = "payer_missing"     // INGEST_REQUIRE_PAYER and no payer
)

// ContentFields are field names that would carry prompt or answer text. A
// record with any of them is rejected and alerts (UsageMeteringContentInFeed).
var ContentFields = []string{"prompt", "completion", "messages", "content"}

// CapabilityMaxLen bounds the free-text capability (USG-INV-10).
const CapabilityMaxLen = 64

// Bounds on the feed's text fields. Identifiers are rejected above the bound
// (a task_class is a metric label, a backend keys the reconciliation); free
// text is cut, as capability is.
const (
	IdentifierMaxLen    = 128 // model_profile, backend
	TaskClassMaxLen     = 64
	CorrelationIDMaxLen = 256
	ResidencyMaxLen     = 64
)

// UnknownTaskClass is stored when no task class is sent or mapped.
const UnknownTaskClass = "unknown"

// RejectError is a record rejection with its reason.
type RejectError struct {
	Reason RejectReason
	Detail string
}

func (e *RejectError) Error() string {
	return fmt.Sprintf("usage record rejected (%s): %s", e.Reason, e.Detail)
}

// RejectReasonOf returns the reason of a *RejectError, or "".
func RejectReasonOf(err error) RejectReason {
	var re *RejectError
	if errors.As(err, &re) {
		return re.Reason
	}
	return ""
}

func reject(reason RejectReason, format string, args ...any) error {
	return &RejectError{Reason: reason, Detail: fmt.Sprintf(format, args...)}
}

// RawUsageRecord is a usage record as decoded from the feed, before
// validation. Optional fields are nil when absent.
type RawUsageRecord struct {
	CallID        *string
	TenantID      *string
	TokensIn      *int64
	TokensOut     *int64
	Timestamp     *string
	ModelProfile  *string
	Backend       *string
	TaskClass     *string
	Payer         *string
	Capability    *string
	CorrelationID *string
	Residency     *string
}

// UsageRecord is one validated Gateway call (LLD §4.2.3).
type UsageRecord struct {
	CallID        string
	TenantID      string
	TokensIn      int64
	TokensOut     int64
	OccurredAt    time.Time // DBTime precision
	ModelProfile  string
	Backend       string
	TaskClass     string
	Payer         Payer
	PayerMissing  bool // payer not sent: counted as tenant (§7.3.1)
	Capability    *string
	CorrelationID *string
	Residency     *string
}

// MaxTokensPerCall bounds tokens_in and tokens_out each, so a call's total
// and a batch's sums never overflow int64 or the bigint counters.
const MaxTokensPerCall int64 = 1_000_000_000_000

// Tokens is the call's total.
func (r UsageRecord) Tokens() int64 { return r.TokensIn + r.TokensOut }

// IngestPolicy is the configuration validation depends on (LLD §12).
type IngestPolicy struct {
	MaxFutureSkew time.Duration     // MAX_FUTURE_SKEW
	LateWindow    time.Duration     // LATE_RECORD_REVISION_WINDOW (0: no lower bound): a record whose period ended longer ago than this (plus a day) can no longer be re-closed
	RequirePayer  bool              // INGEST_REQUIRE_PAYER
	TaskClassMap  map[string]string // TASK_CLASS_MAP: model_profile → task_class
}

// Validate turns a raw record into a UsageRecord or a *RejectError
// (LLD §7.3.1). now is the receive time.
func (p IngestPolicy) Validate(raw RawUsageRecord, now time.Time) (UsageRecord, error) {
	callID, ok := uuidField(raw.CallID)
	if !ok {
		return UsageRecord{}, reject(RejectInvalid, "call_id must be a UUID")
	}
	if callID[14] != '4' {
		return UsageRecord{}, reject(RejectInvalid, "call_id must be a UUID v4")
	}
	tenantID, ok := uuidField(raw.TenantID)
	if !ok || tenantID == "00000000-0000-0000-0000-000000000000" {
		return UsageRecord{}, reject(RejectInvalid, "tenant_id must be a UUID")
	}
	if raw.TokensIn == nil || raw.TokensOut == nil || *raw.TokensIn < 0 || *raw.TokensOut < 0 {
		return UsageRecord{}, reject(RejectInvalid, "tokens_in and tokens_out must be integers ≥ 0")
	}
	if *raw.TokensIn > MaxTokensPerCall || *raw.TokensOut > MaxTokensPerCall {
		return UsageRecord{}, reject(RejectInvalid, "tokens_in and tokens_out must be ≤ %d", MaxTokensPerCall)
	}
	if raw.Timestamp == nil {
		return UsageRecord{}, reject(RejectInvalid, "timestamp required")
	}
	at, err := time.Parse(time.RFC3339Nano, *raw.Timestamp)
	if err != nil {
		return UsageRecord{}, reject(RejectInvalid, "timestamp must be RFC 3339")
	}
	if skew := p.MaxFutureSkew; skew > 0 && at.After(now.Add(skew)) {
		return UsageRecord{}, reject(RejectFutureTime, "timestamp %s is more than %s ahead", at.UTC().Format(time.RFC3339), skew)
	}
	// Measured from the END of the record's period, as the close does (§9.4):
	// a record for a period that is still open, or closed within the late-record
	// window, is countable however old its timestamp. Only one beyond the window
	// (plus a day of margin) can no longer be re-closed.
	if w := p.LateWindow; w > 0 && MonthlyPeriodFor(at).End.Add(w+24*time.Hour).Before(now) {
		return UsageRecord{}, reject(RejectPastTime, "timestamp %s is beyond the late-record window of its period", at.UTC().Format(time.RFC3339))
	}
	profile, ok := nonEmpty(raw.ModelProfile)
	if !ok {
		return UsageRecord{}, reject(RejectInvalid, "model_profile required")
	}
	backend, ok := nonEmpty(raw.Backend)
	if !ok {
		return UsageRecord{}, reject(RejectInvalid, "backend required")
	}
	if utf8.RuneCountInString(profile) > IdentifierMaxLen || utf8.RuneCountInString(backend) > IdentifierMaxLen {
		return UsageRecord{}, reject(RejectInvalid, "model_profile and backend must be at most %d characters", IdentifierMaxLen)
	}

	for _, v := range []*string{&profile, &backend, raw.TaskClass, raw.Capability, raw.CorrelationID, raw.Residency} {
		if v != nil && strings.ContainsRune(*v, 0) {
			return UsageRecord{}, reject(RejectInvalid, "text fields must not contain NUL")
		}
	}

	rec := UsageRecord{
		CallID: callID, TenantID: tenantID,
		TokensIn: *raw.TokensIn, TokensOut: *raw.TokensOut,
		OccurredAt:    DBTime(at),
		ModelProfile:  profile,
		Backend:       backend,
		TaskClass:     UnknownTaskClass,
		CorrelationID: optionalMax(raw.CorrelationID, CorrelationIDMaxLen),
		Residency:     optionalMax(raw.Residency, ResidencyMaxLen),
	}
	if tc, ok := nonEmpty(raw.TaskClass); ok {
		if utf8.RuneCountInString(tc) > TaskClassMaxLen {
			return UsageRecord{}, reject(RejectInvalid, "task_class must be at most %d characters", TaskClassMaxLen)
		}
		rec.TaskClass = tc
	} else if tc, ok := p.TaskClassMap[profile]; ok && tc != "" {
		rec.TaskClass = tc
	}

	switch payer, _ := nonEmpty(raw.Payer); payer {
	case string(PayerTenant):
		rec.Payer = PayerTenant
	case string(PayerPlatform):
		rec.Payer = PayerPlatform
	case "":
		if p.RequirePayer {
			return UsageRecord{}, reject(RejectPayerMissing, "payer required (INGEST_REQUIRE_PAYER)")
		}
		rec.Payer, rec.PayerMissing = PayerTenant, true
	default:
		return UsageRecord{}, reject(RejectInvalid, "payer must be tenant or platform")
	}

	if c, ok := nonEmpty(raw.Capability); ok {
		c = truncateRunes(c, CapabilityMaxLen)
		rec.Capability = &c
	}
	return rec, nil
}

func nonEmpty(s *string) (string, bool) {
	if s == nil {
		return "", false
	}
	v := strings.TrimSpace(*s)
	return v, v != ""
}

// optionalMax is optional, cut to at most n characters.
func optionalMax(s *string, n int) *string {
	v, ok := nonEmpty(s)
	if !ok {
		return nil
	}
	v = truncateRunes(v, n)
	return &v
}

// truncateRunes cuts s to at most n characters, never mid-rune.
func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

// uuidField returns the field lower-cased if it is a canonical UUID.
func uuidField(s *string) (string, bool) {
	v, ok := nonEmpty(s)
	if !ok || len(v) != 36 {
		return "", false
	}
	for i, c := range v {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return "", false
			}
		default:
			if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
				return "", false
			}
		}
	}
	return strings.ToLower(v), true
}
