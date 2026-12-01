package domain

import "math/bits"

// QuotaState is a counter's evaluation state (LLD §4.1).
type QuotaState string

// Quota states.
const (
	QuotaNone     QuotaState = "none"
	QuotaWarned   QuotaState = "warned"
	QuotaExceeded QuotaState = "exceeded"
)

// QuotaEventType names the quota events of §7.2.
type QuotaEventType string

// Quota event types.
const (
	EventQuotaWarning  QuotaEventType = "TenantQuotaWarning"
	EventQuotaExceeded QuotaEventType = "TenantQuotaExceeded"
)

// RestoreCause is why a counter became restorable (§8.3, §8.6 step 6).
type RestoreCause string

// Restore causes.
const (
	RestoreLimitRaised RestoreCause = "limit_raised"
	RestoreWindowReset RestoreCause = "window_reset"
)

// QuotaEvent is an event the evaluation asks to emit for limit Limit.
//
// Events are candidates: the caller inserts each into quota_event_log, whose
// key (tenant, period, resource, type, limit) makes it at most once
// (USG-EVT-1), and enqueues only the rows it actually inserted. That is how
// "a TenantQuotaWarning first if none was logged for L" holds without the
// evaluation knowing the log.
type QuotaEvent struct {
	Type  QuotaEventType
	Limit int64
	Used  int64
}

// CounterState is what the evaluation reads from and writes to a counter.
type CounterState struct {
	State QuotaState
	// Evaluated is false until the counter is first evaluated; then
	// EvaluatedLimit nil means unlimited.
	Evaluated      bool
	EvaluatedLimit *int64
	RestorePending bool
	RestoreCause   RestoreCause
}

// Evaluation is the outcome of Evaluate.
type Evaluation struct {
	Counter CounterState
	Events  []QuotaEvent
}

// DefaultWarningPct is QUOTA_WARNING_PCT's default (LLD §12).
const DefaultWarningPct = 80

// atLeastPct reports used ≥ pct% of limit exactly, without overflow.
func atLeastPct(used, limit, pct int64) bool {
	hiU, loU := bits.Mul64(uint64(used), 100)
	hiL, loL := bits.Mul64(uint64(limit), uint64(pct))
	return hiU > hiL || (hiU == hiL && loU >= loL)
}

// band is the state used puts a counter in against a finite limit.
func band(used, limit, warnPct int64) QuotaState {
	switch {
	case used >= limit:
		return QuotaExceeded
	case atLeastPct(used, limit, warnPct):
		return QuotaWarned
	}
	return QuotaNone
}

func rank(s QuotaState) int {
	switch s {
	case QuotaExceeded:
		return 2
	case QuotaWarned:
		return 1
	case QuotaNone:
	}
	return 0
}

// crossing is the §8.3 table for an upward move into target: exceeded emits
// a warning first (dropped by the log key if one was logged for limit).
func crossing(target QuotaState, limit, used int64) []QuotaEvent {
	switch target {
	case QuotaExceeded:
		return []QuotaEvent{{EventQuotaWarning, limit, used}, {EventQuotaExceeded, limit, used}}
	case QuotaWarned:
		return []QuotaEvent{{EventQuotaWarning, limit, used}}
	case QuotaNone:
	}
	return nil
}

// Evaluate applies §8.3 to a counter after its usage or its limit changed.
// used must be ≥ 0; limit nil means unlimited. Nothing here blocks anything
// (USG-INV-1): the result only says which state to store and which events to
// offer the log.
//
//   - Unlimited: state none, no events; exceeded becomes restorable.
//   - Same limit (or first evaluation): an upward band move emits the table's
//     events; otherwise the state is unchanged (usage going down, for example
//     through a correction, does not move it back).
//   - Raised: the state moves to the new band. Out of exceeded with headroom
//     it is restorable, silently (the restore is the signal). An upward move
//     at the same time is a crossing and emits.
//   - Lowered (also from unlimited): the new band, with its own event for the
//     new limit only (Exceeded, or Warning).
func Evaluate(prev CounterState, used int64, limit *int64) Evaluation {
	return EvaluateAt(prev, used, limit, DefaultWarningPct)
}

// EvaluateAt is Evaluate with the warning threshold in percent
// (QUOTA_WARNING_PCT, 1..99; anything else uses the default).
func EvaluateAt(prev CounterState, used int64, limit *int64, warnPct int) Evaluation {
	if warnPct < 1 || warnPct > 99 {
		warnPct = DefaultWarningPct
	}
	if prev.State == "" {
		prev.State = QuotaNone // a counter's default (LLD §4.2.4)
	}
	next := prev
	next.Evaluated = true
	next.EvaluatedLimit = limit

	if limit == nil {
		next.State = QuotaNone
		if prev.State == QuotaExceeded {
			next.RestorePending, next.RestoreCause = true, RestoreLimitRaised
		}
		return Evaluation{Counter: next}
	}
	l := *limit
	target := band(used, l, int64(warnPct))
	if target == QuotaExceeded && prev.RestoreCause != RestoreWindowReset {
		// Exceeded again under the same window: a limit_raised restore is
		// void. A window_reset restore (conversion, §8.8) belongs to the new
		// window and survives late usage of the ended one.
		next.RestorePending, next.RestoreCause = false, ""
	}
	old := prev.EvaluatedLimit

	switch {
	case prev.Evaluated && (old == nil || l < *old): // lowered
		next.State = target
		switch target {
		case QuotaExceeded:
			return Evaluation{Counter: next, Events: []QuotaEvent{{EventQuotaExceeded, l, used}}}
		case QuotaWarned:
			return Evaluation{Counter: next, Events: []QuotaEvent{{EventQuotaWarning, l, used}}}
		case QuotaNone:
		}
		return Evaluation{Counter: next}

	case prev.Evaluated && l > *old: // raised
		next.State = target
		if prev.State == QuotaExceeded && target != QuotaExceeded {
			next.RestorePending, next.RestoreCause = true, RestoreLimitRaised
		}
		if rank(target) > rank(prev.State) {
			return Evaluation{Counter: next, Events: crossing(target, l, used)}
		}
		return Evaluation{Counter: next}
	}

	// Same limit, or the first evaluation.
	if rank(target) > rank(prev.State) {
		next.State = target
		return Evaluation{Counter: next, Events: crossing(target, l, used)}
	}
	return Evaluation{Counter: next}
}
