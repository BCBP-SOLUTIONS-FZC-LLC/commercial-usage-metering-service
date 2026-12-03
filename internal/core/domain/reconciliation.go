package domain

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Reconciliation errors (LLD §5.5, §8.11).
var (
	ErrRunExists     = errors.New("usage: reconciliation run exists")
	ErrRunNotFound   = errors.New("usage: reconciliation run not found")
	ErrInvalidSource = errors.New("usage: invalid reconciliation source")
	ErrReportMissing = errors.New("usage: trial usage report not found")
)

// Reconciliation run statuses and finding dimensions (§4.2.10).
const (
	RunRunning   = "running"
	RunCompleted = "completed"
	RunFailed    = "failed"

	DimBackend       = "backend"
	DimBackendDay    = "backend_day"
	DimUnmappedModel = "unmapped_model"

	SourceCUR    = "cur"
	SourceManual = "manual"
)

// ReconThresholds are FN-1 (Finance): a finding is over threshold when
// |delta| > Pct % of the provider figure or > Tokens.
type ReconThresholds struct {
	Pct    float64 // RECON_DELTA_PCT, 2
	Tokens int64   // RECON_DELTA_TOKENS, 1,000,000
}

// Over reports whether a delta breaches either bound.
func (t ReconThresholds) Over(provider, delta int64) bool {
	d := delta
	if d < 0 {
		d = -d
	}
	return d > t.Tokens || float64(d) > t.Pct/100*float64(provider)
}

// CURColumns maps the provider export's header names (RECON_CSV_COLUMNS):
// the day, the provider model id, and the token columns summed per row,
// times TokenUnit (1 when tokens are counted singly, 1000 for thousands).
// The default is the layout Finance approved (FN-A, B-55): names are
// case-sensitive, other columns are ignored.
type CURColumns struct {
	Date      string   `json:"date"`
	Model     string   `json:"model"`
	Tokens    []string `json:"tokens"`
	TokenUnit int64    `json:"token_unit"`
}

// DefaultCURColumns is Finance's approved layout (FN-A).
var DefaultCURColumns = CURColumns{Date: "usage_date", Model: "model_id", Tokens: []string{"input_tokens", "output_tokens"}, TokenUnit: 1}

// ModelDay is a provider model id on a UTC day.
type ModelDay struct {
	Model string
	Day   time.Time
}

// BackendDay is one of this service's backend names on a UTC day.
type BackendDay struct {
	Backend string
	Day     time.Time
}

// ParseCUR reads the export into tokens per provider model and day. Every
// row must fall in month; a malformed file fails the run (it is never
// partly reconciled).
func ParseCUR(r io.Reader, cols CURColumns, month time.Time) (map[ModelDay]int64, error) {
	if cols.Date == "" || cols.Model == "" || len(cols.Tokens) == 0 {
		return nil, fmt.Errorf("%w: column mapping needs date, model and tokens", ErrInvalidSource)
	}
	if cols.TokenUnit <= 0 {
		cols.TokenUnit = 1
	}
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	header, err := cr.Read()
	if err != nil {
		return nil, fmt.Errorf("%w: header: %v", ErrInvalidSource, err)
	}
	idx := map[string]int{}
	for i, h := range header {
		idx[strings.TrimSpace(strings.TrimPrefix(h, "\ufeff"))] = i
	}
	col := func(name string) (int, error) {
		i, ok := idx[name]
		if !ok {
			return 0, fmt.Errorf("%w: column %q not in header", ErrInvalidSource, name)
		}
		return i, nil
	}
	di, err := col(cols.Date)
	if err != nil {
		return nil, err
	}
	mi, err := col(cols.Model)
	if err != nil {
		return nil, err
	}
	var ti []int
	for _, t := range cols.Tokens {
		i, err := col(t)
		if err != nil {
			return nil, err
		}
		ti = append(ti, i)
	}
	start, end := MonthStart(month), MonthStart(month).AddDate(0, 1, 0)
	out := map[ModelDay]int64{}
	for line := 2; ; line++ {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%w: line %d: %v", ErrInvalidSource, line, err)
		}
		get := func(i int) string {
			if i < len(rec) {
				return strings.TrimSpace(rec[i])
			}
			return ""
		}
		day, err := parseDay(get(di))
		if err != nil || day.Before(start) || !day.Before(end) {
			return nil, fmt.Errorf("%w: line %d: date %q not a day of %s", ErrInvalidSource, line, get(di), start.Format("2006-01"))
		}
		model := get(mi)
		if model == "" {
			return nil, fmt.Errorf("%w: line %d: empty model", ErrInvalidSource, line)
		}
		var tokens int64
		for _, i := range ti {
			v, err := parseTokens(get(i), cols.TokenUnit)
			if err != nil {
				return nil, fmt.Errorf("%w: line %d: %v", ErrInvalidSource, line, err)
			}
			tokens += v
		}
		k := ModelDay{Model: model, Day: day}
		if _, seen := out[k]; !seen && len(out) >= MaxCURModelDays {
			return nil, fmt.Errorf("%w: more than %d distinct (model, day) pairs", ErrInvalidSource, MaxCURModelDays)
		}
		out[k] += tokens
	}
}

// MaxCURModelDays bounds the distinct (model, day) pairs one export may hold:
// a month of a few hundred models is a few thousand; the cap stops a garbled
// file from growing the map to the 64 MiB read limit.
const MaxCURModelDays = 100_000

