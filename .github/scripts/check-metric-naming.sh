#!/usr/bin/env bash
# Validates the metric names this service registers against the Enterprise
# Platform Observability Standard (Tier 3 naming):
#   commercial_usage_metering_*   own service metrics
#   platform_*                    shared platform metrics (emitted by the platform libraries)
# Names are the first argument of gincommon.NewCounter/NewCounterVec/NewGauge/
# NewGaugeVec/NewHistogramVec calls (the only way a metric is created here).
# Counters must end in _total, histograms in _seconds. gincommon's constructors
# enforce the same at startup, and TestScrapeComplies checks the live scrape
# against the platform registry; this is the cheap source-level gate.
set -euo pipefail

cd "$(dirname "$0")/../.."

fail=0
dir=internal/adapter/outbound/metrics

extract() { # kind regex -> names
  find "$dir" -name '*.go' ! -name '*_test.go' -print0 \
    | xargs -0 perl -0ne 'while (/gincommon\.'"$1"'\(\s*nil,\s*"([^"]+)"/g) { print "$1\n" }' | sort -u
}
counters=$(extract 'NewCounter(?:Vec)?' || true)
gauges=$(extract 'NewGauge(?:Vec)?' || true)
histograms=$(extract 'NewHistogramVec' || true)
names=$(printf '%s\n%s\n%s\n' "$counters" "$gauges" "$histograms" | sed '/^$/d' | sort -u)

if [ -z "$names" ]; then
  echo "::error::no metrics found in $dir: the extractor no longer matches the constructors"
  exit 1
fi

while IFS= read -r name; do
  case "$name" in
    commercial_usage_metering_*|platform_*) ;;
    *) echo "::error file=$dir::Metric '$name' does not match the allowed prefixes (commercial_usage_metering_* or platform_*)."; fail=1 ;;
  esac
done <<< "$names"

for n in $counters; do
  [[ "$n" == *_total ]] || { echo "::error file=$dir::Counter '$n' must end in _total."; fail=1; }
done
for n in $gauges; do
  [[ "$n" != *_total ]] || { echo "::error file=$dir::Gauge '$n' must not end in _total."; fail=1; }
done
for n in $histograms; do
  [[ "$n" == *_seconds ]] || { echo "::error file=$dir::Histogram '$n' must end in _seconds."; fail=1; }
done

[ "$fail" -eq 0 ] || exit 1
echo "  ✔  metric naming check passed ($(echo "$names" | wc -l | tr -d ' ') metrics)"
