package metrics

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A CronJob run pushes its metrics once, grouped by job name; no URL is a
// no-op; a Pushgateway error is returned (the job logs it and carries on).
func TestPushJob(t *testing.T) {
	// No Register here: registry_test.go checks the observers are no-ops
	// before it, and this file runs first.
	var method, path, body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		method, path, body = r.Method, r.URL.Path, string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	ctx := context.Background()

	require.NoError(t, PushJob(ctx, srv.URL, "period-close"))
	assert.Equal(t, http.MethodPut, method, "a run replaces its job's previous push")
	assert.Equal(t, "/metrics/job/commercial-usage-metering-jobs/job_name/period-close", path)
	assert.True(t, strings.Contains(body, "go_goroutines"), "the default gatherer's families")

	method = ""
	require.NoError(t, PushJob(ctx, " ", "period-close"))
	assert.Empty(t, method, "no URL: nothing pushed")

	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer failing.Close()
	assert.Error(t, PushJob(ctx, failing.URL, "period-close"))
}
