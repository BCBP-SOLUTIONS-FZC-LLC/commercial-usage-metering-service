package feed

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
)

const record = `{"call_id":"6f9c1b2e-0000-4000-8000-0000000000aa","tenant_id":"aaaaaaaa-0000-4000-8000-000000000001",
 "tokens_in":10,"tokens_out":20,"timestamp":"2026-11-20T11:59:00Z","model_profile":"standard","backend":"b","payer":"tenant"}`

func TestDecode_Formats(t *testing.T) {
	for name, body := range map[string]string{
		"single":  record,
		"records": `{"records":[` + record + `,` + record + `]}`,
		"array":   `[` + record + `]`,
	} {
		raws, err := Decode([]byte(body))
		require.NoError(t, err, name)
		require.NotEmpty(t, raws, name)
		assert.Equal(t, "standard", *raws[0].ModelProfile, name)
	}
}

func TestDecode_Rejections(t *testing.T) {
	for body, want := range map[string]domain.RejectReason{
		``:                                  domain.RejectDecode,
		`"text"`:                            domain.RejectDecode,
		`{`:                                 domain.RejectDecode,
		`[`:                                 domain.RejectDecode,
		`[]`:                                domain.RejectDecode,
		`{"records":"x"}`:                   domain.RejectDecode,
		`{"records":[1]}`:                   domain.RejectDecode,
		`{"tokens_in":"ten"}`:               domain.RejectInvalid,
		`{"call_id":"x","prompt":"secret"}`: domain.RejectContent,
		`{"records":[{"Messages":[]}]}`:     domain.RejectContent,
		`{"records":[{"a":1},{"completion":""}]}`:      domain.RejectContent,
		`{"records":[{"a":1}],"prompt":"x"}`:           domain.RejectContent,
		`{"call_id":"x","attributes":{"messages":[]}}`: domain.RejectContent,
	} {
		_, err := Decode([]byte(body))
		assert.Equal(t, want, domain.RejectReasonOf(err), body)
	}
}

// Every record must belong to the envelope's tenant when it names one.
func TestDecodeEnvelope_TenantMustMatch(t *testing.T) {
	env := events.Envelope[json.RawMessage]{TenantID: "bbbbbbbb-0000-4000-8000-000000000002", Payload: json.RawMessage(record)}
	_, err := DecodeEnvelope(env)
	assert.Equal(t, domain.RejectInvalid, domain.RejectReasonOf(err))
	env.TenantID = "AAAAAAAA-0000-4000-8000-000000000001"
	raws, err := DecodeEnvelope(env)
	require.NoError(t, err)
	assert.Len(t, raws, 1)
	env.TenantID = ""
	_, err = DecodeEnvelope(env)
	assert.NoError(t, err, "an envelope without a tenant is not checked")
}

// fakeInbox claims ids in memory: seen ids are duplicates; badIDs are not
// UUIDs; fail is a database error.
type fakeInbox struct {
	seen  map[string]bool
	bad   map[string]bool
	fail  error
	calls int
}

func (f *fakeInbox) ProcessBatchOnce(ctx context.Context, evs []port.InboxEvent, fn func(context.Context, []int) error) error {
	f.calls++
	var invalid []int
	for i, e := range evs {
		if f.bad[e.ID] {
			invalid = append(invalid, i)
		}
	}
	if len(invalid) > 0 {
		return &port.InvalidEventIDsError{Indexes: invalid}
	}
	if f.fail != nil {
		return f.fail
	}
	if f.seen == nil {
		f.seen = map[string]bool{}
	}
	var fresh []int
	for i, e := range evs {
		if !f.seen[e.ID] {
			f.seen[e.ID] = true
			fresh = append(fresh, i)
		}
	}
	if len(fresh) == 0 {
		return nil
	}
	if err := fn(ctx, fresh); err != nil {
		for _, i := range fresh { // the transaction rolls back: no claim survives
			delete(f.seen, evs[i].ID)
		}
		return err
	}
	return nil
}

type fakeIngest struct {
	got    [][]domain.UsageRecord
	fail   bool
	failIf func([]domain.UsageRecord) bool // a poison record
}

func (i *fakeIngest) IngestBatch(_ context.Context, r []domain.UsageRecord) (service.IngestResult, error) {
	if i.fail || (i.failIf != nil && i.failIf(r)) {
		return service.IngestResult{}, errors.New("db down")
	}
	i.got = append(i.got, r)
	return service.IngestResult{Inserted: len(r)}, nil
}

type fakeObs struct {
	rejected []domain.RejectReason
	lags     []time.Duration
	failed   int
}

func (o *fakeObs) Rejected(r domain.RejectReason) { o.rejected = append(o.rejected, r) }
func (o *fakeObs) Lag(d time.Duration)            { o.lags = append(o.lags, d) }
func (o *fakeObs) BatchFailed()                   { o.failed++ }

type nopLog struct{}

func (nopLog) Info(string, map[string]interface{})  {}
func (nopLog) Warn(string, map[string]interface{})  {}
func (nopLog) Error(string, map[string]interface{}) {}

