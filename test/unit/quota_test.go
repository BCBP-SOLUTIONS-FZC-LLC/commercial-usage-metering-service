package unit

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

func lim(n int64) *int64 { return &n }

// evalFrom evaluates a counter that was already evaluated against
// `evaluated` (nil = unlimited).
func evalFrom(state domain.QuotaState, evaluated *int64, used int64, limit *int64) domain.Evaluation {
	return domain.Evaluate(domain.CounterState{State: state, Evaluated: true, EvaluatedLimit: evaluated}, used, limit)
}

func warn(l, u int64) domain.QuotaEvent {
	return domain.QuotaEvent{Type: domain.EventQuotaWarning, Limit: l, Used: u}
}
func exceed(l, u int64) domain.QuotaEvent {
	return domain.QuotaEvent{Type: domain.EventQuotaExceeded, Limit: l, Used: u}
}

// §14.1 Quota: 79 % → none; 80 % → one warning; repeat at 85 % → nothing; 100 % → exceeded.
func TestQuota_ThresholdSequence(t *testing.T) {
	l := lim(1000)
	e := evalFrom(domain.QuotaNone, l, 790, l)
	assert.Equal(t, domain.QuotaNone, e.Counter.State)
	assert.Empty(t, e.Events)

	e = domain.Evaluate(e.Counter, 800, l)
	assert.Equal(t, domain.QuotaWarned, e.Counter.State)
	assert.Equal(t, []domain.QuotaEvent{{Type: domain.EventQuotaWarning, Limit: 1000, Used: 800}}, e.Events)

	e = domain.Evaluate(e.Counter, 850, l)
	assert.Equal(t, domain.QuotaWarned, e.Counter.State)
	assert.Empty(t, e.Events, "no repeat warning")

	e = domain.Evaluate(e.Counter, 1000, l)
	assert.Equal(t, domain.QuotaExceeded, e.Counter.State)
	// The warning for 1000 is offered again; the quota_event_log key drops it
	// because it was logged at 80 %. Only Exceeded reaches the outbox.
	assert.Equal(t, []domain.QuotaEvent{warn(1000, 1000), exceed(1000, 1000)}, e.Events)

	e = domain.Evaluate(e.Counter, 1200, l)
	assert.Empty(t, e.Events, "no repeat exceeded")
}

// Straight from none to exceeded: the warning is emitted first.
func TestQuota_JumpPastWarningEmitsBoth(t *testing.T) {
	e := evalFrom(domain.QuotaNone, lim(1000), 1500, lim(1000))
	assert.Equal(t, []domain.QuotaEvent{warn(1000, 1500), exceed(1000, 1500)}, e.Events)
}

// The first evaluation of a counter follows the §8.3 table from none.
func TestQuota_FirstEvaluation(t *testing.T) {
	first := domain.CounterState{State: domain.QuotaNone}
	assert.Empty(t, domain.Evaluate(first, 10, lim(1000)).Events)
	e := domain.Evaluate(first, 900, lim(1000))
	assert.Equal(t, domain.QuotaWarned, e.Counter.State)
	assert.Equal(t, []domain.QuotaEvent{warn(1000, 900)}, e.Events)
	assert.True(t, e.Counter.Evaluated)

	e = domain.Evaluate(first, 1200, lim(1000))
	assert.Equal(t, []domain.QuotaEvent{warn(1000, 1200), exceed(1000, 1200)}, e.Events, "warning first, not only exceeded")
}

// From unlimited to a finite limit is a lowering: only the new band's event.
func TestQuota_UnlimitedToFinite(t *testing.T) {
	e := evalFrom(domain.QuotaNone, nil, 1200, lim(1000))
	assert.Equal(t, []domain.QuotaEvent{exceed(1000, 1200)}, e.Events)
}

// Review cases: a raise in the same evaluation as an upward crossing emits.
func TestQuota_RaisedWithACrossing(t *testing.T) {
	e := evalFrom(domain.QuotaWarned, lim(100), 200, lim(150))
	assert.Equal(t, domain.QuotaExceeded, e.Counter.State)
	assert.Equal(t, []domain.QuotaEvent{warn(150, 200), exceed(150, 200)}, e.Events)

	e = evalFrom(domain.QuotaNone, lim(100), 130, lim(150))
	assert.Equal(t, domain.QuotaWarned, e.Counter.State)
	assert.Equal(t, []domain.QuotaEvent{warn(150, 130)}, e.Events)

	e = evalFrom(domain.QuotaWarned, lim(100), 85, lim(105))
	assert.Equal(t, domain.QuotaWarned, e.Counter.State)
	assert.Empty(t, e.Events, "still warned, no new crossing")
}

// Review case: a counter restored silently into warned still gets its
// warning for the new limit when it later crosses 100 %.
func TestQuota_SilentRestoreThenCrossing(t *testing.T) {
	e := evalFrom(domain.QuotaExceeded, lim(100), 120, lim(140))
	assert.Equal(t, domain.QuotaWarned, e.Counter.State)
	assert.Empty(t, e.Events)
	e = domain.Evaluate(e.Counter, 150, lim(140))
	assert.Equal(t, []domain.QuotaEvent{warn(140, 150), exceed(140, 150)}, e.Events)
	assert.False(t, e.Counter.RestorePending, "exceeded again: nothing to restore")
}

