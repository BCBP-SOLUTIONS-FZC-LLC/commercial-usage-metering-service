package postgres

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-audit/pkg/auditoutbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/inbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/outbox"
	pgmigrate "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/migrate"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// MigrateDSNFromEnv returns MIGRATION_DATABASE_URL, the name every platform
// service uses (pgcommon.MigrationDSNFromEnv): the usage_migrate role,
// directly on Postgres. Migrations take a session advisory lock, which
// PgBouncer transaction pooling breaks.
//
// pgcommon falls back to the application DSN when the variable is unset; that
// would run DDL as usage_app over PgBouncer, so an unset variable returns ""
// (ErrNoDSN) here instead.
func MigrateDSNFromEnv() string {
	if strings.TrimSpace(os.Getenv(EnvMigrateDSN)) == "" {
		return ""
	}
	return strings.TrimSpace(pgcommon.MigrationDSNFromEnv())
}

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
