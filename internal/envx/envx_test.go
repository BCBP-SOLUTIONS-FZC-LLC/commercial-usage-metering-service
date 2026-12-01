package envx

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAppEnvAndLogger(t *testing.T) {
	t.Setenv("APP_ENV", "")
	t.Setenv("ENVIRONMENT", "")
	assert.Equal(t, "dev", AppEnv())
	t.Setenv("ENVIRONMENT", " Staging ")
	assert.Equal(t, "staging", AppEnv())
	t.Setenv("APP_ENV", "PROD")
	assert.Equal(t, "prod", AppEnv())
	for _, e := range []string{"local", "dev", "test"} {
		assert.True(t, DevLike(e))
		assert.Equal(t, "dev", LoggerEnv(e))
	}
	assert.False(t, DevLike("prod"))
	assert.Equal(t, "prod", LoggerEnv("prod"))
}

func TestReaders(t *testing.T) {
	t.Setenv("X_S", " v ")
	assert.Equal(t, "v", String("X_S", "d"))
	assert.Equal(t, "d", String("X_UNSET_S", "d"))

	t.Setenv("X_B", "false")
	assert.False(t, Bool("X_B", true))
	t.Setenv("X_B", "nope")
	assert.True(t, Bool("X_B", true), "invalid: default")

	t.Setenv("X_I", "7")
	assert.Equal(t, 7, Int("X_I", 1))
	t.Setenv("X_I", "-2")
	assert.Equal(t, 1, Int("X_I", 1), "must be positive")

	t.Setenv("X_F", "2.5")
	assert.Equal(t, 2.5, Float("X_F", 1))
	t.Setenv("X_F", "-1")
	assert.Equal(t, 1.0, Float("X_F", 1), "must be positive")

	t.Setenv("X_D", "90s")
	assert.Equal(t, 90*time.Second, Duration("X_D", time.Second))
	t.Setenv("X_D", "soon")
	assert.Equal(t, time.Second, Duration("X_D", time.Second))

	m, err := StringMap("X_UNSET_M")
	require.NoError(t, err)
	assert.Empty(t, m)
	t.Setenv("X_M", `{"standard":"generation"}`)
	m, err = StringMap("X_M")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"standard": "generation"}, m)
	t.Setenv("X_M", `[1]`)
	_, err = StringMap("X_M")
	assert.Error(t, err)

	t.Setenv("X_P", "set")
	t.Setenv("X_Q", " ")
	assert.Equal(t, []string{"X_Q"}, Missing("X_P", "X_Q"))
}