func parseDay(s string) (time.Time, error) {
	if len(s) >= 10 {
		if t, err := time.Parse("2006-01-02", s[:10]); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, errors.New("bad date")
}

func parseTokens(s string, unit int64) (int64, error) {
	if s == "" {
		return 0, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 0 || math.IsInf(f, 0) || math.IsNaN(f) {
		return 0, fmt.Errorf("bad token count %q", s)
	}
	return int64(math.Round(f * float64(unit))), nil
}

// ReconFinding is one reconciliation_findings row.
type ReconFinding struct {
	FindingID      string `json:"finding_id"`
	Dimension      string `json:"dimension"`
	Key            string `json:"key"`
	IngestedTokens int64  `json:"ingested_tokens"`
	ProviderTokens int64  `json:"provider_tokens"`
	DeltaTokens    int64  `json:"delta_tokens"`
	OverThreshold  bool   `json:"over_threshold"`
}

// ReconTotals are the run's month totals.
type ReconTotals struct {
	IngestedTokens int64    `json:"ingested_tokens"`
	ProviderTokens int64    `json:"provider_tokens"`
	DeltaTokens    int64    `json:"delta_tokens"`
	DeltaPct       *float64 `json:"delta_pct"` // null when the provider figure is 0
}

// MapModel maps a provider model id to a backend (PROVIDER_MODEL_MAP, FN-D):
// an exact key wins; otherwise the longest key ending in "*" whose prefix the
// id starts with. "*" is only a suffix wildcard. "" when nothing matches.
func MapModel(modelMap map[string]string, model string) string {
	if b, ok := modelMap[model]; ok {
		return b
	}
	best, bestLen := "", -1
	for k, b := range modelMap {
		prefix, ok := strings.CutSuffix(k, "*")
		if !ok || strings.Contains(prefix, "*") || !strings.HasPrefix(model, prefix) || len(prefix) <= bestLen {
			continue
		}
		best, bestLen = b, len(prefix)
	}
	return best
}

// Reconcile compares the provider's tokens with this service's (§8.11 steps
// 1–3): provider model ids map to backends through modelMap; an unmapped id
// is never dropped or guessed but becomes an unmapped_model finding, always
// over threshold. Findings: one per backend and day, one per backend for the
// month, one per unmapped model. delta = ingested − provider.
func Reconcile(provider map[ModelDay]int64, ingested map[BackendDay]int64, modelMap map[string]string, th ReconThresholds) (ReconTotals, []ReconFinding) {
	prov := map[BackendDay]int64{}
	unmapped := map[string]int64{}
	var tot ReconTotals
	for k, v := range provider {
		tot.ProviderTokens += v
		if b := MapModel(modelMap, k.Model); b != "" {
			prov[BackendDay{Backend: b, Day: k.Day}] += v
		} else {
			unmapped[k.Model] += v
		}
	}
	for _, v := range ingested {
		tot.IngestedTokens += v
	}
	tot.DeltaTokens = tot.IngestedTokens - tot.ProviderTokens
	if tot.ProviderTokens != 0 {
		// delta_pct is numeric(7,4): clamped to ±999.9999 (a tiny provider
		// figure would otherwise overflow the column).
		p := math.Max(-999.9999, math.Min(999.9999,
			math.Round(float64(tot.DeltaTokens)/float64(tot.ProviderTokens)*100*10000)/10000))
		tot.DeltaPct = &p
	}

	keys := map[BackendDay]bool{}
	for k := range prov {
		keys[k] = true
	}
	for k := range ingested {
		keys[k] = true
	}
	type sums struct{ in, pr int64 }
	byBackend := map[string]*sums{}
	var out []ReconFinding
	for k := range keys {
		in, pr := ingested[k], prov[k]
		out = append(out, ReconFinding{Dimension: DimBackendDay, Key: k.Backend + "/" + k.Day.Format("2006-01-02"),
			IngestedTokens: in, ProviderTokens: pr, DeltaTokens: in - pr, OverThreshold: th.Over(pr, in-pr)})
		s := byBackend[k.Backend]
		if s == nil {
			s = &sums{}
			byBackend[k.Backend] = s
		}
		s.in += in
		s.pr += pr
	}
	for b, s := range byBackend {
		out = append(out, ReconFinding{Dimension: DimBackend, Key: b, IngestedTokens: s.in, ProviderTokens: s.pr,
			DeltaTokens: s.in - s.pr, OverThreshold: th.Over(s.pr, s.in-s.pr)})
	}
	for m, v := range unmapped {
		out = append(out, ReconFinding{Dimension: DimUnmappedModel, Key: m, ProviderTokens: v, DeltaTokens: -v, OverThreshold: true})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dimension != out[j].Dimension {
			return out[i].Dimension < out[j].Dimension
		}
		return out[i].Key < out[j].Key
	})
	return tot, out
}

// ReconRun is one reconciliation_runs row with its findings (UM-O3).
type ReconRun struct {
	RunID       string         `json:"run_id"`
	Month       string         `json:"month"`
	Provider    string         `json:"provider"`
	SourceKind  string         `json:"source_kind"`
	SourceRef   string         `json:"source_ref"`
	Status      string         `json:"status"`
	Totals      *ReconTotals   `json:"totals"`
	RequestedBy string         `json:"requested_by"`
	Reason      string         `json:"reason"`
	StartedAt   time.Time      `json:"started_at"`
	CompletedAt *time.Time     `json:"completed_at"`
	Error       *string        `json:"error,omitempty"`
	Findings    []ReconFinding `json:"findings"`
}
