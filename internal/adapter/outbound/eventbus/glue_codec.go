package eventbus

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/glue"
	gluetypes "github.com/aws/aws-sdk-go-v2/service/glue/types"
	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
)

// GlueAPI is the part of the Glue client the registry lookup uses.
type GlueAPI interface {
	GetSchemaByDefinition(ctx context.Context, in *glue.GetSchemaByDefinitionInput, opts ...func(*glue.Options)) (*glue.GetSchemaByDefinitionOutput, error)
}

// glueClient adapts the AWS client to platform-events' SDK-free
// events.GlueClient; the framing itself is platform-events' GlueCodec.
type glueClient struct{ api GlueAPI }

func (g glueClient) SchemaVersionByDefinition(ctx context.Context, registry, schema, definition string) (events.GlueSchemaVersion, error) {
	out, err := g.api.GetSchemaByDefinition(ctx, &glue.GetSchemaByDefinitionInput{
		SchemaId:         &gluetypes.SchemaId{RegistryName: &registry, SchemaName: &schema},
		SchemaDefinition: &definition,
	})
	if err != nil {
		return events.GlueSchemaVersion{}, err
	}
	return events.GlueSchemaVersion{ID: aws.ToString(out.SchemaVersionId), Status: string(out.Status)}, nil
}

// NewGlueCodec frames payloads in the Glue Schema Registry wire format when
// the outbox runner publishes (LLD §7.2.1). Each produced event type's schema
// version is resolved at startup by this binary's own definition, so a
// payload is stamped with the version it was validated against; it fails fast
// when one is not registered and AVAILABLE. The Glue schema name is the event
// type (TenantQuotaWarning, …) in the registry usage-events.
func NewGlueCodec(ctx context.Context, client GlueAPI, registry string) (*events.GlueCodec, error) {
	schemas := map[string]string{}
	for _, name := range EventTypes() {
		def, err := SchemaDefinition(name)
		if err != nil {
			return nil, err
		}
		schemas[name] = def
	}
	c, err := events.NewGlueCodec(ctx, glueClient{api: client}, events.GlueCodecConfig{Registry: registry, Schemas: schemas})
	if err != nil {
		return nil, fmt.Errorf("eventbus: Glue codec for registry %q (register the schemas first): %w", registry, err)
	}
	return c, nil
}

func uuidV7() string { return uuid.Must(uuid.NewV7()).String() }