var t0 = time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

func item(id, payload string) events.BatchItem {
	return events.BatchItem{
		Envelope: events.Envelope[json.RawMessage]{ID: id, Type: "ModelCallCompleted", Payload: json.RawMessage(payload)},
		Source:   events.SourceMessage{MessageID: "sqs-" + id},
	}
}

const (
	id1 = "11111111-0000-4000-8000-000000000001"
	id2 = "11111111-0000-4000-8000-000000000002"
	id3 = "11111111-0000-4000-8000-000000000003"
	id4 = "11111111-0000-4000-8000-000000000004"
)

func newHandler(in *fakeInbox, i *fakeIngest, o *fakeObs) *Handler {
	return NewHandler(Config{Policy: domain.IngestPolicy{MaxFutureSkew: 5 * time.Minute}, Now: func() time.Time { return t0 }}, in, i, o, nopLog{})
}

func outcomes(rs []events.BatchResult) []events.BatchOutcome {
	out := make([]events.BatchOutcome, len(rs))
	for i, r := range rs {
		out[i] = r.Outcome
	}
	return out
}

// Valid envelopes are claimed and ingested as one batch (one transaction) and
// acknowledged; a rejected one is dead-lettered and never holds the others back.
func TestHandleBatch_BatchAndRejects(t *testing.T) {
	in, ing, o := &fakeInbox{}, &fakeIngest{}, &fakeObs{}
	rs, err := newHandler(in, ing, o).HandleBatch(context.Background(), []events.BatchItem{
		item(id1, record),
		item(id2, `{"records":[`+record+`]}`),
		item(id3, `{"prompt":"x"}`),
		item(id4, `not json`),
	})
	require.NoError(t, err)
	assert.Equal(t, []events.BatchOutcome{events.BatchOutcomeAck, events.BatchOutcomeAck, events.BatchOutcomeDeadLetter, events.BatchOutcomeDeadLetter}, outcomes(rs))
	assert.Equal(t, "content", rs[2].Reason)
	assert.Equal(t, "decode", rs[3].Reason)
	require.Len(t, ing.got, 1, "one transaction for the batch")
	assert.Len(t, ing.got[0], 2)
	assert.Equal(t, []domain.RejectReason{domain.RejectContent, domain.RejectDecode}, o.rejected)
}

// A redelivered envelope is a duplicate: acknowledged, not counted twice.
func TestHandleBatch_DuplicateEnvelopeNotCounted(t *testing.T) {
	in, ing := &fakeInbox{}, &fakeIngest{}
	h := newHandler(in, ing, &fakeObs{})
	_, err := h.HandleBatch(context.Background(), []events.BatchItem{item(id1, record)})
	require.NoError(t, err)
	rs, err := h.HandleBatch(context.Background(), []events.BatchItem{item(id1, record), item(id2, record)})
	require.NoError(t, err)
	assert.Equal(t, []events.BatchOutcome{events.BatchOutcomeAck, events.BatchOutcomeAck}, outcomes(rs))
	require.Len(t, ing.got, 2)
	assert.Len(t, ing.got[1], 1, "only the unseen envelope's record")
}

// A failed batch is retried whole; the rejects already settled stay settled.
func TestHandleBatch_FailedBatchIsRetried(t *testing.T) {
	in, ing, o := &fakeInbox{}, &fakeIngest{fail: true}, &fakeObs{}
	rs, err := newHandler(in, ing, o).HandleBatch(context.Background(), []events.BatchItem{item(id1, record), item(id2, `[]`)})
	require.NoError(t, err)
	assert.Equal(t, []events.BatchOutcome{events.BatchOutcomeRetry, events.BatchOutcomeDeadLetter}, outcomes(rs))
	assert.ErrorIs(t, rs[0].Err, ErrBatch)
	assert.Equal(t, 1, o.failed)

	in2 := &fakeInbox{fail: errors.New("claim failed")}
	rs, err = newHandler(in2, &fakeIngest{}, &fakeObs{}).HandleBatch(context.Background(), []events.BatchItem{item(id1, record)})
	require.NoError(t, err)
	assert.Equal(t, []events.BatchOutcome{events.BatchOutcomeRetry}, outcomes(rs))
}

// An envelope id that is not a UUID cannot be claimed: it is dead-lettered
// and the rest of the batch is counted.
func TestHandleBatch_InvalidEventIDDeadLettered(t *testing.T) {
	in, ing := &fakeInbox{bad: map[string]bool{"not-a-uuid": true}}, &fakeIngest{}
	rs, err := newHandler(in, ing, &fakeObs{}).HandleBatch(context.Background(), []events.BatchItem{
		item(id1, record), item("not-a-uuid", record), item(id2, record)})
	require.NoError(t, err)
	assert.Equal(t, []events.BatchOutcome{events.BatchOutcomeAck, events.BatchOutcomeDeadLetter, events.BatchOutcomeAck}, outcomes(rs))
	assert.Equal(t, "invalid", rs[1].Reason)
	require.Len(t, ing.got, 1)
	assert.Len(t, ing.got[0], 2)
	assert.Equal(t, 2, in.calls, "the second claim is without the bad id")
}

