// Package feed is the inbound usage-feed adapter (LLD §7.3.1, §8.1): it
// receives the AI team's usage records from gateway-usage-q in batches,
// decodes and validates them, hands a batch to the ingest service, and deletes
// the messages only after the batch committed.
//
// The feed is not consumed as a platform-events stream (its format is open
// with the AI team, UM-OQ-12), and a batch is one transaction (LLD §8.1,
// §21), so this adapter runs its own SQS receive loop. It is the one place
// outside cmd/* that uses the SQS SDK; rejected messages go to the DLQ through
// platform-events' DLQ publisher.
package feed

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

// Decode turns one message body into raw records. It accepts the formats
// LLD §7.3.1 allows while the feed contract is open (UM-OQ-12): a single
// record object, {"records": [...]}, a bare array, and a platform-events
// envelope whose data is any of those, plain or Glue-framed (HLD §9.3). A
// body that names a content field anywhere, at any depth, is rejected
// (USG-INV-10).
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
		switch {
		case probe["records"] != nil:
			if err := json.Unmarshal(probe["records"], &items); err != nil {
				return nil, decodeErr(err)
			}
		case probe["data"] != nil && probe["type"] != nil && probe["source"] != nil:
			return decodeEnvelope(probe) // a platform-events envelope around the feed
		default:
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

// glueHeaderLen is the Glue wire header: version 0x03, compression 0x00 and
// the 16-byte schema version id (platform-events GlueDecodeCodec).
const glueHeaderLen = 18

// decodeEnvelope unwraps a platform-events envelope. Its data is either the
// feed JSON itself or, with a codec, a base64 string of the Glue-framed JSON.
// Every record must belong to the envelope's tenant when it names one.
func decodeEnvelope(env map[string]json.RawMessage) ([]domain.RawUsageRecord, error) {
	data := bytes.TrimSpace(env["data"])
	if len(data) > 0 && data[0] == '"' {
		var b64 string
		if err := json.Unmarshal(data, &b64); err != nil {
			return nil, decodeErr(err)
		}
		framed, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return nil, &domain.RejectError{Reason: domain.RejectDecode, Detail: "envelope data is not base64"}
		}
		if len(framed) < glueHeaderLen || framed[0] != 0x03 || framed[1] != 0x00 {
			return nil, &domain.RejectError{Reason: domain.RejectDecode, Detail: "envelope data is not Glue-framed JSON"}
		}
		data = framed[glueHeaderLen:]
	}
	recs, err := Decode(data)
	if err != nil {
		return nil, err
	}
	var tenant string
	if raw := env["tenant_id"]; raw != nil {
		_ = json.Unmarshal(raw, &tenant)
	}
	if tenant != "" {
		for i, r := range recs {
			if r.TenantID == nil || !strings.EqualFold(*r.TenantID, tenant) {
				return nil, &domain.RejectError{Reason: domain.RejectInvalid, Detail: fmt.Sprintf("record %d: tenant_id differs from the envelope's", i)}
			}
		}
	}
	return recs, nil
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
