#!/usr/bin/env bash
# Runs the full metrics lint suite:
#   1. Naming convention check (check-metric-naming.sh)
#   2. Registry lint (metrics-registry-lint.sh)
#   3. docs/observability/metric-registry.md is up to date (LLD §11.2)
# Entry point called from validate-quality.yml.
set -euo pipefail

echo "::group::Metric naming check"
bash .github/scripts/check-metric-naming.sh
echo "::endgroup::"

echo "::group::Metrics registry lint"
bash .github/scripts/metrics-registry-lint.sh
echo "::endgroup::"

echo "::group::Dashboards, alerts, HPA rules and runbooks reference only registered names"
go run github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/cmd/metricslint refs -deny-deprecated deploy docs/runbooks docs/observability
echo "::endgroup::"

echo "::group::Metric registry document"
python3 .github/scripts/metric-registry-doc.py --check
echo "::endgroup::"

echo "  ✔  metrics lint passed"
