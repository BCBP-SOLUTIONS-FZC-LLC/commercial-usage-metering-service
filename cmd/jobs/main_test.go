package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidJob(t *testing.T) {
	for _, j := range jobs {
		assert.NoError(t, validJob(j))
	}
	assert.Error(t, validJob(""))
	assert.Error(t, validJob("vacuum"))
	for j := range maintenanceJobs {
		assert.NoError(t, validJob(j), j)
	}
}

// §8.2 step 4: no reader without a URL or with APICOUNT_SOURCE=none.
func TestAPICountSource(t *testing.T) {
	t.Setenv("APICOUNT_VALKEY_URL", "")
	r, closeFn, err := apiCountSource()
	require.NoError(t, err)
	closeFn()
	assert.Nil(t, r)
	t.Setenv("APICOUNT_VALKEY_URL", "localhost:1")
	t.Setenv("APICOUNT_SOURCE", "none")
	r, _, err = apiCountSource()
	require.NoError(t, err)
	assert.Nil(t, r)
	t.Setenv("APICOUNT_SOURCE", "valkey_ent_d13")
	r, closeFn, err = apiCountSource()
	require.NoError(t, err)
	closeFn()
	assert.NotNil(t, r)
	t.Setenv("APICOUNT_VALKEY_URL", "redis://reader:x@localhost:1/0")
	r, closeFn, err = apiCountSource()
	require.NoError(t, err)
	closeFn()
	assert.NotNil(t, r)
	t.Setenv("APICOUNT_VALKEY_URL", "redis://%zz")
	_, _, err = apiCountSource()
	assert.Error(t, err)
}

// §8.6 step 2: no queue URL, no wait (ingest_complete false).
func TestQueueWatermark(t *testing.T) {
	t.Setenv("GATEWAY_USAGE_QUEUE_URL", "")
	w, err := queueWatermark(context.Background())
	require.NoError(t, err)
	assert.Nil(t, w)
	t.Setenv("GATEWAY_USAGE_QUEUE_URL", "http://localhost:1/000000000000/gateway-usage-q")
	t.Setenv("AWS_ENDPOINT_URL", "http://localhost:1")
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	w, err = queueWatermark(context.Background())
	require.NoError(t, err)
	require.NotNil(t, w)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = w.Drained(ctx)
	assert.Error(t, err, "unreachable queue: not drained")
}
