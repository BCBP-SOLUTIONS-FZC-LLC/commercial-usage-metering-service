package valkey

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

// fakeValkey answers MGET from a map and records the keys asked for. It has
// no write method: the readers cannot write (USG-INV-12).
type fakeValkey struct {
	data  map[string]string
	calls [][]string
	err   error
	short bool
}

func (f *fakeValkey) MGet(ctx context.Context, keys ...string) *redis.SliceCmd {
	f.calls = append(f.calls, keys)
	if f.err != nil {
		return redis.NewSliceResult(nil, f.err)
	}
	vals := make([]any, 0, len(keys))
	for _, k := range keys {
		if v, ok := f.data[k]; ok {
			vals = append(vals, v)
		} else {
			vals = append(vals, nil)
		}
	}
	if f.short {
		vals = vals[:len(vals)-1]
	}
	return redis.NewSliceResult(vals, nil)
}

const (
	t1 = "aaaaaaaa-0000-4000-8000-000000000001"
	t2 = "bbbbbbbb-0000-4000-8000-000000000002"
	t3 = "cccccccc-0000-4000-8000-000000000003"
	t4 = "dddddddd-0000-4000-8000-000000000004"
)

// §8.4.1 step 2, §18.2.1: the key Entitlements writes; value, sentinel or missing.
func TestCeilingReader(t *testing.T) {
	assert.Equal(t, "quota:tenant:"+t1+":llm_token_quota_monthly", CeilingKey(t1))
	f := &fakeValkey{data: map[string]string{
		CeilingKey(t1): "1300000",
		CeilingKey(t2): "unlimited",
		CeilingKey(t4): "garbage",
	}}
	var invalid []string
	r := NewCeilingReader(f, "unlimited", func(k string) { invalid = append(invalid, k) })
	got, err := r.Read(context.Background(), []string{t1, t2, t3, t4})
	require.NoError(t, err)
	assert.Equal(t, domain.ObservedCeiling{Value: 1_300_000}, got[t1])
	assert.Equal(t, domain.ObservedCeiling{Unlimited: true}, got[t2])
	assert.Equal(t, domain.ObservedCeiling{Missing: true}, got[t3])
	_, ok := got[t4]
	assert.False(t, ok, "an invalid value is not compared")
	assert.Equal(t, []string{"ceiling"}, invalid)

	_, err = NewCeilingReader(&fakeValkey{err: errors.New("NOAUTH")}, "unlimited", nil).Read(context.Background(), []string{t1})
	assert.ErrorContains(t, err, "NOAUTH")
	_, err = NewCeilingReader(&fakeValkey{short: true}, "unlimited", nil).Read(context.Background(), []string{t1, t2})
	assert.ErrorContains(t, err, "1 values for 2 keys")
}

// §8.4.1 step 2: at most 500 keys per MGET.
func TestMGetChunks(t *testing.T) {
	f := &fakeValkey{data: map[string]string{}}
	tenants := make([]string, 1001)
	for i := range tenants {
		tenants[i] = t1
	}
	_, err := NewCeilingReader(f, "unlimited", nil).Read(context.Background(), tenants)
	require.NoError(t, err)
	require.Len(t, f.calls, 3)
	assert.Len(t, f.calls[0], 500)
	assert.Len(t, f.calls[2], 1)
}

// §8.2, §18.3: the ingress counter of the month.
func TestAPICountReader(t *testing.T) {
	nov := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	assert.Equal(t, "quota:usage:"+t1+":api_request_budget_monthly:2026-11", APICounterKey(t1, nov))
	f := &fakeValkey{data: map[string]string{
		APICounterKey(t1, nov): "42",
		APICounterKey(t2, nov): "-3",
		APICounterKey(t3, nov): "x",
	}}
	var invalid []string
	got, err := NewAPICountReader(f, func(k string) { invalid = append(invalid, k) }).Read(context.Background(), []string{t1, t2, t3, t4}, nov)
	require.NoError(t, err)
	assert.Equal(t, map[string]int64{t1: 42}, got)
	assert.Equal(t, []string{"api_counter", "api_counter"}, invalid)
	_, err = NewAPICountReader(&fakeValkey{err: errors.New("down")}, nil).Read(context.Background(), []string{t1}, nov)
	assert.Error(t, err)
}
