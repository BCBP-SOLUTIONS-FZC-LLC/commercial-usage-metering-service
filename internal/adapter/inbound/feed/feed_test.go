package feed

import (
	"context"
	"encoding/base64"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
)

const record = `{"call_id":"6f9c1b2e-0000-4000-8000-0000000000aa","tenant_id":"aaaaaaaa-0000-4000-8000-000000000001",
 "tokens_in":10,"tokens_out":20,"timestamp":"2026-11-20T11:59:00Z","model_profile":"standard","backend":"b","payer":"tenant"}`

func TestDecode_Formats(t *testing.T) {
	for name, body := range map[string]string{
		"single":   record,
		"records":  `{"records":[` + record + `,` + record + `]}`,
		"array":    `[` + record + `]`,
		"envelope": `{"id":"e","type":"GatewayUsage","source":"ai","data":{"records":[` + record + `]}}`,
		"glue": `{"id":"e","type":"GatewayUsage","source":"ai","tenant_id":"aaaaaaaa-0000-4000-8000-000000000001",` +
			`"dataschema":"glue:x","data":"` + base64.StdEncoding.EncodeToString(append(append([]byte{3, 0}, make([]byte, 16)...), record...)) + `"}`,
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
		`{"records":[{"a":1},{"completion":""}]}`:                                                            domain.RejectContent,
		`{"records":[{"a":1}],"prompt":"x"}`:                                                                 domain.RejectContent,
		`{"call_id":"x","attributes":{"messages":[]}}`:                                                       domain.RejectContent,
		`{"type":"t","source":"s","data":"!!"}`:                                                              domain.RejectDecode,
		`{"type":"t","source":"s","data":"AAAA"}`:                                                            domain.RejectDecode,
		`{"type":"t","source":"s","tenant_id":"bbbbbbbb-0000-4000-8000-000000000002","data":` + record + `}`: domain.RejectInvalid,
	} {
		_, err := Decode([]byte(body))
		assert.Equal(t, want, domain.RejectReasonOf(err), body)
	}
}

type fakeSQS struct {
	mu       sync.Mutex
	batches  [][]sqstypes.Message
	deleted  []string
	failRecv error
	failDel  bool
}

func (f *fakeSQS) ReceiveMessage(ctx context.Context, _ *sqs.ReceiveMessageInput, _ ...func(*sqs.Options)) (*sqs.ReceiveMessageOutput, error) {
	f.mu.Lock()
	if f.failRecv != nil {
		f.mu.Unlock()
		return nil, f.failRecv
	}
	if len(f.batches) == 0 {
		f.mu.Unlock() // long poll without holding the lock
		<-ctx.Done()
		return &sqs.ReceiveMessageOutput{}, ctx.Err()
	}
	b := f.batches[0]
	f.batches = f.batches[1:]
	f.mu.Unlock()
	return &sqs.ReceiveMessageOutput{Messages: b}, nil
}

func (f *fakeSQS) DeleteMessageBatch(_ context.Context, in *sqs.DeleteMessageBatchInput, _ ...func(*sqs.Options)) (*sqs.DeleteMessageBatchOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failDel {
		return nil, errors.New("delete failed")
	}
	for _, e := range in.Entries {
		f.deleted = append(f.deleted, aws.ToString(e.ReceiptHandle))
	}
	return &sqs.DeleteMessageBatchOutput{}, nil
}

func (f *fakeSQS) GetQueueAttributes(context.Context, *sqs.GetQueueAttributesInput, ...func(*sqs.Options)) (*sqs.GetQueueAttributesOutput, error) {
	return &sqs.GetQueueAttributesOutput{}, f.failRecv
}

type fakeDLQ struct {
	reasons []string
	fail    bool
}

func (d *fakeDLQ) SendToDLQ(_ context.Context, _ string, _ []byte, _ map[string]string, reason string) error {
	if d.fail {
		return errors.New("dlq down")
	}
	d.reasons = append(d.reasons, reason)
	return nil
}

type fakeIngest struct {
	got  [][]domain.UsageRecord
	fail bool
}

func (i *fakeIngest) IngestBatch(_ context.Context, r []domain.UsageRecord) (service.IngestResult, error) {
	if i.fail {
		return service.IngestResult{}, errors.New("db down")
	}
	i.got = append(i.got, r)
	return service.IngestResult{Inserted: len(r)}, nil
}

type fakeObs struct {
	rejected []domain.RejectReason
	lag      time.Duration
	failed   int
}

func (o *fakeObs) Rejected(r domain.RejectReason) { o.rejected = append(o.rejected, r) }
func (o *fakeObs) Lag(d time.Duration)            { o.lag = d }
func (o *fakeObs) BatchFailed()                   { o.failed++ }

type nopLog struct{}

func (nopLog) Info(string, map[string]interface{})  {}
func (nopLog) Warn(string, map[string]interface{})  {}
func (nopLog) Error(string, map[string]interface{}) {}

var t0 = time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

