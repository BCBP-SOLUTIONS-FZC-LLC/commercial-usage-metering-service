package postgres

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-audit/pkg/audit"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-audit/pkg/auditoutbox"
	auditconfig "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-audit/pkg/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// AuditEnqueuer implements port.AuditEnqueuer: it writes AL-5 entries into
// pending_audit_entries inside the caller's transaction (platform-audit's
// outbox), so an entry commits with the change it records (LLD §7.5).
type AuditEnqueuer struct {
	q *auditoutbox.Enqueuer
}

var _ port.AuditEnqueuer = (*AuditEnqueuer)(nil)

// NewAuditEnqueuer wraps q (built in main from AUDIT_*).
func NewAuditEnqueuer(q *auditoutbox.Enqueuer) *AuditEnqueuer {
	return &AuditEnqueuer{q: q}
}

// Enqueue writes e in the transaction RunInTx put in ctx. An invalid entry is
// logged and skipped by the library (PA-INV-1); only the database fails it.
func (a *AuditEnqueuer) Enqueue(ctx context.Context, e domain.AuditEntry) error {
	tx, err := txOf(ctx)
	if err != nil {
		return err
	}
	entry, err := toAuditEntry(e)
	if err != nil {
		return err
	}
	return a.q.Enqueue(ctx, tx, entry, a.q.NewKeyStrict(append([]string{e.SourceEventType}, e.KeyParts...)...))
}

func toAuditEntry(e domain.AuditEntry) (audit.Entry, error) {
	tenant, err := uuid.Parse(e.TenantID)
	if err != nil {
		return audit.Entry{}, fmt.Errorf("audit tenant_id: %w", err)
	}
	actor := audit.CommercialSystemActor()
	if e.ActorUser != "" {
		sub, err := uuid.Parse(e.ActorUser)
		if err != nil {
			return audit.Entry{}, fmt.Errorf("audit actor: %w", err)
		}
		actor = audit.UserActor(sub)
	}
	out := audit.Entry{
		TenantID: tenant, EntryType: e.EntryType, Action: e.Action, Actor: actor,
		OccurredAt: e.OccurredAt.UTC(), SourceEventType: e.SourceEventType,
	}
	if e.TargetType != "" {
		out.Target = &audit.Target{Type: e.TargetType, ID: e.TargetID}
	}
	if len(e.Metadata) > 0 {
		if out.Metadata, err = audit.Metadata(e.Metadata); err != nil {
			return audit.Entry{}, err
		}
	}
	return out, nil
}

// Audit defaults from LLD §12 when the variables are unset.
var auditDefaults = map[string]string{
	"AUDIT_SOURCE_SERVICE": "commercial-usage-metering",
	"AUDIT_CALLER_DOMAIN":  "commercial",
}

// AuditSetup is platform-audit wired from AUDIT_* (LLD §10.6, §12).
type AuditSetup struct {
	Enqueuer *AuditEnqueuer
	raw      *auditoutbox.Enqueuer
	cfg      auditconfig.Config
}

// NewAuditFromEnv reads AUDIT_* (with the LLD defaults for the source
// service and caller domain), checks that pool's role may enqueue, and
// builds the enqueuer.
func NewAuditFromEnv(ctx context.Context, pool *pgcommon.Pool, log Log) (AuditSetup, error) {
	cfg, err := auditconfig.FromLookup("", func(k string) (string, bool) {
		if v, ok := os.LookupEnv(k); ok && strings.TrimSpace(v) != "" {
			return v, true
		}
		v, ok := auditDefaults[k]
		return v, ok
	})
	if err != nil {
		return AuditSetup{}, err
	}
	if err := auditoutbox.CheckEnqueueAccess(ctx, pool); err != nil {
		return AuditSetup{}, fmt.Errorf("audit enqueue access: %w", err)
	}
	q, err := auditoutbox.NewEnqueuer(cfg.EnqueueConfig(log))
	if err != nil {
		return AuditSetup{}, err
	}
	return AuditSetup{Enqueuer: NewAuditEnqueuer(q), raw: q, cfg: cfg}, nil
}

// NewRunner builds the drainer on the sysPool (it must see every tenant's
// rows). Without AUDIT_LOG_BASE_URL delivery is off and the backlog is still
// reported.
func (a AuditSetup) NewRunner(sysPool *pgcommon.Pool, log Log) (*auditoutbox.Runner, error) {
	client, err := a.cfg.NewClient(log)
	if err != nil {
		return nil, err
	}
	return auditoutbox.NewRunner(a.cfg.RunnerConfig(sysPool, client, a.raw, log))
}

// Probe is the AL-5 go-live check (LLD §10.6, §13.4): it asks Audit Log,
// without writing anything, whether this caller is admitted. A refusal does not
// stop the process: entries wait in pending_audit_entries until the admission
// is deployed (nothing is lost), but the result is logged (warning level) so the
// gap is seen at start instead of as a growing backlog. Each probe counts once
// in Audit Log's rejected direct writes, so it runs at start and on demand,
// never on a schedule. Without AUDIT_LOG_BASE_URL delivery is off and the
// probe reports admitted.
func (a AuditSetup) Probe(ctx context.Context, log Log) (audit.ProbeResult, error) {
	client, err := a.cfg.NewClient(log)
	if err != nil {
		return audit.ProbeUnexpected, err
	}
	return client.Probe(ctx)
}

// InitAuditMetrics registers platform-audit's metrics with the service
// identity (after gincommon's middlewares have set the const labels).
func InitAuditMetrics(log Log) error {
	l := gincommon.MetricsConstLabels()
	warnings, err := audit.InitMetrics(audit.MetricsIdentity{
		Domain: l["domain"], Service: l["service"], Environment: l["environment"],
	}, gincommon.MetricsRegisterer())
	for _, w := range warnings {
		log.Warn("platform-audit metric disabled", map[string]interface{}{"metric": w.Metric, "error": w.Error()})
	}
	return err
}
