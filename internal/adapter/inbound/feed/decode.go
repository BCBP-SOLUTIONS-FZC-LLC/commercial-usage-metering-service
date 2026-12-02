// Package feed is the inbound usage-feed adapter (LLD §7.3.1, §8.1): a
// platform-events batch handler for gateway-usage-q. The consumer (receive,
// Glue decode, envelope parse, DLQ forwarding, deletes, retries) is
// platform-events'; this package validates the AI team's usage records,
// claims the envelope ids in the inbox and hands the records to the ingest
// service in one transaction per receive.
package feed

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

// DecodeEnvelope turns the data of one usage-feed envelope into raw records:
// a single record object, {"records": [...]} or a bare array. A payload that
// names a content field anywhere, at any depth, is rejected (USG-INV-10), and
// every record must belong to the envelope's tenant when it names one.
func DecodeEnvelope(env events.Envelope[json.RawMessage]) ([]domain.RawUsageRecord, error) {
	recs, err := Decode(env.Payload)
	if err != nil {
		return nil, err
	}
	if tenant := strings.TrimSpace(env.TenantID); tenant != "" {
		for i, r := range recs {
			if r.TenantID == nil || !strings.EqualFold(*r.TenantID, tenant) {
				return nil, &domain.RejectError{Reason: domain.RejectInvalid, Detail: fmt.Sprintf("record %d: tenant_id differs from the envelope's", i)}
			}
		}
	}
	return recs, nil
}

// Decode turns an envelope's data into raw records (see DecodeEnvelope).
func Decode(body []byte) ([]domain.RawUsageRecord, error) {
	body = bytes.TrimSpace(body)
	if len(body) == 0 {
		return nil, &domain.RejectError{Reason: domain.RejectDecode, Detail: "empty body"}
	}
	if body[0] == '{' || body[0] == '[' {
		var tree any
		if err := json.Unmarshal(body, &tree); err != nil {
			return nil, decodeErr(err)
		}
		if f, ok := contentField(tree); ok {
			return nil, &domain.RejectError{Reason: domain.RejectContent, Detail: "field " + f}
		}
	}
	var items []json.RawMessage
	switch body[0] {
	case '[':
		if err := json.Unmarshal(body, &items); err != nil {
			return nil, decodeErr(err)
		}
	case '{':
		var probe map[string]json.RawMessage
		if err := json.Unmarshal(body, &probe); err != nil {
			return nil, decodeErr(err)
		}
		if probe["records"] != nil {
			if err := json.Unmarshal(probe["records"], &items); err != nil {
				return nil, decodeErr(err)
			}
		} else {
			items = []json.RawMessage{body}
		}
	default:
		return nil, &domain.RejectError{Reason: domain.RejectDecode, Detail: "not a JSON object or array"}
	}
	if len(items) == 0 {
		return nil, &domain.RejectError{Reason: domain.RejectDecode, Detail: "no record"}
	}
	out := make([]domain.RawUsageRecord, 0, len(items))
	for i, item := range items {
		r, err := decodeRecord(item)
		if err != nil {
			return nil, fmt.Errorf("record %d: %w", i, err)
		}
		out = append(out, r)
	}
	return out, nil
}

type wireRecord struct {
	CallID        *string `json:"call_id"`
	TenantID      *string `json:"tenant_id"`
	TokensIn      *int64  `json:"tokens_in"`
	TokensOut     *int64  `json:"tokens_out"`
	Timestamp     *string `json:"timestamp"`
	ModelProfile  *string `json:"model_profile"`
	Backend       *string `json:"backend"`
	TaskClass     *string `json:"task_class"`
	Payer         *string `json:"payer"`
	Capability    *string `json:"capability"`
	CorrelationID *string `json:"correlation_id"`
	Residency     *string `json:"residency"`
}

func decodeRecord(raw json.RawMessage) (domain.RawUsageRecord, error) {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		return domain.RawUsageRecord{}, decodeErr(err)
	}
	for k := range keys {
		for _, banned := range domain.ContentFields {
			if strings.EqualFold(k, banned) {
				return domain.RawUsageRecord{}, &domain.RejectError{Reason: domain.RejectContent, Detail: "field " + banned}
			}
		}
	}
	var w wireRecord
	if err := json.Unmarshal(raw, &w); err != nil {
		return domain.RawUsageRecord{}, &domain.RejectError{Reason: domain.RejectInvalid, Detail: err.Error()}
	}
	return domain.RawUsageRecord{
		CallID: w.CallID, TenantID: w.TenantID, TokensIn: w.TokensIn, TokensOut: w.TokensOut,
		Timestamp: w.Timestamp, ModelProfile: w.ModelProfile, Backend: w.Backend, TaskClass: w.TaskClass,
		Payer: w.Payer, Capability: w.Capability, CorrelationID: w.CorrelationID, Residency: w.Residency,
	}, nil
}

// contentField walks any JSON value for a key named like a content field.
func contentField(v any) (string, bool) {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			for _, banned := range domain.ContentFields {
				if strings.EqualFold(k, banned) {
					return banned, true
				}
			}
			if f, ok := contentField(child); ok {
				return f, true
			}
		}
	case []any:
		for _, child := range t {
			if f, ok := contentField(child); ok {
				return f, true
			}
		}
	}
	return "", false
}

func decodeErr(err error) error {
	return &domain.RejectError{Reason: domain.RejectDecode, Detail: err.Error()}
}
