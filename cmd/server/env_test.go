package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestResolveAppEnv(t *testing.T) {
	t.Setenv("APP_ENV", "")
	t.Setenv("ENVIRONMENT", "")
	assert.Equal(t, "dev", resolveAppEnv())
	t.Setenv("ENVIRONMENT", "Staging")
	assert.Equal(t, "staging", resolveAppEnv())
	t.Setenv("APP_ENV", " PROD ")
	assert.Equal(t, "prod", resolveAppEnv())
}

func TestDevLikeAndLoggerEnv(t *testing.T) {
	for _, e := range []string{"local", "dev", "test"} {
		assert.True(t, isDevLikeAppEnv(e), e)
		assert.Equal(t, "dev", loggerEnv(e), e)
	}
	assert.False(t, isDevLikeAppEnv("prod"))
	assert.Equal(t, "prod", loggerEnv("prod"))
}

func TestRequiredEnvMissing(t *testing.T) {
	env := map[string]string{}
	get := func(k string) string { return env[k] }
	assert.Equal(t, []string{"DATABASE_URL", "DATABASE_SYSTEM_URL"}, requiredEnvMissing(get))
	env["DATABASE_URL"] = "  "
	env["DATABASE_SYSTEM_URL"] = "postgres://s"
	assert.Equal(t, []string{"DATABASE_URL"}, requiredEnvMissing(get))
	env["DATABASE_URL"] = "postgres://x"
	assert.Empty(t, requiredEnvMissing(get))
}

func TestEnvOrAndEnvBool(t *testing.T) {
	t.Setenv("X_STR", "")
	assert.Equal(t, "d", envOr("X_STR", "d"))
	t.Setenv("X_STR", " v ")
	assert.Equal(t, "v", envOr("X_STR", "d"))

	t.Setenv("X_BOOL", "")
	assert.True(t, envBool("X_BOOL", true))
	t.Setenv("X_BOOL", "false")
	assert.False(t, envBool("X_BOOL", true))
	t.Setenv("X_BOOL", "nonsense")
	assert.True(t, envBool("X_BOOL", true))
}

func TestConsumerMissing(t *testing.T) {
	assert.Nil(t, consumerMissing("dev"))
	for _, q := range consumedQueues {
		t.Setenv(q.env, "")
	}
	assert.Equal(t, []string{"ENTITLEMENT_USAGE_QUEUE_URL", "TENANT_USAGE_QUEUE_URL", "MEMBERSHIP_USAGE_QUEUE_URL"}, consumerMissing("prod"))
	for _, q := range consumedQueues {
		t.Setenv(q.env, "https://sqs/"+q.name)
	}
	assert.Empty(t, consumerMissing("prod"))
}
