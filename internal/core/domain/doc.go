// Package domain holds the Usage & Metering domain model (LLD §3, §4, §8):
// periods, resources, quota states and their evaluation, the add-on
// accounting of §8.5, settlements and their deterministic request ids, and
// the effective limits read from Entitlements.
//
// It imports only the standard library (LLD §3.2; enforced by arch-lint).
package domain
