package http

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
)

type fakeRecon struct {
	startErr, runErr error
	req              service.ReconRequest
	calls            int
	runID            string
}

func (f *fakeRecon) Start(_ context.Context, req service.ReconRequest) (string, error) {
	f.calls++
	f.req = req
	return "run-1", f.startErr
}

func (f *fakeRecon) Run(_ context.Context, id string) (domain.ReconRun, error) {
	f.runID = id
	return domain.ReconRun{RunID: id, Status: domain.RunCompleted, Findings: []domain.ReconFinding{}}, f.runErr
}

type fakeReports struct {
	err   error
	month time.Time
}

func (f *fakeReports) Report(_ context.Context, m time.Time) (domain.TrialReport, error) {
	f.month = m
	conv := time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)
	p := "reduced"
	return domain.TrialReport{Month: m.Format("2006-01"), Rows: []domain.TrialRow{
		{TenantID: "t1", PlanCode: "pro", TrialProfile: &p, TrialTokensTotal: 10, ConvertedAt: &conv,
			TokensByBackend: map[string]int64{"titan": 1, "sonnet": 9}},
		{TenantID: "t2", PlanCode: "starter", TokensByBackend: map[string]int64{}},
	}}, f.err
}

func newReportRouter(t *testing.T) (http.Handler, *fakeRecon, *fakeReports, *memIdem) {
	t.Helper()
	r, rep, idem := &fakeRecon{}, &fakeReports{}, &memIdem{rec: map[string][3]any{}}
	now := func() time.Time { return time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC) }
	h := newTestRouter(t, RouterConfig{Operator: &OperatorConfig{Months: &fakeQueries{}, Drift: &fakeQueries{}, Ops: &fakeOps{},
		Idempotency: idem, Now: now, Recon: r, Reports: rep}})
	return h, r, rep, idem
}

// UM-O2 (§5.4): non-tenant guard, reason, Idempotency-Key, 202, and the
// service's errors.
func TestReconStartRoute(t *testing.T) {
	h, r, _, idem := newReportRouter(t)
	path := "/api/v1/operator/usage/reconciliation-runs"
	body := `{"month":"2026-10","provider":"bedrock","source_kind":"cur","source_ref":"s3://recon/x.csv","reason":"monthly"}`

	w := do(t, h, http.MethodPost, path, withKey(opHdr(nilTenant), "r1"), body)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	assert.JSONEq(t, `{"run_id":"run-1"}`, w.Body.String())
	assert.Equal(t, operatorID, r.req.OperatorID)
	assert.Equal(t, "s3://recon/x.csv", r.req.SourceRef)
	assert.Contains(t, keys(idem.rec), "UM-O2:r1", "no tenant in a non-tenant key")
	w = do(t, h, http.MethodPost, path, withKey(opHdr(nilTenant), "r1"), body)
	assert.Equal(t, http.StatusAccepted, w.Code)
	assert.Equal(t, 1, r.calls, "replayed")

	w = do(t, h, http.MethodPost, path, withKey(opHdr(umTenant), "r2"), body)
	assert.Contains(t, w.Body.String(), "TENANT_MISMATCH")
	w = do(t, h, http.MethodPost, path, withKey(opHdr(nilTenant), "r2"), `{`)
	assert.Contains(t, w.Body.String(), "VALIDATION_FAILED")
	w = do(t, h, http.MethodPost, path, withKey(opHdr(nilTenant), "r2"), `{"month":"2026-10"}`)
	assert.Contains(t, w.Body.String(), "REASON_REQUIRED")

	for err, want := range map[error]string{
		domain.ErrReasonRequired:                          "REASON_REQUIRED",
		domain.ErrInvalidMonth:                            "INVALID_MONTH",
		fmt.Errorf("%w: bucket", domain.ErrInvalidSource): "VALIDATION_FAILED",
		domain.ErrRunExists:                               "RUN_EXISTS",
		fmt.Errorf("%w: x", domain.ErrDBUnavailable):      "DB_UNAVAILABLE",
		errors.New("boom"):                                "",
	} {
		r.startErr = err
		w := do(t, h, http.MethodPost, path, withKey(opHdr(nilTenant), "fresh-"+want), body)
		assert.GreaterOrEqual(t, w.Code, 400, want)
		assert.Contains(t, w.Body.String(), want)
	}
}

// UM-O3.
func TestReconRunRoute(t *testing.T) {
	h, r, _, _ := newReportRouter(t)
	id := "eeeeeeee-0000-4000-8000-000000000005"
	w := do(t, h, http.MethodGet, "/api/v1/operator/usage/reconciliation-runs/"+id, opHdr(nilTenant), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, id, r.runID)
	assert.Contains(t, w.Body.String(), `"findings":[]`)

	w = do(t, h, http.MethodGet, "/api/v1/operator/usage/reconciliation-runs/x", opHdr(nilTenant), "")
	assert.Equal(t, http.StatusBadRequest, w.Code)
	r.runErr = domain.ErrRunNotFound
	w = do(t, h, http.MethodGet, "/api/v1/operator/usage/reconciliation-runs/"+id, opHdr(nilTenant), "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "RUN_NOT_FOUND")
	r.runErr = errors.New("boom")
	w = do(t, h, http.MethodGet, "/api/v1/operator/usage/reconciliation-runs/"+id, opHdr(nilTenant), "")
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

// UM-O6 (§8.13): JSON by default, CSV by Accept; the previous month by
// default.
func TestTrialReportRoute(t *testing.T) {
	h, _, rep, _ := newReportRouter(t)
	path := "/api/v1/operator/usage/reports/trial-usage"
	w := do(t, h, http.MethodGet, path, opHdr(nilTenant), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), rep.month)
	assert.Contains(t, w.Body.String(), `"tenant_id":"t1"`)

	hdr := opHdr(nilTenant)
	hdr["Accept"] = "text/csv"
	w = do(t, h, http.MethodGet, path+"?month=2026-09", hdr, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "text/csv; charset=utf-8", w.Header().Get("Content-Type"))
	assert.Contains(t, w.Header().Get("Content-Disposition"), "trial-usage-2026-09.csv")
	recs, err := csv.NewReader(strings.NewReader(w.Body.String())).ReadAll()
	require.NoError(t, err)
	require.Len(t, recs, 3)
	assert.Equal(t, trialCSVHeader, recs[0])
	assert.Equal(t, []string{"t1", "pro", "reduced", "10", "0", "0", "false", "0", "false", "2026-10-15T00:00:00Z",
		`{"sonnet":9,"titan":1}`}, recs[1])
	assert.Equal(t, "{}", recs[2][10])

	w = do(t, h, http.MethodGet, path+"?month=2027-01", opHdr(nilTenant), "")
	assert.Contains(t, w.Body.String(), "INVALID_MONTH")
	rep.err = domain.ErrReportMissing
	w = do(t, h, http.MethodGet, path, opHdr(nilTenant), "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "REPORT_NOT_FOUND")
	rep.err = errors.New("boom")
	w = do(t, h, http.MethodGet, path, opHdr(nilTenant), "")
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestCSVSafe(t *testing.T) {
	for in, want := range map[string]string{
		"":              "",
		"pro":           "pro",
		"=HYPERLINK(1)": "'=HYPERLINK(1)",
		"+1":            "'+1",
		"-2":            "'-2",
		"@SUM(A1)":      "'@SUM(A1)",
		"\tx":           "'\tx",
		"a=b":           "a=b",
	} {
		assert.Equal(t, want, csvSafe(in), in)
	}
}
