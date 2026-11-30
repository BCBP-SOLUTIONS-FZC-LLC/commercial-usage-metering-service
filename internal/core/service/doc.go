// Package service holds the use cases: ingest, quota evaluation, limit sync and
// the ceiling read-back, period close, settlement, lifecycle, queries,
// reconciliation, corrections and reports (LLD §3, §8).
//
// It imports only internal/core/domain and internal/core/port (LLD §3.2).
package service
