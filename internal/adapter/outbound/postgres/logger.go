package postgres

import (
	pgdomain "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/domain"
)

// Log is the structured logger this adapter writes through. gincommon's
// logger satisfies it.
type Log interface {
	Debug(msg string, fields map[string]interface{})
	Info(msg string, fields map[string]interface{})
	Warn(msg string, fields map[string]interface{})
	Error(msg string, fields map[string]interface{})
}

// LoggerAdapter implements platform-pgcommon's domain.Logger on top of Log,
// so pgcommon's pool, slow-query and migration output reaches the service log.
type LoggerAdapter struct{ log Log }

var _ pgdomain.Logger = LoggerAdapter{}

// NewLoggerAdapter wraps log. A nil log gives a nil pgcommon logger.
func NewLoggerAdapter(log Log) pgdomain.Logger {
	if log == nil {
		return nil
	}
	return LoggerAdapter{log: log}
}

// Debug logs at debug level.
func (a LoggerAdapter) Debug(msg string, f ...pgdomain.Field) { a.log.Debug(msg, fields(f)) }

// Info logs at info level.
func (a LoggerAdapter) Info(msg string, f ...pgdomain.Field) { a.log.Info(msg, fields(f)) }

// Warn logs at warn level.
func (a LoggerAdapter) Warn(msg string, f ...pgdomain.Field) { a.log.Warn(msg, fields(f)) }

// Error logs at error level.
func (a LoggerAdapter) Error(msg string, f ...pgdomain.Field) { a.log.Error(msg, fields(f)) }

func fields(f []pgdomain.Field) map[string]interface{} {
	m := make(map[string]interface{}, len(f))
	for _, x := range f {
		m[x.Key] = x.Value
	}
	return m
}
