package port

import "context"

// Inbox runs a consumed event's effect exactly once per (envelope id,
// consumer) (LLD §7.4, §9.2): the processed_events claim and fn's writes
// commit in one transaction, which fn's context carries. A duplicate skips
// fn and reports true.
type Inbox interface {
	ProcessOnce(ctx context.Context, eventID, eventType string, fn func(ctx context.Context) error) (bool, error)
}

// InboxEvent identifies one consumed event for BatchInbox.
type InboxEvent struct{ ID, Type string }

// InvalidEventIDsError is returned by BatchInbox when some event ids are not
// valid inbox keys (not UUIDs). Indexes are positions in the call's events;
// nothing was claimed, so the caller dead-letters those and tries again with
// the rest.
type InvalidEventIDsError struct{ Indexes []int }

func (e *InvalidEventIDsError) Error() string { return "inbox: invalid event ids" }

// BatchInbox is Inbox for a whole receive: it claims every event id of evs
// in one statement and calls fn once with the positions (in evs) of the events
// not seen before. The claims and fn's writes commit in one transaction,
// which fn's context carries. Duplicates are left out of fresh and need no
// handling (the caller acknowledges them with the rest). fn is not called
// when every event is a duplicate.
type BatchInbox interface {
	ProcessBatchOnce(ctx context.Context, evs []InboxEvent, fn func(ctx context.Context, fresh []int) error) error
}
