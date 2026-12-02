package eventbus

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/glue"
	gluetypes "github.com/aws/aws-sdk-go-v2/service/glue/types"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

func validPayloads() map[string]any {
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	tenant := "aaaaaaaa-0000-4000-8000-000000000001"
	q := domain.QuotaThresholdPayload{TenantID: tenant, Resource: domain.ResourceLLMTokens, Used: 800, Limit: 1000,
		ThresholdPct: 80, PeriodStart: start, PeriodEnd: start.AddDate(0, 1, 0), PlanCode: "pro"}
	return map[string]any{
		domain.EventTypeQuotaWarning:  q,
		domain.EventTypeQuotaExceeded: q,
		domain.EventTypeQuotaRestored: map[string]any{"tenant_id": tenant, "resource": "llm_tokens", "limit": 2000, "period_start": start, "cause": "limit_raised", "entitlement_version": 44, "detail": nil},
		domain.EventTypePeriodClosed: map[string]any{"tenant_id": tenant, "period_start": start, "period_end": start.AddDate(0, 1, 0),
			"tokens_total": 1, "api_requests_total": 2, "addon_consumed": 0, "limits": map[string]any{"llm_token_quota_monthly": nil}, "revision": 1},
	}
}

func TestValidator_AllProducedTypes(t *testing.T) {
	v, err := NewValidator()
	require.NoError(t, err)
	for typ, p := range validPayloads() {
		b, _ := json.Marshal(p)
		assert.NoError(t, v.Validate(typ, b), typ)
	}
	assert.ErrorIs(t, v.Validate("Unknown", []byte(`{}`)), ErrNoSchema)
	assert.Error(t, v.Validate(domain.EventTypeQuotaWarning, []byte(`{"tenant_id":"x"}`)), "missing fields / bad uuid")
	assert.Error(t, v.Validate(domain.EventTypeQuotaWarning, []byte(`not json`)))
	assert.Error(t, v.Validate(domain.EventTypeQuotaRestored, []byte(`{"tenant_id":"aaaaaaaa-0000-4000-8000-000000000001","resource":"llm_tokens","cause":"reborn"}`)), "cause enum")
	assert.Len(t, EventTypes(), len(SchemaFiles))
}

func TestPublisher_NeedsATransaction(t *testing.T) {
	v, _ := NewValidator()
	p := NewPublisher(v, "ingest", nil)
	err := p.Enqueue(context.Background(), uuid.NewString(), domain.Event{Type: domain.EventTypeQuotaWarning, Payload: validPayloads()[domain.EventTypeQuotaWarning]})
	assert.ErrorIs(t, err, ErrNoTx)
}

func TestSchemaDefinition(t *testing.T) {
	def, err := SchemaDefinition(domain.EventTypeQuotaWarning)
	require.NoError(t, err)
	assert.NotContains(t, def, "\n", "compact")
	assert.True(t, json.Valid([]byte(def)))
	_, err = SchemaDefinition("Nope")
	assert.ErrorIs(t, err, ErrNoSchema)
	bs := string(rune(92)) // a backslash
	assert.Equal(t, "a"+bs+"u00e9"+bs+"ud83d"+bs+"ude00", asciiEscape("a"+string(rune(0xe9))+string(rune(0x1f600))))
}

type fakeGlue struct {
	status gluetypes.SchemaVersionStatus
	fail   bool
	seen   []string
}

func (g *fakeGlue) GetSchemaByDefinition(_ context.Context, in *glue.GetSchemaByDefinitionInput, _ ...func(*glue.Options)) (*glue.GetSchemaByDefinitionOutput, error) {
	if g.fail {
		return nil, errors.New("EntityNotFoundException")
	}
	g.seen = append(g.seen, *in.SchemaId.RegistryName+"/"+*in.SchemaId.SchemaName)
	id := uuid.NewSHA1(uuid.NameSpaceOID, []byte(*in.SchemaId.SchemaName)).String()
	return &glue.GetSchemaByDefinitionOutput{SchemaVersionId: &id, Status: g.status}, nil
}

func TestGlueCodec(t *testing.T) {
	g := &fakeGlue{status: gluetypes.SchemaVersionStatusAvailable}
	c, err := NewGlueCodec(context.Background(), g, "usage-events")
	require.NoError(t, err)
	assert.Contains(t, g.seen, "usage-events/TenantQuotaWarning", "the Glue schema name is the event type")

	out, version, err := c.Encode(context.Background(), domain.EventTypeQuotaWarning, json.RawMessage(`{"a":1}`))
	require.NoError(t, err)
	assert.Equal(t, byte(0x03), out[0])
	assert.Equal(t, version, uuid.UUID(out[2:18]).String())
	back, err := c.Decode(context.Background(), "", out)
	require.NoError(t, err)
	assert.JSONEq(t, `{"a":1}`, string(back))
	_, err = c.Decode(context.Background(), "", []byte("x"))
	assert.Error(t, err)
	_, _, err = c.Encode(context.Background(), "Unknown", nil)
	assert.ErrorIs(t, err, events.ErrGlueNoSchema)

	_, err = NewGlueCodec(context.Background(), &fakeGlue{fail: true}, "usage-events")
	assert.Error(t, err, "not registered: fail fast")
	_, err = NewGlueCodec(context.Background(), &fakeGlue{status: gluetypes.SchemaVersionStatusPending}, "usage-events")
	assert.Error(t, err, "not AVAILABLE")
}

func TestIDs(t *testing.T) {
	id, err := uuid.Parse(IDs{}.NewEventID())
	require.NoError(t, err)
	assert.Equal(t, uuid.Version(7), id.Version())
}
