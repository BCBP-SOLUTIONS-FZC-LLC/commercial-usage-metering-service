package unit

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/service"
)

var oct = time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)

func day(d int) time.Time { return oct.AddDate(0, 0, d-1) }

const cur = "\ufeffusage_date,model_id,input_tokens,output_tokens\n" +
	"2026-10-01,anthropic.claude-sonnet,1000,500\n" +
	"2026-10-01T00:00:00Z,anthropic.claude-sonnet,100,0\n" +
	"2026-10-02,amazon.titan,,2000\n" +
	"2026-10-02,meta.llama-new,40,0\n"

// §8.11 step 1: the export as tokens per provider model and day; the header
// may carry a BOM; a blank count is 0.
func TestParseCUR(t *testing.T) {
	got, err := domain.ParseCUR(strings.NewReader(cur), domain.DefaultCURColumns, oct)
	require.NoError(t, err)
	assert.Equal(t, map[domain.ModelDay]int64{
		{Model: "anthropic.claude-sonnet", Day: day(1)}: 1600,
		{Model: "amazon.titan", Day: day(2)}:            2000,
		{Model: "meta.llama-new", Day: day(2)}:          40,
	}, got)

	thousands := domain.CURColumns{Date: "usage_date", Model: "model_id", Tokens: []string{"input_tokens"}, TokenUnit: 1000}
	got, err = domain.ParseCUR(strings.NewReader(cur), thousands, oct)
	require.NoError(t, err)
	assert.Equal(t, int64(1_100_000), got[domain.ModelDay{Model: "anthropic.claude-sonnet", Day: day(1)}])

	for name, c := range map[string]struct {
		csv  string
		cols domain.CURColumns
	}{
		"no mapping":    {cur, domain.CURColumns{}},
		"missing col":   {cur, domain.CURColumns{Date: "d", Model: "model_id", Tokens: []string{"input_tokens"}}},
		"missing model": {cur, domain.CURColumns{Date: "usage_date", Model: "m", Tokens: []string{"input_tokens"}}},
		"missing token": {cur, domain.CURColumns{Date: "usage_date", Model: "model_id", Tokens: []string{"x"}}},
		"empty":         {"", domain.DefaultCURColumns},
		"other month":   {"usage_date,model_id,input_tokens,output_tokens\n2026-11-01,m,1,1\n", domain.DefaultCURColumns},
		"bad date":      {"usage_date,model_id,input_tokens,output_tokens\nyesterday,m,1,1\n", domain.DefaultCURColumns},
		"empty model":   {"usage_date,model_id,input_tokens,output_tokens\n2026-10-01,,1,1\n", domain.DefaultCURColumns},
		"bad tokens":    {"usage_date,model_id,input_tokens,output_tokens\n2026-10-01,m,-1,1\n", domain.DefaultCURColumns},
		"bad csv":       {"usage_date,model_id,input_tokens,output_tokens\n\"2026-10-01,m,1,1\n", domain.DefaultCURColumns},
	} {
		_, err := domain.ParseCUR(strings.NewReader(c.csv), c.cols, oct)
		assert.ErrorIs(t, err, domain.ErrInvalidSource, name)
	}
}

