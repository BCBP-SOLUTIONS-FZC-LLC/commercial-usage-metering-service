package postgres

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-audit/pkg/auditoutbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/inbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/outbox"
	pgmigrate "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/migrate"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// MigrateSchema brings the database to this build's schema (LLD §4.4):
//  1. the platform libraries' tables, each under its own migrations table:
//     outbox_events and outbox_dead_letters (platform-events outbox),
//     processed_events (platform-events inbox), pending_audit_entries
//     (platform-audit);
//  2. the domain migrations: 000001 the usage schema, RLS and grants; 000002
//     RLS and grants on the library tables.
//
// It runs once per release in the migrate Job (cmd/migrate, Helm
// pre-install/pre-upgrade hook), as usage_migrate.
func MigrateSchema(ctx context.Context, dsn string, log Log) error {
	if dsn == "" {
		return ErrNoDSN
	}
	logger := NewLoggerAdapter(log)
	dsn = withMigrationLockTimeout(dsn)
	steps := []struct {
		name string
		run  func() error
	}{
		{"outbox schema", func() error { return outbox.ApplySchema(ctx, &pgmigrate.Runner{DSN: dsn, Logger: logger}) }},
		{"inbox schema", func() error { return inbox.ApplySchema(ctx, &pgmigrate.Runner{DSN: dsn, Logger: logger}) }},
		{"audit outbox schema", func() error { return auditoutbox.ApplySchema(ctx, &pgmigrate.Runner{DSN: dsn, Logger: logger}) }},
		{"domain migrations", func() error {
			sub, err := fs.Sub(migrationsFS, "migrations")
			if err != nil {
				return err
			}
			return (&pgmigrate.Runner{FS: sub, DSN: dsn, Logger: logger}).Up(ctx)
		}},
	}
	for _, s := range steps {
		if err := s.run(); err != nil {
			return explainMigrationError(s.name, err)
		}
	}
	return nil
}

func explainMigrationError(stage string, err error) error {
	switch {
	case errors.Is(err, pgmigrate.ErrMigrationDirty):
		return fmt.Errorf("%s: a previous migration failed and left the schema dirty; repair it by hand: %w", stage, err)
	case errors.Is(err, pgmigrate.ErrVersionNotInSource):
		return fmt.Errorf("%s: the database schema is newer than this image; deploy a build containing the migration: %w", stage, err)
	default:
		return fmt.Errorf("%s: %w", stage, err)
	}
}

// migrationLockTimeout bounds how long a migration waits for a lock. The hook
// runs while the old pods serve: an ALTER TABLE that queues for ACCESS EXCLUSIVE
// behind a long ingest or close transaction would stall every query behind it.
// A timed-out migration fails the hook (the release stops, the old pods keep
// serving) and is retried. No statement_timeout: index builds are long.
const migrationLockTimeout = "10s"

// withMigrationLockTimeout adds lock_timeout to a URL-form DSN through the
// `options` runtime parameter (--lock_timeout=…). A DSN that already sets `options`, or is not
// a URL (key=value form), is returned unchanged.
func withMigrationLockTimeout(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return dsn
	}
	q := u.Query()
	opts := q.Get("options")
	if opts != "" { // the operator set options: do not merge, a space would not survive the runner
		return dsn
	}
	// "--name=value" has no space: the migration runner re-encodes the DSN, and a
	// space in `options` comes out as "+", which the server reads literally.
	q.Set("options", "--lock_timeout="+migrationLockTimeout)
	u.RawQuery = q.Encode()
	return u.String()
}
