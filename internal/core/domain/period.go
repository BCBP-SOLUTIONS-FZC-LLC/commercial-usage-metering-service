package domain

import (
	"fmt"
	"time"
)

// PeriodKind is the kind of a quota period (LLD §4.1).
type PeriodKind string

// Period kinds.
const (
	PeriodMonthly         PeriodKind = "monthly"
	PeriodConversionSplit PeriodKind = "conversion_split" // §8.8
)

// PeriodStatus is a period's close state (UP-3).
type PeriodStatus string

// Period statuses.
const (
	PeriodOpen    PeriodStatus = "open"
	PeriodClosing PeriodStatus = "closing"
	PeriodClosed  PeriodStatus = "closed"
)

// Period is one quota period of one tenant: [Start, End), UTC.
type Period struct {
	Start time.Time
	End   time.Time
	Kind  PeriodKind
}

// MonthStart is the first instant of t's calendar month in UTC (CD-12).
func MonthStart(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// MonthlyPeriodFor is the calendar-month period that contains t (UP-2: it
// ends at the next 1st 00:00 UTC).
func MonthlyPeriodFor(t time.Time) Period {
	start := MonthStart(t)
	return Period{Start: start, End: start.AddDate(0, 1, 0), Kind: PeriodMonthly}
}

// DBTime is t in UTC at microsecond precision, as Postgres timestamptz
// stores it. Every moment that is stored and later re-read, or that feeds a
// request id, goes through it, so the value in memory and the value read back
// are the same (USG-INV-8, §8.8).
func DBTime(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

// ConversionSplit is the paid part of a month after a trial converts at
// convertedAt (§8.8, P-6): from the conversion moment, at microsecond
// precision, to the next 1st.
func ConversionSplit(convertedAt time.Time) Period {
	at := DBTime(convertedAt)
	return Period{Start: at, End: MonthStart(at).AddDate(0, 1, 0), Kind: PeriodConversionSplit}
}

// Month is the period's calendar month (the partition and report key).
func (p Period) Month() time.Time { return MonthStart(p.Start) }

// Contains reports whether t falls in [Start, End).
func (p Period) Contains(t time.Time) bool { return !t.Before(p.Start) && t.Before(p.End) }

// NextStatus checks a period status transition: open → closing → closed, and
// closing is resumable (closing → closing). A closed period is re-closed as a
// new revision of its totals, not by changing its status back (§9.4).
func NextStatus(from, to PeriodStatus) error {
	switch {
	case from == PeriodOpen && to == PeriodClosing,
		from == PeriodClosing && to == PeriodClosing,
		from == PeriodClosing && to == PeriodClosed:
		return nil
	}
	return fmt.Errorf("%w: %s → %s", ErrInvalidTransition, from, to)
}

// MeteringState is a tenant's state here (LLD §4.1, §8.9).
type MeteringState string

// Metering states. offboarded is terminal (TM-2).
const (
	MeteringActive     MeteringState = "active"
	MeteringSuspended  MeteringState = "suspended"
	MeteringOffboarded MeteringState = "offboarded"
)
