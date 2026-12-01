package eventbus

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/aws/aws-sdk-go-v2/service/glue"
	gluetypes "github.com/aws/aws-sdk-go-v2/service/glue/types"
	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
)

const (
	glueHeaderVersion byte = 0x03
	glueNoCompression byte = 0x00
	glueHeaderSize         = 18
)

// GlueAPI is the part of the Glue client the codec uses.
type GlueAPI interface {
	GetSchemaByDefinition(ctx context.Context, in *glue.GetSchemaByDefinitionInput, opts ...func(*glue.Options)) (*glue.GetSchemaByDefinitionOutput, error)
}

// GlueCodec frames payloads in the Glue Schema Registry wire format when the
// outbox runner publishes (LLD §7.2.1). Each event type's schema version is
// resolved at startup by this binary's own definition, so a payload is
// stamped with the version it was validated against. The Glue schema name is
// the event type (TenantQuotaWarning, …) in the registry usage-events.
type GlueCodec struct {
	versions map[string]string
	mu       sync.RWMutex
}

var _ events.Codec = (*GlueCodec)(nil)

// NewGlueCodec resolves every produced type in registry; it fails fast when
// one is not registered and AVAILABLE.
func NewGlueCodec(ctx context.Context, client GlueAPI, registry string) (*GlueCodec, error) {
	c := &GlueCodec{versions: map[string]string{}}
	for _, name := range EventTypes() {
		def, err := SchemaDefinition(name)
		if err != nil {
			return nil, err
		}
		reg, schema := registry, name
		out, err := client.GetSchemaByDefinition(ctx, &glue.GetSchemaByDefinitionInput{
			SchemaId:         &gluetypes.SchemaId{RegistryName: &reg, SchemaName: &schema},
			SchemaDefinition: &def,
		})
		if err != nil {
			return nil, fmt.Errorf("eventbus: resolve Glue schema %q in %q (register it first): %w", name, registry, err)
		}
		if out.SchemaVersionId == nil {
			return nil, fmt.Errorf("eventbus: Glue schema %q has no version id", name)
		}
		if out.Status != gluetypes.SchemaVersionStatusAvailable {
			return nil, fmt.Errorf("eventbus: Glue schema %q version is %s, not AVAILABLE", name, out.Status)
		}
		c.versions[name] = *out.SchemaVersionId
	}
	return c, nil
}

// Encode prepends the 18-byte Glue header to payload.
func (c *GlueCodec) Encode(_ context.Context, schemaName string, payload json.RawMessage) ([]byte, string, error) {
	c.mu.RLock()
	v, ok := c.versions[schemaName]
	c.mu.RUnlock()
	if !ok {
		return nil, "", fmt.Errorf("%w %q", ErrNoSchema, schemaName)
	}
	id, err := uuid.Parse(v)
	if err != nil {
		return nil, "", fmt.Errorf("eventbus: schema version %q: %w", v, err)
	}
	out := make([]byte, glueHeaderSize+len(payload))
	out[0], out[1] = glueHeaderVersion, glueNoCompression
	copy(out[2:18], id[:])
	copy(out[glueHeaderSize:], payload)
	return out, v, nil
}

// Decode strips the Glue header (used only by tests and tooling here).
func (c *GlueCodec) Decode(_ context.Context, _ string, encoded []byte) (json.RawMessage, error) {
	if len(encoded) < glueHeaderSize || encoded[0] != glueHeaderVersion {
		return nil, fmt.Errorf("eventbus: not a Glue-framed payload")
	}
	return json.RawMessage(encoded[glueHeaderSize:]), nil
}

func uuidV7() string { return uuid.Must(uuid.NewV7()).String() }
