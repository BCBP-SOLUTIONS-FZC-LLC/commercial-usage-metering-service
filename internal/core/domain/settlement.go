package domain

import (
	"crypto/sha1" //nolint:gosec // UUID v5 is defined over SHA-1 (RFC 9562 §5.5); not used for security.
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// SettlementKind is why add-on consumption is reported (LLD §4.2.6).
type SettlementKind string

// Settlement kinds.
const (
	SettlementPackExpiry  SettlementKind = "pack_expiry"  // UM-I2, §8.7
	SettlementPeriodClose SettlementKind = "period_close" // §8.6
	SettlementLateReclose SettlementKind = "late_reclose" // §9.4
)

// SettlementNamespace is NS_USAGE, the UUID v5 namespace of settlement
// request ids (§8.6 step 4). It is UUIDv5(RFC 9562 URL namespace,
// "urn:bcbp:commercial-usage-metering:addon-settlement"). It must never
// change: Entitlements dedupes ENT-I3 on the ids derived from it
// (USG-INV-8).
const SettlementNamespace = "abdaeeda-0f90-51ce-a681-931598c9dd2b"

// SettlementRequestID is the ENT-I3 request_id of the seq-th settlement of a
// tenant's period: UUIDv5(NS_USAGE, "{tenant_id}|{period_start}|{kind}|{seq}").
// A retry, a crashed job or a catch-up run derives the same id, so
// Entitlements records the consumption once (USG-INV-8). period_start is
// written at the precision Postgres stores (DBTime), so an id derived from
// an in-memory conversion moment equals one derived from the stored
// period_start. Callers still send the id stored on the pending row, never a
// re-derived one.
func SettlementRequestID(tenantID string, periodStart time.Time, kind SettlementKind, seq int) string {
	name := fmt.Sprintf("%s|%s|%s|%d", strings.ToLower(tenantID), DBTime(periodStart).Format(time.RFC3339Nano), kind, seq)
	return uuidV5(SettlementNamespace, name)
}

// uuidV5 implements RFC 9562 §5.5 over a namespace in canonical form.
func uuidV5(namespace, name string) string {
	ns, err := hex.DecodeString(strings.ReplaceAll(namespace, "-", ""))
	if err != nil || len(ns) != 16 {
		panic("domain: invalid UUID namespace " + namespace)
	}
	h := sha1.New() //nolint:gosec // see import
	h.Write(ns)
	h.Write([]byte(name))
	b := h.Sum(nil)[:16]
	b[6] = (b[6] & 0x0f) | 0x50 // version 5
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 9562 variant
	s := hex.EncodeToString(b)
	return s[0:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:32]
}

// Drawdown is one ENT-I3 call (LLD §18.1.2). Tokens is always > 0: N = 0
// makes no call.
type Drawdown struct {
	TenantID    string
	PeriodStart time.Time
	Tokens      int64
	RequestID   string
}

// DrawdownResult is what Entitlements recorded. TokensCovered is below the
// reported amount after a shortfall (ENT-D9); it is what the ceiling adds
// back (Sc, §8.5).
type DrawdownResult struct {
	DrawdownID    string
	TokensCovered int64
	RecordedAt    time.Time
}
