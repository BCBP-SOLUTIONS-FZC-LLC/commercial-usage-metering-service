// Package eventbus is the outbound event bus (LLD §7.2, §7.4): a
// transactional Publisher that writes envelopes into outbox_events in the
// business transaction, schema validation of every produced payload, and the
// Glue codec the outbox runner encodes with when it publishes to SNS.
package eventbus

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

//go:embed schemas/*.json
var schemasFS embed.FS

// SchemaFiles maps each produced event type to its embedded schema file. The
// Glue schema name is the event type itself, in the registry usage-events.
var SchemaFiles = map[string]string{
	domain.EventTypeQuotaWarning:  "tenant_quota_warning.json",
	domain.EventTypeQuotaExceeded: "tenant_quota_exceeded.json",
	domain.EventTypeQuotaRestored: "tenant_quota_restored.json",
	domain.EventTypePeriodClosed:  "usage_period_closed.json",
}

// ErrNoSchema: no schema for an event type. A produced type always has one,
// so the publisher treats this as an error.
var ErrNoSchema = errors.New("eventbus: no schema for event type")

// Validator validates produced payloads against the embedded schemas.
type Validator struct{ schemas map[string]*jsonschema.Schema }

// NewValidator compiles every embedded schema.
func NewValidator() (*Validator, error) {
	c := jsonschema.NewCompiler()
	v := &Validator{schemas: map[string]*jsonschema.Schema{}}
	for eventType, file := range SchemaFiles {
		raw, err := fs.ReadFile(schemasFS, path.Join("schemas", file))
		if err != nil {
			return nil, fmt.Errorf("eventbus: read schema %s: %w", file, err)
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("eventbus: parse schema %s: %w", file, err)
		}
		url := "file:///schemas/" + file
		if err := c.AddResource(url, doc); err != nil {
			return nil, fmt.Errorf("eventbus: add schema %s: %w", file, err)
		}
		s, err := c.Compile(url)
		if err != nil {
			return nil, fmt.Errorf("eventbus: compile schema %s: %w", file, err)
		}
		v.schemas[eventType] = s
	}
	return v, nil
}

// Validate checks payload against the schema of eventType.
func (v *Validator) Validate(eventType string, payload []byte) error {
	s, ok := v.schemas[eventType]
	if !ok {
		return fmt.Errorf("%w %q", ErrNoSchema, eventType)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("eventbus: payload of %s is not JSON: %w", eventType, err)
	}
	if err := s.Validate(doc); err != nil {
		return fmt.Errorf("eventbus: %s payload breaks its schema: %w", eventType, err)
	}
	return nil
}

// SchemaDefinition returns the compact, ASCII-escaped definition of an event
// type's schema, as registered in Glue (GetSchemaByDefinition matches it).
func SchemaDefinition(eventType string) (string, error) {
	file, ok := SchemaFiles[eventType]
	if !ok {
		return "", fmt.Errorf("%w %q", ErrNoSchema, eventType)
	}
	raw, err := fs.ReadFile(schemasFS, path.Join("schemas", file))
	if err != nil {
		return "", err
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return "", fmt.Errorf("eventbus: compact schema %s: %w", file, err)
	}
	return asciiEscape(compact.String()), nil
}

func asciiEscape(s string) string {
	var out strings.Builder
	for _, r := range s {
		switch {
		case r < 0x80:
			out.WriteRune(r)
		case r > 0xFFFF:
			r -= 0x10000
			fmt.Fprintf(&out, "\\u%04x\\u%04x", 0xD800+(r>>10), 0xDC00+(r&0x3FF))
		default:
			fmt.Fprintf(&out, "\\u%04x", r)
		}
	}
	return out.String()
}

// EventTypes returns the produced event types, sorted.
func EventTypes() []string {
	return []string{domain.EventTypePeriodClosed, domain.EventTypeQuotaExceeded, domain.EventTypeQuotaRestored, domain.EventTypeQuotaWarning}
}
