package unit

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

// Notification (usage-notification-q; hand-off of 2026-12-05) builds three
// emails from our events: usage.quota_warning, usage.quota_exceeded and
// usage.quota_restored. Its filter matches on the EventType attribute and its
// templates read the fields below. These tests pin that contract so a rename
// or removal is caught here, not in Notification's inbox.

func payloadMap(t *testing.T, ev domain.Event) map[string]any {
	t.Helper()
	b, err := json.Marshal(ev.Payload)
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(b, &m))
	return m
}

func TestNotificationContract_EventTypeNames(t *testing.T) {
	assert.Equal(t, "TenantQuotaWarning", domain.EventTypeQuotaWarning)
	assert.Equal(t, "TenantQuotaExceeded", domain.EventTypeQuotaExceeded)
	assert.Equal(t, "TenantQuotaRestored", domain.EventTypeQuotaRestored)
}

// Warning and exceeded carry the resource (llm_tokens or api_requests, which
// selects the add-on link versus the usage page), the period end, the
// threshold and the plan.
func TestNotificationContract_ThresholdPayload(t *testing.T) {
	p := domain.MonthlyPeriodFor(time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC))
	for _, res := range []domain.Resource{domain.ResourceLLMTokens, domain.ResourceAPIRequests} {
		for evType, pct := range map[domain.QuotaEventType]float64{domain.EventQuotaWarning: 80, domain.EventQuotaExceeded: 100} {
			ev := domain.QuotaThresholdEvent(tA, res, domain.QuotaEvent{Type: evType, Limit: 100, Used: 90}, 80, p, domain.PlanInfo{PlanCode: "pro"})
			m := payloadMap(t, ev)
			assert.Equal(t, string(res), m["resource"])
			assert.Equal(t, pct, m["threshold_pct"])
			assert.Equal(t, "pro", m["plan_code"])
			assert.Equal(t, tA, m["tenant_id"])
			end, err := time.Parse(time.RFC3339, m["period_end"].(string))
			require.NoError(t, err, "period_end must be RFC 3339")
			assert.Equal(t, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), end.UTC())
			assert.Equal(t, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339), m["period_start"])
		}
	}
}

// The restored email says why quota is back (window_reset or limit_raised); a
// conversion reset is a window_reset with detail "conversion".
func TestNotificationContract_RestoredPayload(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	limit := int64(6000)
	for _, cause := range []domain.RestoreCause{domain.RestoreWindowReset, domain.RestoreLimitRaised} {
		m := payloadMap(t, domain.QuotaRestoredEvent(tA, domain.ResourceLLMTokens, &limit, start, cause, 7, false))
		assert.Equal(t, string(cause), m["cause"])
		assert.Equal(t, "llm_tokens", m["resource"])
		assert.Nil(t, m["detail"])
	}
	m := payloadMap(t, domain.QuotaRestoredEvent(tA, domain.ResourceAPIRequests, nil, start, domain.RestoreWindowReset, 7, true))
	assert.Equal(t, "window_reset", m["cause"])
	assert.Equal(t, "conversion", m["detail"])
}

// No event carries personal data or free text (USG-EVT-4; HLD §9.4): the
// billing contact and user names come from elsewhere.
func TestNotificationContract_NoPersonalDataOnQuotaEvents(t *testing.T) {
	p := domain.MonthlyPeriodFor(time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC))
	limit := int64(1)
	events := []domain.Event{
		domain.QuotaThresholdEvent(tA, domain.ResourceLLMTokens, domain.QuotaEvent{Type: domain.EventQuotaWarning, Limit: 10, Used: 8}, 80, p, domain.PlanInfo{}),
		domain.QuotaThresholdEvent(tA, domain.ResourceLLMTokens, domain.QuotaEvent{Type: domain.EventQuotaExceeded, Limit: 10, Used: 10}, 80, p, domain.PlanInfo{}),
		domain.QuotaRestoredEvent(tA, domain.ResourceLLMTokens, &limit, p.Start, domain.RestoreLimitRaised, 1, false),
	}
	for _, ev := range events {
		for k := range payloadMap(t, ev) {
			for _, banned := range []string{"email", "name", "user", "reason", "content", "call_id", "capability"} {
				assert.NotContains(t, strings.ToLower(k), banned, "%s carries %q", ev.Type, k)
			}
		}
	}
}

// The subscription Notification filters on is exactly these three types, and
// UsagePeriodClosed stays off its queue.
func TestNotificationContract_AsyncAPISubscription(t *testing.T) {
	b, err := os.ReadFile("../../api/asyncapi.yaml")
	require.NoError(t, err)
	var line string
	for _, l := range strings.Split(string(b), "\n") {
		if strings.Contains(l, "usage-notification-q") && strings.Contains(l, "events:") {
			line = l
		}
	}
	require.NotEmpty(t, line, "usage-notification-q subscription missing from asyncapi.yaml")
	for _, want := range []string{"TenantQuotaWarning", "TenantQuotaExceeded", "TenantQuotaRestored"} {
		assert.Contains(t, line, want)
	}
	assert.NotContains(t, line, "UsagePeriodClosed")
}