func msg(handle, body string, sentAgo time.Duration) sqstypes.Message {
	return sqstypes.Message{MessageId: aws.String(handle), ReceiptHandle: aws.String(handle), Body: aws.String(body),
		Attributes: map[string]string{"SentTimestamp": itoa(t0.Add(-sentAgo).UnixMilli())}}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func newTestConsumer(f *fakeSQS, d *fakeDLQ, i *fakeIngest, o *fakeObs) *Consumer {
	return NewConsumer(Config{QueueURL: "q", Policy: domain.IngestPolicy{MaxFutureSkew: 5 * time.Minute}, Now: func() time.Time { return t0 }, ErrorPause: time.Millisecond},
		f, d, i, o, nopLog{})
}

// Valid messages are ingested as one batch and deleted after commit; a
// rejected one goes to the DLQ and is deleted (LLD §7.4, §8.1).
func TestConsumer_BatchAndRejects(t *testing.T) {
	f := &fakeSQS{batches: [][]sqstypes.Message{{
		msg("m1", record, 3*time.Second),
		msg("m2", `{"records":[`+record+`]}`, time.Second),
		msg("m3", `{"prompt":"x"}`, 0),
		msg("m4", `not json`, 0),
	}}}
	d, i, o := &fakeDLQ{}, &fakeIngest{}, &fakeObs{}
	require.NoError(t, newTestConsumer(f, d, i, o).Poll(context.Background()))
	require.Len(t, i.got, 1, "one transaction for the batch")
	assert.Len(t, i.got[0], 2)
	assert.Equal(t, []string{"content", "decode"}, d.reasons)
	assert.ElementsMatch(t, []string{"m1", "m2", "m3", "m4"}, f.deleted)
	assert.Equal(t, 3*time.Second, o.lag)
}

// A failed batch is not deleted: redelivered. Rejects already in the DLQ are.
func TestConsumer_FailedBatchStaysOnQueue(t *testing.T) {
	f := &fakeSQS{batches: [][]sqstypes.Message{{msg("m1", record, 0), msg("bad", `[]`, 0)}}}
	d, i, o := &fakeDLQ{}, &fakeIngest{fail: true}, &fakeObs{}
	err := newTestConsumer(f, d, i, o).Poll(context.Background())
	assert.ErrorIs(t, err, ErrBatch)
	assert.Equal(t, []string{"bad"}, f.deleted)
	assert.Equal(t, 1, o.failed)
}

// A DLQ failure leaves the message on the queue for redelivery.
func TestConsumer_DLQFailureLeavesMessage(t *testing.T) {
	f := &fakeSQS{batches: [][]sqstypes.Message{{msg("bad", `[]`, 0)}}}
	d := &fakeDLQ{fail: true}
	require.NoError(t, newTestConsumer(f, d, &fakeIngest{}, &fakeObs{}).Poll(context.Background()))
	assert.Empty(t, f.deleted)
}

func TestConsumer_ValidationRejectsFutureRecord(t *testing.T) {
	future := `{"call_id":"6f9c1b2e-0000-4000-8000-0000000000aa","tenant_id":"aaaaaaaa-0000-4000-8000-000000000001",
	 "tokens_in":1,"tokens_out":1,"timestamp":"2026-11-20T13:00:00Z","model_profile":"s","backend":"b"}`
	f := &fakeSQS{batches: [][]sqstypes.Message{{msg("f", future, 0)}}}
	d := &fakeDLQ{}
	require.NoError(t, newTestConsumer(f, d, &fakeIngest{}, &fakeObs{}).Poll(context.Background()))
	assert.Equal(t, []string{"future_time_clamp"}, d.reasons)
}

func TestConsumer_ReceiveErrorAndEmpty(t *testing.T) {
	f := &fakeSQS{failRecv: errors.New("no network")}
	c := newTestConsumer(f, &fakeDLQ{}, &fakeIngest{}, &fakeObs{})
	assert.Error(t, c.Poll(context.Background()))
	assert.Error(t, c.Health(context.Background()))
}

func TestConsumer_DeleteFailureIsTolerated(t *testing.T) {
	f := &fakeSQS{batches: [][]sqstypes.Message{{msg("m1", record, 0)}}, failDel: true}
	i := &fakeIngest{}
	require.NoError(t, newTestConsumer(f, &fakeDLQ{}, i, &fakeObs{}).Poll(context.Background()))
	assert.Len(t, i.got, 1, "committed; redelivery is a no-op by (month, call_id)")
}

func TestConsumer_StartStop(t *testing.T) {
	f := &fakeSQS{batches: [][]sqstypes.Message{{msg("m1", record, 0)}}}
	i := &fakeIngest{}
	c := newTestConsumer(f, &fakeDLQ{}, i, &fakeObs{})
	c.Start(context.Background())
	require.Eventually(t, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.deleted) == 1 }, 2*time.Second, 5*time.Millisecond)
	c.Stop()
	require.NoError(t, c.Health(context.Background()))
	assert.Equal(t, 2, NewConsumer(Config{}, f, nil, nil, nil, nopLog{}).cfg.Workers)
}

func TestSentAtMissing(t *testing.T) {
	assert.True(t, sentAt(sqstypes.Message{}).IsZero())
}