// Usage going down at the same limit (a correction) does not move the state back.
func TestQuota_UsageDownKeepsState(t *testing.T) {
	e := evalFrom(domain.QuotaExceeded, lim(1000), 500, lim(1000))
	assert.Equal(t, domain.QuotaExceeded, e.Counter.State)
	assert.Empty(t, e.Events)
}

// §14.1: downgrade below usage → exceeded for the new limit.
func TestQuota_LoweredBelowUsage(t *testing.T) {
	e := evalFrom(domain.QuotaNone, lim(1000), 600, lim(500))
	assert.Equal(t, domain.QuotaExceeded, e.Counter.State)
	assert.Equal(t, []domain.QuotaEvent{{Type: domain.EventQuotaExceeded, Limit: 500, Used: 600}}, e.Events)

	e = evalFrom(domain.QuotaNone, lim(1000), 450, lim(500))
	assert.Equal(t, domain.QuotaWarned, e.Counter.State)
	assert.Equal(t, []domain.QuotaEvent{{Type: domain.EventQuotaWarning, Limit: 500, Used: 450}}, e.Events)

	e = evalFrom(domain.QuotaExceeded, lim(1000), 1200, lim(800))
	assert.Equal(t, []domain.QuotaEvent{{Type: domain.EventQuotaExceeded, Limit: 800, Used: 1200}}, e.Events, "exceeded again for the new limit")
}

// §8.3 raised: an exceeded counter with headroom becomes restorable, with no warning.
func TestQuota_RaisedRestoresSilently(t *testing.T) {
	e := evalFrom(domain.QuotaExceeded, lim(1000), 1000, lim(2000))
	assert.Equal(t, domain.QuotaNone, e.Counter.State)
	assert.True(t, e.Counter.RestorePending)
	assert.Equal(t, domain.RestoreLimitRaised, e.Counter.RestoreCause)
	assert.Empty(t, e.Events, "the restore is the signal")

	e = evalFrom(domain.QuotaExceeded, lim(1000), 1000, lim(1200))
	assert.Equal(t, domain.QuotaWarned, e.Counter.State, "moves to the band of the new limit")
	assert.True(t, e.Counter.RestorePending)
	assert.Empty(t, e.Events)

	e = evalFrom(domain.QuotaExceeded, lim(1000), 3000, lim(2000))
	assert.Equal(t, domain.QuotaExceeded, e.Counter.State, "still over the raised limit")
	assert.False(t, e.Counter.RestorePending)

	// A later crossing of the raised limit emits as usual.
	next := domain.Evaluate(domain.CounterState{State: domain.QuotaNone, Evaluated: true, EvaluatedLimit: lim(2000)}, 1700, lim(2000))
	assert.Equal(t, domain.EventQuotaWarning, next.Events[0].Type)
}

// §14.1: unlimited token quota → no events; an exceeded counter becomes restorable.
func TestQuota_Unlimited(t *testing.T) {
	e := evalFrom(domain.QuotaNone, nil, 1<<40, nil)
	assert.Equal(t, domain.QuotaNone, e.Counter.State)
	assert.Empty(t, e.Events)

	e = evalFrom(domain.QuotaExceeded, lim(1000), 5000, nil)
	assert.Equal(t, domain.QuotaNone, e.Counter.State)
	assert.True(t, e.Counter.RestorePending)
	assert.Equal(t, domain.RestoreLimitRaised, e.Counter.RestoreCause)
	assert.Nil(t, e.Counter.EvaluatedLimit)
}

func TestQuota_ExactThresholdsAndHugeLimits(t *testing.T) {
	assert.Equal(t, domain.QuotaWarned, evalFrom(domain.QuotaNone, lim(5), 4, lim(5)).Counter.State, "4/5 is exactly 80 %")
	assert.Equal(t, domain.QuotaNone, evalFrom(domain.QuotaNone, lim(5), 3, lim(5)).Counter.State)
	big := int64(1) << 62
	assert.Equal(t, domain.QuotaNone, evalFrom(domain.QuotaNone, lim(big), big/2, lim(big)).Counter.State, "no overflow at 2^62")
	assert.Equal(t, domain.QuotaWarned, evalFrom(domain.QuotaNone, lim(big), big-big/5, lim(big)).Counter.State)
	assert.Equal(t, domain.QuotaExceeded, evalFrom(domain.QuotaNone, lim(0), 0, lim(0)).Counter.State, "a zero limit is exceeded at once")
}

// §8.8: late usage of the ended trial part re-evaluates its counter as
// exceeded; a window_reset restore (for the new window) survives it, a
// limit_raised one does not.
func TestEvaluate_WindowResetRestoreSurvivesLateUsage(t *testing.T) {
	limit := int64(1000)
	prev := domain.CounterState{State: domain.QuotaExceeded, Evaluated: true, EvaluatedLimit: &limit,
		RestorePending: true, RestoreCause: domain.RestoreWindowReset}
	ev := domain.Evaluate(prev, 1003, &limit)
	assert.True(t, ev.Counter.RestorePending)
	assert.Equal(t, domain.RestoreWindowReset, ev.Counter.RestoreCause)

	prev.RestoreCause = domain.RestoreLimitRaised
	ev = domain.Evaluate(prev, 1003, &limit)
	assert.False(t, ev.Counter.RestorePending)
}
