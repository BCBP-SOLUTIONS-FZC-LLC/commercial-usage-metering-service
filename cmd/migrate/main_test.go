package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRun_NeedsMigrateDSN(t *testing.T) {
	t.Setenv("APP_ENV", "test")
	t.Setenv("MIGRATION_DATABASE_URL", "")
	assert.Equal(t, 1, run())
}

func TestRun_FailsOnUnreachableDatabase(t *testing.T) {
	t.Setenv("APP_ENV", "prod")
	t.Setenv("MIGRATION_DATABASE_URL", "postgres://u:p@127.0.0.1:1/usage?sslmode=disable&connect_timeout=1")
	assert.Equal(t, 1, run())
}
