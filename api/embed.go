// Package api embeds the event contract so the binary serves it
// (GET /asyncapi) without the source tree (LLD §7.5).
package api

import _ "embed"

// AsyncAPISpec is api/asyncapi.yaml, embedded at compile time.
//
//go:embed asyncapi.yaml
var AsyncAPISpec []byte
