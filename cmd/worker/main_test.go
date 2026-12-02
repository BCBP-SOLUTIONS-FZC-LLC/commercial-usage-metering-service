package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValkeyOptions(t *testing.T) {
	o, err := valkeyOptions("redis://reader:secret@ratelimit:6379/0")
	require.NoError(t, err)
	assert.Equal(t, "ratelimit:6379", o.Addr)
	assert.Equal(t, "reader", o.Username)
	o, err = valkeyOptions("ratelimit:6379")
	require.NoError(t, err)
	assert.Equal(t, "ratelimit:6379", o.Addr, "a bare host:port is an address, never a redis: URL (EC-3)")
	for _, bad := range []string{"ratelimit", "http://x:1", "redis://%zz"} {
		_, err := valkeyOptions(bad)
		assert.Error(t, err, bad)
	}
}

// §18.3: until the read-only credential is issued the check reports errors
// and raises no mismatch; APICOUNT_SOURCE=none turns sampling off.
func TestRateLimitReaders(t *testing.T) {
	t.Setenv("APICOUNT_VALKEY_URL", "")
	t.Setenv("APICOUNT_SOURCE", "")
	c, a, closeFn, err := rateLimitReaders()
	require.NoError(t, err)
	defer closeFn()
	_, err = c.Read(context.Background(), []string{"x"})
	assert.ErrorIs(t, err, errNoReadCredential)
	_, err = a.Read(context.Background(), []string{"x"}, time.Now())
	assert.ErrorIs(t, err, errNoReadCredential)

	t.Setenv("APICOUNT_SOURCE", "none")
	_, a, _, err = rateLimitReaders()
	require.NoError(t, err)
	assert.Nil(t, a)

	t.Setenv("APICOUNT_VALKEY_URL", "localhost:1")
	c, a, closeFn, err = rateLimitReaders()
	require.NoError(t, err)
	closeFn()
	assert.NotNil(t, c)
	assert.Nil(t, a)

	t.Setenv("APICOUNT_SOURCE", "valkey_ent_d13")
	_, a, closeFn, err = rateLimitReaders()
	require.NoError(t, err)
	closeFn()
	assert.NotNil(t, a)

	t.Setenv("APICOUNT_SOURCE", "access_log")
	_, _, _, err = rateLimitReaders()
	assert.Error(t, err)
	t.Setenv("APICOUNT_SOURCE", "valkey_ent_d13")
	t.Setenv("APICOUNT_VALKEY_URL", "nohost")
	_, _, _, err = rateLimitReaders()
	assert.Error(t, err)
}

func TestIntervalsDefaults(t *testing.T) {
	iv := loadIntervals()
	assert.Equal(t, 60*time.Second, iv.ceiling)
	assert.Equal(t, 60*time.Second, iv.sample)
	assert.Equal(t, 15*time.Minute, iv.resync)
}

// A panic in one periodic job becomes an error: it must not kill the leader.
func TestRunJob_RecoversFromPanic(t *testing.T) {
	err := runJob(context.Background(), func(context.Context) error { panic("nil map write") })
	require.Error(t, err)
	assert.Contains(t, err.Error(), "panic: nil map write")
	assert.NoError(t, runJob(context.Background(), func(context.Context) error { return nil }))
	boom := errors.New("boom")
	assert.ErrorIs(t, runJob(context.Background(), func(context.Context) error { return boom }), boom)
}