// §8.11 steps 1–3 and FN-1: findings per backend and day, per backend, per
// unmapped model (never dropped, always over threshold); the threshold is
// 2 % of the provider figure or 1,000,000 tokens, whichever is met.
func TestReconcile(t *testing.T) {
	th := domain.ReconThresholds{Pct: 2, Tokens: 1_000_000}
	assert.False(t, th.Over(100_000_000, 1_000_000), "1 % and exactly 1M: neither bound exceeded")
	assert.True(t, th.Over(100_000_000, -1_000_001))
	assert.True(t, th.Over(1_000, 21), "2.1 %")
	assert.False(t, th.Over(1_000, 20))
	assert.True(t, th.Over(0, 1))

	provider := map[domain.ModelDay]int64{
		{Model: "anthropic.claude-sonnet", Day: day(1)}: 1_000,
		{Model: "anthropic.claude-sonnet", Day: day(2)}: 1_000,
		{Model: "meta.llama-new", Day: day(2)}:          40,
	}
	ingested := map[domain.BackendDay]int64{
		{Backend: "claude-sonnet", Day: day(1)}: 1_000,
		{Backend: "claude-sonnet", Day: day(2)}: 1_100,
		{Backend: "titan", Day: day(3)}:         7,
	}
	tot, f := domain.Reconcile(provider, ingested, map[string]string{"anthropic.claude-sonnet": "claude-sonnet"}, th)
	assert.Equal(t, int64(2_107), tot.IngestedTokens)
	assert.Equal(t, int64(2_040), tot.ProviderTokens)
	assert.Equal(t, int64(67), tot.DeltaTokens)
	require.NotNil(t, tot.DeltaPct)
	assert.InDelta(t, 3.2843, *tot.DeltaPct, 0.0001)

	byKey := map[string]domain.ReconFinding{}
	for _, x := range f {
		byKey[x.Dimension+":"+x.Key] = x
	}
	assert.Len(t, f, 6)
	assert.False(t, byKey["backend_day:claude-sonnet/2026-10-01"].OverThreshold)
	assert.True(t, byKey["backend_day:claude-sonnet/2026-10-02"].OverThreshold, "+100 on 1,000 is 10 %")
	assert.Equal(t, int64(100), byKey["backend:claude-sonnet"].DeltaTokens)
	assert.True(t, byKey["backend_day:titan/2026-10-03"].OverThreshold, "ingested with no provider figure")
	u := byKey["unmapped_model:meta.llama-new"]
	assert.True(t, u.OverThreshold)
	assert.Equal(t, int64(-40), u.DeltaTokens)
	assert.Equal(t, "backend", f[0].Dimension, "sorted by dimension then key")

	tot, f = domain.Reconcile(nil, nil, nil, th)
	assert.Nil(t, tot.DeltaPct, "no provider figure")
	assert.Empty(t, f)
	tot, _ = domain.Reconcile(map[domain.ModelDay]int64{{Model: "m", Day: day(1)}: 1},
		map[domain.BackendDay]int64{{Backend: "b", Day: day(1)}: 1_000_000}, nil, th)
	assert.Equal(t, 999.9999, *tot.DeltaPct, "clamped to numeric(7,4)")
}

type fakeRecon struct {
	failOn   string
	started  []port.NewReconRun
	startID  string
	ingested map[domain.BackendDay]int64
	done     []domain.ReconFinding
	tot      domain.ReconTotals
	failed   string
	stale    int
}

func (f *fakeRecon) op(n string) error {
	if f.failOn == n {
		return errStore
	}
	return nil
}
func (f *fakeRecon) StartRun(_ context.Context, r port.NewReconRun) (string, error) {
	f.started = append(f.started, r)
	if f.startID != "" {
		return f.startID, f.op("start")
	}
	return r.RunID, f.op("start")
}
func (f *fakeRecon) IngestedByBackendDay(context.Context, time.Time, time.Duration) (map[domain.BackendDay]int64, error) {
	return f.ingested, f.op("ingested")
}
func (f *fakeRecon) CompleteRun(_ context.Context, _ string, t domain.ReconTotals, x []domain.ReconFinding) error {
	f.tot, f.done = t, x
	return f.op("complete")
}
func (f *fakeRecon) FailRun(_ context.Context, _ string, reason string) error {
	f.failed = reason
	return f.op("fail")
}
func (f *fakeRecon) FailStale(context.Context, time.Duration) (int, error) {
	return f.stale, f.op("stale")
}
func (f *fakeRecon) Run(_ context.Context, id string) (domain.ReconRun, error) {
	return domain.ReconRun{RunID: id}, f.op("run")
}

type fakeSource struct {
	body  string
	err   error
	ref   string
	panic bool
}

func (s *fakeSource) Open(_ context.Context, ref string) (io.ReadCloser, error) {
	s.ref = ref
	if s.panic {
		panic("boom")
	}
	if s.err != nil {
		return nil, s.err
	}
	return io.NopCloser(strings.NewReader(s.body)), nil
}

type reconObs struct {
	delta int64
	over  int
	calls int
}

func (o *reconObs) ReconCompleted(_ string, d int64, over int) {
	o.delta, o.over, o.calls = d, over, o.calls+1
}

