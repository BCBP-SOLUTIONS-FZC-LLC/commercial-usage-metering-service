package port

import "context"

// Inbox runs a consumed event's effect exactly once per (envelope id,
// consumer) (LLD §7.4, §9.2): the processed_events claim and fn's writes
// commit in one transaction, which fn's context carries. A duplicate skips
// fn and reports true.
type Inbox interface {
	ProcessOnce(ctx context.Context, eventID, eventType string, fn func(ctx context.Context) error) (bool, error)
}
