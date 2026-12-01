package postgres

import (
	"errors"
	"net"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

// A lost or refused connection is 503 DB_UNAVAILABLE (§5.5); anything else
// keeps its error.
func TestMarkUnavailable(t *testing.T) {
	assert.NoError(t, markUnavailable(nil))
	plain := errors.New("boom")
	assert.Same(t, plain, markUnavailable(plain))
	for name, err := range map[string]error{
		"sqlstate 08": &pgconn.PgError{Code: "08006"},
		"network":     &net.OpError{Op: "dial", Err: errors.New("refused")},
	} {
		got := markUnavailable(err)
		assert.ErrorIs(t, got, domain.ErrDBUnavailable, name)
		assert.ErrorIs(t, got, err, name)
		assert.Same(t, got, markUnavailable(got), "wrapped once")
	}
	assert.NotErrorIs(t, markUnavailable(&pgconn.PgError{Code: "23505"}), domain.ErrDBUnavailable)
}