func newRecon(store *fakeRecon, src *fakeSource, a *auditRec, obs *reconObs) *service.ReconService {
	return service.NewReconService(service.ReconDeps{Tx: passTx{}, Store: store, Source: src, Audit: a, IDs: &seqIDs{}, Observer: obs},
		service.ReconConfig{Columns: domain.DefaultCURColumns, ModelMap: map[string]string{"anthropic.claude-sonnet": "claude-sonnet"},
			Bucket: "recon", Now: func() time.Time { return time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC) },
			Spawn: func(f func()) { f() }})
}

// UM-O2 (§5.4, §8.11): validation, the run inline, findings with ids,
// totals, the AL-5 entry and the metrics; a failure marks the run failed.
func TestReconService(t *testing.T) {
	ctx := context.Background()
	ok := service.ReconRequest{Month: "2026-10", Provider: "bedrock", SourceKind: "cur",
		SourceRef: "s3://recon/bedrock-2026-10.csv", Reason: "monthly", OperatorID: tA}
	store := &fakeRecon{ingested: map[domain.BackendDay]int64{{Backend: "claude-sonnet", Day: day(1)}: 1600}}
	src, a, obs := &fakeSource{body: cur}, &auditRec{}, &reconObs{}
	id, err := newRecon(store, src, a, obs).Start(ctx, ok)
	require.NoError(t, err)
	assert.NotEmpty(t, id)
	assert.Equal(t, "s3://recon/bedrock-2026-10.csv", src.ref)
	assert.Equal(t, oct, store.started[0].Month)
	assert.Equal(t, int64(3_640), store.tot.ProviderTokens)
	for _, f := range store.done {
		assert.NotEmpty(t, f.FindingID)
	}
	require.Len(t, a.entries, 1)
	assert.Equal(t, "reconciliation.completed", a.entries[0].Action)
	assert.Equal(t, "reconciliation_run", a.entries[0].TargetType)
	assert.Equal(t, domain.RunCompleted, a.entries[0].Metadata["status"])
	assert.NotContains(t, a.entries[0].Metadata, "requested_by", "the actor is the system; no operator id in metadata")
	assert.NotContains(t, a.entries[0].Metadata, "reason")
	assert.Equal(t, 20*time.Minute, store.started[0].StaleAfter, "twice RECON_RUN_TIMEOUT")
	assert.Equal(t, 1, obs.calls)
	assert.Equal(t, 2, obs.over, "two unmapped models")

	// A panic in a background run fails the run, not the process.
	store = &fakeRecon{}
	a = &auditRec{}
	_, err = newRecon(store, &fakeSource{panic: true}, a, nil).Start(ctx, ok)
	require.NoError(t, err)
	assert.Contains(t, store.failed, "panic: boom")
	assert.Equal(t, "reconciliation.failed", a.entries[len(a.entries)-1].Action)

	// A restarted failed run keeps its id.
	store = &fakeRecon{startID: "old"}
	id, err = newRecon(store, &fakeSource{body: cur}, &auditRec{}, &reconObs{}).Start(ctx, ok)
	require.NoError(t, err)
	assert.Equal(t, "old", id)

	for name, c := range map[string]struct {
		mut  func(r *service.ReconRequest)
		want error
	}{
		"reason":        {func(r *service.ReconRequest) { r.Reason = " " }, domain.ErrReasonRequired},
		"no month":      {func(r *service.ReconRequest) { r.Month = "" }, domain.ErrInvalidMonth},
		"current month": {func(r *service.ReconRequest) { r.Month = "2026-11" }, domain.ErrInvalidMonth},
		"provider":      {func(r *service.ReconRequest) { r.Provider = "openai" }, domain.ErrInvalidSource},
		"kind":          {func(r *service.ReconRequest) { r.SourceKind = "email" }, domain.ErrInvalidSource},
		"other bucket":  {func(r *service.ReconRequest) { r.SourceRef = "s3://other/x.csv" }, domain.ErrInvalidSource},
		"not s3":        {func(r *service.ReconRequest) { r.SourceRef = "https://recon/x.csv" }, domain.ErrInvalidSource},
		"no key":        {func(r *service.ReconRequest) { r.SourceRef = "s3://recon/" }, domain.ErrInvalidSource},
		"dotdot":        {func(r *service.ReconRequest) { r.SourceRef = "s3://recon/../x" }, domain.ErrInvalidSource},
	} {
		req := ok
		c.mut(&req)
		_, err := newRecon(&fakeRecon{}, &fakeSource{body: cur}, nil, nil).Start(ctx, req)
		assert.ErrorIs(t, err, c.want, name)
	}
	_, err = newRecon(&fakeRecon{failOn: "start"}, &fakeSource{}, nil, nil).Start(ctx, ok)
	assert.ErrorIs(t, err, errStore)

	// Failures: the run is failed with its reason and audited as failed.
	for name, c := range map[string]struct {
		store *fakeRecon
		src   *fakeSource
	}{
		"source":   {&fakeRecon{}, &fakeSource{err: errors.New("no such key")}},
		"parse":    {&fakeRecon{}, &fakeSource{body: "x\n"}},
		"ingested": {&fakeRecon{failOn: "ingested"}, &fakeSource{body: cur}},
		"complete": {&fakeRecon{failOn: "complete"}, &fakeSource{body: cur}},
	} {
		a := &auditRec{}
		err := newRecon(c.store, c.src, a, nil).Execute(ctx, port.NewReconRun{RunID: "r", Month: oct, Provider: "bedrock"})
		assert.Error(t, err, name)
		assert.NotEmpty(t, c.store.failed, name)
		require.NotEmpty(t, a.entries, name)
		assert.Equal(t, domain.RunFailed, a.entries[len(a.entries)-1].Metadata["status"], name)
		assert.Equal(t, "reconciliation.failed", a.entries[len(a.entries)-1].Action, name)
	}
	err = newRecon(&fakeRecon{failOn: "fail"}, &fakeSource{err: errors.New("x")}, nil, nil).
		Execute(ctx, port.NewReconRun{RunID: "r", Month: oct})
	assert.ErrorIs(t, err, errStore, "a failed FailRun is reported too")

	svc := newRecon(&fakeRecon{stale: 2}, &fakeSource{}, nil, nil)
	n, err := svc.FailStale(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	r, err := svc.Run(ctx, "x")
	require.NoError(t, err)
	assert.Equal(t, "x", r.RunID)
}

// FN-D: exact keys win; "*" is a suffix wildcard only, the longest prefix
// wins; anything else is unmapped.
func TestMapModel(t *testing.T) {
	m := map[string]string{
		"anthropic.claude-sonnet-*":         "sonnet",
		"anthropic.claude-sonnet-4-special": "exact",
		"anthropic.*":                       "anthropic",
		"mistral.*":                         "mistral",
		"*.middle-*":                        "never",
		"amazon.nova-lite-v1:0":             "",
	}
	assert.Equal(t, "sonnet", domain.MapModel(m, "anthropic.claude-sonnet-4-20250514-v1:0"))
	assert.Equal(t, "exact", domain.MapModel(m, "anthropic.claude-sonnet-4-special"))
	assert.Equal(t, "anthropic", domain.MapModel(m, "anthropic.claude-opus-4-v1:0"), "the shorter prefix when the longer does not match")
	assert.Equal(t, "mistral", domain.MapModel(m, "mistral.large-2407-v1:0"))
	assert.Empty(t, domain.MapModel(m, "apac.anthropic.claude-sonnet-4-v1:0"), "prefix only: an inference profile id is unmapped")
	assert.Empty(t, domain.MapModel(m, "x.middle-y"), "a wildcard not at the end never matches")
	assert.Empty(t, domain.MapModel(m, "amazon.nova-lite-v1:0"), "an empty backend is unmapped")
	assert.Empty(t, domain.MapModel(m, "cohere.command-r"))
}

func TestParseCUR_CapsDistinctModelDays(t *testing.T) {
	var b strings.Builder
	b.WriteString("usage_date,model_id,input_tokens,output_tokens\n")
	for i := 0; i <= domain.MaxCURModelDays; i++ {
		b.WriteString("2026-10-01,m")
		b.WriteString(strconv.Itoa(i))
		b.WriteString(",1,1\n")
	}
	_, err := domain.ParseCUR(strings.NewReader(b.String()), domain.DefaultCURColumns, oct)
	require.ErrorIs(t, err, domain.ErrInvalidSource)
	assert.Contains(t, err.Error(), "distinct")
}
