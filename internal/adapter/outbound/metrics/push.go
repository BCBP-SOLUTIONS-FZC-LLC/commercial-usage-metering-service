package metrics

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/prometheus/client_golang/prometheus/push"
)

// PushJob pushes the process's metrics to the Pushgateway at url once, at the
// end of a CronJob run (cmd/jobs): a Job pod lives too briefly to be scraped,
// so its counters (settlements, close duration, late records) would be lost.
// The group is {job="commercial-usage-metering-jobs", job_name=<job>}; each
// run replaces its job's previous push. The families come from
// gincommon.MetricsGatherer(), the registry gincommon serves on /metrics, so a
// push and a scrape show the same series. An empty url is a no-op (dev).
func PushJob(ctx context.Context, url, job string) error {
	url = strings.TrimSpace(url)
	if url == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	err := push.New(url, "commercial-usage-metering-jobs").
		Grouping("job_name", job).
		Gatherer(gincommon.MetricsGatherer()).
		Client(&http.Client{Timeout: 10 * time.Second}).
		PushContext(ctx)
	if err != nil {
		return fmt.Errorf("push metrics: %w", err)
	}
	return nil
}