func TestHandleBatch_ValidationRejectsFutureRecord(t *testing.T) {
	future := `{"call_id":"6f9c1b2e-0000-4000-8000-0000000000aa","tenant_id":"aaaaaaaa-0000-4000-8000-000000000001",
	 "tokens_in":1,"tokens_out":1,"timestamp":"2026-11-20T13:00:00Z","model_profile":"s","backend":"b"}`
	rs, err := newHandler(&fakeInbox{}, &fakeIngest{}, &fakeObs{}).HandleBatch(context.Background(), []events.BatchItem{item(id1, future)})
	require.NoError(t, err)
	assert.Equal(t, events.BatchOutcomeDeadLetter, rs[0].Outcome)
	assert.Equal(t, "future_time_clamp", rs[0].Reason)
}

// An empty receive is the drained signal; a failed receive records nothing.
func TestPollObserver(t *testing.T) {
	o := &fakeObs{}
	h := newHandler(&fakeInbox{}, &fakeIngest{}, o)
	h.PollObserver(0, time.Time{}, nil)
	h.PollObserver(3, t0.Add(-4*time.Second), nil)
	h.PollObserver(0, time.Time{}, errors.New("no network"))
	h.PollObserver(1, t0.Add(time.Minute), nil) // clock skew: never negative
	assert.Equal(t, []time.Duration{0, 4 * time.Second, 0}, o.lags)
}

func TestNewHandler_DefaultsClock(t *testing.T) {
	assert.NotNil(t, NewHandler(Config{}, &fakeInbox{}, &fakeIngest{}, &fakeObs{}, nopLog{}).cfg.Now)
}

// The AI team's forwarder message (captured from their raw-delivery queue,
// 2 Dec 2026, docs/contract-findings/…-reply-to-commercial-usage-feed-envelope):
// parsed as platform-events parses a received body, decoded, and validated.
// It carries a top-level correlation_id and two data fields the decoder does
// not read (usage_reported); neither may reject the message.
func TestForwarderMessage_IsAccepted(t *testing.T) {
	body, err := os.ReadFile("testdata/forwarder_message.json")
	require.NoError(t, err)
	var env events.Envelope[json.RawMessage]
	require.NoError(t, json.Unmarshal(body, &env))
	assert.Equal(t, "ModelCallCompleted", env.Type)
	assert.Equal(t, "corr-77", env.CorrelationID)

	raws, err := DecodeEnvelope(env)
	require.NoError(t, err)
	require.Len(t, raws, 1)
	policy := domain.IngestPolicy{MaxFutureSkew: 5 * time.Minute}
	rec, err := policy.Validate(raws[0], time.Date(2026, 12, 2, 15, 12, 0, 0, time.UTC))
	require.NoError(t, err)
	assert.Equal(t, "model-X-1.2:Q", rec.Backend)
	assert.Equal(t, int64(3), rec.TokensIn)
	assert.Equal(t, int64(5), rec.TokensOut)

	// The envelope id is a UUID, as the inbox needs.
	_, err = uuid.Parse(env.ID)
	assert.NoError(t, err)
	// The whole batch path accepts it.
	ing := &fakeIngest{}
	h := NewHandler(Config{Policy: policy, Now: func() time.Time { return time.Date(2026, 12, 2, 15, 12, 0, 0, time.UTC) }},
		&fakeInbox{}, ing, &fakeObs{}, nopLog{})
	rs, err := h.HandleBatch(context.Background(),
		[]events.BatchItem{{Envelope: env, Source: events.SourceMessage{MessageID: "m"}}})
	require.NoError(t, err)
	assert.Equal(t, events.BatchOutcomeAck, rs[0].Outcome)
	require.Len(t, ing.got, 1)
}

// A poison message that fails on its own must not drag its neighbours into
// the retry: the others are acknowledged, only it is retried.
func TestHandleBatch_PoisonMessageIsIsolated(t *testing.T) {
	poison := strings.Replace(record, "6f9c1b2e-0000-4000-8000-0000000000aa", "6f9c1b2e-0000-4000-8000-0000000000bb", 1)
	in := &fakeInbox{}
	ing := &fakeIngest{failIf: func(rs []domain.UsageRecord) bool {
		for _, r := range rs {
			if r.CallID == "6f9c1b2e-0000-4000-8000-0000000000bb" {
				return true
			}
		}
		return false
	}}
	o := &fakeObs{}
	rs, err := newHandler(in, ing, o).HandleBatch(context.Background(), []events.BatchItem{
		item(id1, record), item(id2, poison), item(id3, record)})
	require.NoError(t, err)
	assert.Equal(t, []events.BatchOutcome{events.BatchOutcomeAck, events.BatchOutcomeRetry, events.BatchOutcomeAck}, outcomes(rs))
	assert.ErrorIs(t, rs[1].Err, ErrBatch)
	assert.Equal(t, 1, o.failed)
	assert.Len(t, ing.got, 2, "the two good messages were each counted")
}
