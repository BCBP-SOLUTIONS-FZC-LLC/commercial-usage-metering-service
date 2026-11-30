// Package port declares the interfaces the core services depend on:
// repositories, the Entitlements client, the limit renderer, the token-ceiling
// and API-count readers, the event publisher and the audit enqueuer (LLD §3).
//
// It imports only internal/core/domain (LLD §3.2).
package port
