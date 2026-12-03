# =============================================================================
# commercial-usage-metering: developer and CI entry points.
#
# Run `make help` for the list. Everything CI runs is a target here (`make ci`
# mirrors the quality and test gates), so a green `make ci` locally is the same
# bar as the pipeline.
#
# Variables you may override on the command line or in .env:
#   JOB=<name>                  run-job: which CronJob to run
#   TEST_POSTGRES_PARALLEL=N    concurrent testcontainers Postgres instances (default 4)
#   COVERAGE_THRESHOLD=N        coverage-gate percentage (default 95)
#   GO_PRIVATE_TOKEN            docker-build / trivy: private module access (else `gh auth token`)
#   TRIVY_IMAGE                 trivy: the local image tag it builds and scans
#   SCHEMA_GOV_IMAGE            platform-schemagov image for extract/validate/diff
#   GLUE_REGISTRY, AWS_ENDPOINT_URL   schema-register / schema-verify (floci or real AWS)
#   CURRENT, PROPOSED, SCHEMA_NAME    schema-diff inputs
#
# Targets prefixed with `_` are internal building blocks of test-ci and race.
# =============================================================================

# -----------------------------
# CONFIG
# -----------------------------
-include .env

APP_NAME      ?= commercial-usage-metering
APP_ENV       ?= dev
GO            ?= go
BUILD_VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

# Private modules — resolved via SSH (git@github.com:) using the global URL
# rewrite. No tokens needed for local dev; an SSH key registered with the
# BCBP-SOLUTIONS-FZC-LLC org is required.
export GOPRIVATE  ?= github.com/BCBP-SOLUTIONS-FZC-LLC/*
export GONOSUMDB  ?= github.com/BCBP-SOLUTIONS-FZC-LLC/*

# Docker socket for testcontainers-go (Mac Docker Desktop uses a user socket).
DOCKER_SOCKET     := $(shell [ -S /Users/$(USER)/.docker/run/docker.sock ] && echo unix:///Users/$(USER)/.docker/run/docker.sock || echo unix:///var/run/docker.sock)
export DOCKER_HOST ?= $(DOCKER_SOCKET)

export APP_NAME APP_ENV BUILD_VERSION

# Test package groups (explicit to handle per-group build tags cleanly).
TEST_UNIT_PKGS     := ./test/unit/...
TEST_POSTGRES_PKGS := ./test/postgres/...
TEST_INT_PKGS      := ./test/integration/...
TEST_E2E_PKGS      := ./test/e2e/...
TEST_HELM_PKGS     := ./test/helm/...

# White-box (package-internal) tests included in unit runs.
TEST_INTERNAL_PKGS := ./cmd/server/... \
                      ./cmd/migrate/... \
                      ./cmd/ingest/... \
                      ./cmd/worker/... \
                      ./cmd/jobs/... \
                      ./internal/adapter/inbound/consumer/... \
                      ./internal/adapter/outbound/valkey/... \
                      ./internal/adapter/outbound/ratelimitconfig/... \
                      ./internal/adapter/outbound/s3source/... \
                      ./internal/envx/... \
                      ./internal/adapter/inbound/feed/... \
                      ./internal/adapter/outbound/eventbus/... \
                      ./internal/adapter/outbound/postgres/... \
                      ./internal/adapter/outbound/entitlementsclient/... \
                      ./internal/adapter/outbound/metrics/... \
                      ./internal/adapter/inbound/http/...

# Every test/postgres/*.go test func calls t.Parallel() and spins its own
# testcontainers Postgres. Capped to avoid Docker resource-contention flakes.
# Override on the CLI (e.g. `make test-postgres TEST_POSTGRES_PARALLEL=8`).
TEST_POSTGRES_PARALLEL ?= 4

# Every build tag the test/ tree declares. vet and lint run a second pass with
# all of them — CI's quality gate calls `make vet`/`make lint`, so without it
# tagged test files are never vetted or linted.
ALL_TEST_TAGS := integration,e2e,helm

# Full package list under coverage measurement — computed once at parse time.
COVER_PKG_LIST := $(shell $(GO) list ./internal/... 2>/dev/null | tr '\n' ',' | sed 's/,$$//')

SCHEMA_GOV_IMAGE    ?= ghcr.io/bcbp-solutions-fzc-llc/platform-schemagov:0.4
# Image is published linux/amd64 only; Apple Silicon needs this for pull/run.
SCHEMA_GOV_PLATFORM ?= linux/amd64

# -----------------------------
# SETUP
# -----------------------------

# setup: first-time environment: .env from .env-example (never overwritten) and
# the git hooks. The hooks are COPIES, so re-run `make install-hooks` after a
# file in .githooks/ changes. See .githooks/README.md for what each one runs.
.PHONY: setup
setup:
	@test -f .env || cp .env-example .env
	@$(MAKE) --no-print-directory install-hooks
	@echo "Environment ready (.env)"

# install-hooks: copy every hook in .githooks/ (pre-commit, commit-msg,
# pre-push) into .git/hooks and make them executable.
.PHONY: install-hooks
install-hooks:
	@mkdir -p .git/hooks
	@for h in .githooks/*; do \
	  [ -f "$$h" ] || continue; \
	  cp "$$h" ".git/hooks/$$(basename $$h)"; \
	  chmod +x ".git/hooks/$$(basename $$h)"; \
	  echo "  installed $$(basename $$h)"; \
	done
	@echo "Installed git hooks"

# godoc: serve package documentation locally using pkgsite.
.PHONY: godoc
godoc:
	@echo "Starting pkgsite at http://localhost:6060 — press Ctrl-C to stop"
	$(GO) run golang.org/x/pkgsite/cmd/pkgsite@latest -http=localhost:6060 -open .

# pin-base-images: fetch and pin the current SHA digests for Dockerfile base
# images. Writes the digests both to the Dockerfile FROM lines and to
# .docker-digests (a provenance record; commit it with the Dockerfile). CI checks
# that every FROM line is digest-pinned.
.PHONY: pin-base-images
pin-base-images:
	@echo "Fetching SHA digests for Dockerfile base images..."
	@GOLANG_DIGEST=$$(docker buildx imagetools inspect golang:1.26.11-alpine --format '{{.Manifest.Digest}}') && \
	 DEBIAN_DIGEST=$$(docker buildx imagetools inspect debian:bookworm-slim --format '{{.Manifest.Digest}}') && \
	 DISTROLESS_DIGEST=$$(docker buildx imagetools inspect gcr.io/distroless/static-debian12:nonroot --format '{{.Manifest.Digest}}') && \
	 sed -i.bak -E \
	   -e "s|^FROM golang:1.26.11-alpine(@sha256:[0-9a-f]+)?|FROM golang:1.26.11-alpine@$$GOLANG_DIGEST|" \
	   -e "s|^FROM debian:bookworm-slim(@sha256:[0-9a-f]+)?|FROM debian:bookworm-slim@$$DEBIAN_DIGEST|" \
	   -e "s|^FROM gcr.io/distroless/static-debian12:nonroot(@sha256:[0-9a-f]+)?|FROM gcr.io/distroless/static-debian12:nonroot@$$DISTROLESS_DIGEST|" \
	   Dockerfile && rm -f Dockerfile.bak && \
	 echo "golang:1.26.11-alpine $$GOLANG_DIGEST"                        > .docker-digests && \
	 echo "gcr.io/distroless/static-debian12:nonroot $$DISTROLESS_DIGEST" >> .docker-digests && \
	 echo "debian:bookworm-slim $$DEBIAN_DIGEST"                          >> .docker-digests && \
	 echo "Digests written to .docker-digests — commit both Dockerfile and .docker-digests"

.PHONY: help
help:
	@echo "commercial-usage-metering: make targets"
	@echo ""
	@echo "Setup"
	@echo "  make setup               - copy .env-example to .env if missing; install the git hooks (pre-commit, commit-msg, pre-push)"
	@echo "  make install-hooks       - copy every hook in .githooks/ into .git/hooks (re-run after a hook changes)"
	@echo "  make tidy                - go mod tidy"
	@echo "  make godoc               - serve package docs (pkgsite) at http://localhost:6060"
	@echo ""
	@echo "Quality gates (all part of 'make ci' unless noted)"
	@echo "  make fmt / fmt-check     - gofmt: rewrite / verify"
	@echo "  make vet                 - go vet (default build + every test build tag)"
	@echo "  make lint                - golangci-lint incl. the platform-library forbidigo rules (default build + every test tag)"
	@echo "  make arch-lint           - go-arch-lint against .go-arch-lint.yml (layers and vendor allow-lists)"
	@echo "  make check-metrics       - metric names, labels, suffixes and tier rules (scripts/check-metrics.sh)"
	@echo "  make invariant-checks    - source gates: RLS GUC binding, Valkey read-only, database, outbox, events platform, events bypass"
	@echo "  make coverage-gate       - fail below 95 % total coverage (needs coverage.out from test-ci)"
	@echo "  make metrics-lint        - metric naming, registry, alert/runbook references, inventory is current (not in ci)"
	@echo "  make metrics-registry    - regenerate docs/observability/metric-registry.md"
	@echo "  make mod-verify          - go mod verify (not in ci)"
	@echo "  make vuln-check          - govulncheck on internal and cmd (not in ci)"
	@echo "  make trivy               - build the image and Trivy-scan it like CI (also the pre-push hook)"
	@echo ""
	@echo "Tests"
	@echo "  make test-unit           - unit tests, no Docker"
	@echo "  make test-postgres       - Postgres + RLS + invariants (testcontainers; TEST_POSTGRES_PARALLEL=N)"
	@echo "  make test-integration    - cross-service tests (the Entitlements contract test skips unless configured)"
	@echo "  make test-e2e            - the router wired as in cmd/server (-tags=e2e)"
	@echo "  make test-helm           - chart rules: pod identity, CD-19 access matrix, secrets, CronJobs, routes, alerts (-tags=helm)"
	@echo "  make helm-access-check   - alias of test-helm"
	@echo "  make test                - unit + postgres + integration, plain output (requires Docker)"
	@echo "  make test-ci             - the same with -race and merged coverage.out (what CI runs)"
	@echo "  make race                - alias of the race-enabled suites"
	@echo "  make test-smoke          - CI-only: the built image is <= 200 MB and exits non-zero on missing env"
	@echo "  make cover / cover-func  - coverage as an HTML report / per-function summary"
	@echo ""
	@echo "Run locally (load .env; need 'make docker-up' and 'make migrate')"
	@echo "  make docker-up           - Postgres :5437, PgBouncer :5436, Valkey :6385, floci :4571, floci-ui :4506"
	@echo "  make docker-down         - stop the local containers"
	@echo "  make migrate             - apply the schema as usage_migrate (MIGRATION_DATABASE_URL)"
	@echo "  make run                 - the api on :8080 (HTTP_PORT), metrics on :9090"
	@echo "  make run-ingest          - the feed consumer (ports 8081/9091)"
	@echo "  make run-worker          - the worker (ports 8082/9092; one replica is active)"
	@echo "  make run-job JOB=<name>  - one CronJob: period-close | period-close-catchup | late-usage-reclose |"
	@echo "                             trial-usage-report | partition-maintenance | outbox-prune | processed-events-prune"
	@echo "  make docs-serve          - run the api and print the docs URLs"
	@echo ""
	@echo "Build, image and chart"
	@echo "  make build               - compile server, migrate, ingest, worker and jobs to bin/"
	@echo "  make docker-build        - build the image locally (needs GO_PRIVATE_TOKEN)"
	@echo "  make pin-base-images     - pin Dockerfile base images by digest (writes .docker-digests)"
	@echo "  make helm-check          - helm lint + render (base, dev, staging, prod) + kubeconform + promtool"
	@echo ""
	@echo "Contracts and docs"
	@echo "  make swag / swag-check   - regenerate / verify docs/swagger/ (commit it)"
	@echo "  make extract-schemas     - derive internal/adapter/outbound/eventbus/schemas/*.json from api/asyncapi.yaml"
	@echo "  make schema-validate     - extract, then validate (platform-schemagov passes)"
	@echo "  make schema-diff         - compatibility diff: CURRENT=<file> PROPOSED=<file> [SCHEMA_NAME=<name>]"
	@echo "  make schema-pull         - fetch the platform-schemagov image"
	@echo "  make schema-register     - register the produced schemas in the Glue registry (floci or AWS)"
	@echo "  make schema-verify       - check each produced schema resolves to an AVAILABLE version (run before a deploy)"
	@echo ""
	@echo "Housekeeping"
	@echo "  make ci                  - tidy + fmt-check + vet + lint + arch-lint + check-metrics + invariant-checks + test-ci + coverage-gate + build"
	@echo "  make clean               - remove bin/, .coverage/, coverage.out"

# -----------------------------
# GO BASICS
# -----------------------------

# tidy: go mod tidy. CI and the pre-commit hook fail on a go.mod/go.sum diff.
.PHONY: tidy
tidy:
	$(GO) mod tidy

# fmt: rewrite files with gofmt (fmt-check only verifies).
.PHONY: fmt
fmt:
	@gofmt -l -w .

# fmt-check: fail listing any unformatted file (mirrors CI).
.PHONY: fmt-check
fmt-check:
	@unformatted=$$(gofmt -l . 2>/dev/null); \
	if [ -n "$$unformatted" ]; then \
		echo "FAIL: unformatted files:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi
	@echo "gofmt: all files formatted"

# mod-verify: verify the downloaded modules against go.sum.
.PHONY: mod-verify
mod-verify:
	$(GO) mod verify

# vet: go vet on the default build and again with every test build tag
# (integration, e2e, helm) so tagged test files are vetted too.
.PHONY: vet
vet:
	$(GO) vet ./...
	$(GO) vet -tags=$(ALL_TEST_TAGS) ./...

# vuln-check: govulncheck over production code (internal and cmd).
.PHONY: vuln-check
vuln-check:
	$(GO) run golang.org/x/vuln/cmd/govulncheck@latest ./internal/... ./cmd/...

# trivy: local mirror of ci.yml's "Trivy CVE scan" gate — build the amd64
# image, then fail on CRITICAL/HIGH/UNKNOWN CVEs that have a fix (.trivyignore
# applies automatically). GO_PRIVATE_TOKEN from the environment, else `gh auth token`.
TRIVY_IMAGE      ?= commercial-usage-metering-trivy
GO_PRIVATE_TOKEN ?= $(shell gh auth token 2>/dev/null)
export GO_PRIVATE_TOKEN

.PHONY: trivy
trivy:
	@command -v trivy >/dev/null || { echo "trivy not found (brew install trivy)"; exit 1; }
	@test -n "$$GO_PRIVATE_TOKEN" || { echo "GO_PRIVATE_TOKEN is empty: export it or run 'gh auth login'"; exit 1; }
	docker build --platform linux/amd64 \
	  --secret id=go_private_token,env=GO_PRIVATE_TOKEN \
	  -t $(TRIVY_IMAGE) .
	trivy image --severity CRITICAL,HIGH,UNKNOWN --ignore-unfixed --exit-code 1 $(TRIVY_IMAGE)

# -----------------------------
# LINT
# -----------------------------

# lint: golangci-lint (with the platform-library forbidigo rules in
# .golangci.yml), on the default build and with every test build tag.
.PHONY: lint
lint:
	@echo "Running linter..."
	$(GO) tool golangci-lint run ./...
	$(GO) tool golangci-lint run --build-tags=$(ALL_TEST_TAGS) ./...

# metrics-lint: metric naming and registry lint over
# internal/adapter/outbound/metrics/ (same script CI runs), and the written
# inventory docs/observability/metric-registry.md (LLD §11.2) must be current.
.PHONY: metrics-lint
metrics-lint:
	bash .github/scripts/metricslint.sh

# metrics-registry: regenerate docs/observability/metric-registry.md (commit it).
.PHONY: metrics-registry
metrics-registry:
	python3 .github/scripts/metric-registry-doc.py

# check-metrics: validate metric names, labels, suffixes, and tier compliance.
.PHONY: check-metrics
check-metrics:
	bash scripts/check-metrics.sh

# invariant-checks: the CI source gates for RLS-6 (GUC binding) and
# USG-INV-12 (Valkey read-only), plus the database, outbox and events checks.
.PHONY: invariant-checks
invariant-checks:
	bash .github/scripts/check-rls-guc.sh
	bash .github/scripts/check-valkey-readonly.sh
	bash .github/scripts/check-database-access.sh
	bash .github/scripts/check-outbox-access.sh
	bash .github/scripts/check-events-platform.sh
	bash .github/scripts/check-forbidden-events-bypass.sh

# arch-lint: enforce .go-arch-lint.yml component boundaries — the same script
# CI's validate-test.yml runs.
.PHONY: arch-lint
arch-lint:
	bash .github/scripts/arch-lint.sh

# -----------------------------
# TESTS
# -----------------------------

.PHONY: _test-unit
_test-unit: | .coverage
	$(GO) test $(TEST_UNIT_PKGS) $(TEST_INTERNAL_PKGS) \
	  -race -count=1 -timeout 120s \
	  -coverpkg=$(COVER_PKG_LIST) \
	  -coverprofile=.coverage/unit.out

.PHONY: _test-postgres
_test-postgres: | .coverage
	{ $(GO) test $(TEST_POSTGRES_PKGS) \
	  -tags=integration -race -count=1 -timeout 1500s -parallel $(TEST_POSTGRES_PARALLEL) \
	  -coverpkg=$(COVER_PKG_LIST) \
	  -coverprofile=.coverage/postgres.out \
	  2>&1; echo $$? >.coverage/postgres.exitcode; } | tee .coverage/postgres.raw; \
	_exit=$$(cat .coverage/postgres.exitcode 2>/dev/null || echo 1); \
	[ "$$_exit" = "0" ] || { \
	  printf '\n\n=== FAILING POSTGRES TESTS (see full log above for details) ===\n'; \
	  grep '^--- FAIL:' .coverage/postgres.raw || printf '(no --- FAIL lines — check for DATA RACE or panic above)\n'; \
	  printf '=============================================================\n\n'; \
	}; \
	exit "$$_exit"

.PHONY: _test-integration
_test-integration: | .coverage
	$(GO) test $(TEST_INT_PKGS) \
	  -tags=integration -race -count=1 -timeout 300s \
	  -coverpkg=$(COVER_PKG_LIST) \
	  -coverprofile=.coverage/integration.out

# Merge the three per-suite profiles into a single coverage.out (max-count
# strategy — any suite covering a block wins).
.PHONY: _merge-coverage
_merge-coverage:
	@python3 scripts/merge_coverage.py \
	  .coverage/unit.out .coverage/postgres.out .coverage/integration.out \
	  > coverage.out
	@echo "==> coverage.out merged from all suites (max-count strategy)"

.PHONY: test-ci
test-ci: | .coverage
	$(MAKE) -j3 _test-unit _test-postgres _test-integration
	$(MAKE) _merge-coverage

# Human-friendly plain-output variants (no coverage, verbose).
.PHONY: test-unit
test-unit:
	$(GO) test $(TEST_UNIT_PKGS) $(TEST_INTERNAL_PKGS) -count=1 -timeout 60s -v

.PHONY: test-postgres
test-postgres:
	$(GO) test $(TEST_POSTGRES_PKGS) -tags=integration -count=1 \
	  -timeout 1500s -parallel $(TEST_POSTGRES_PARALLEL) -v

.PHONY: test-integration
test-integration:
	$(GO) test $(TEST_INT_PKGS) -tags=integration -count=1 -timeout 300s -v

.PHONY: test
test:
	$(MAKE) -j3 _test-unit-plain _test-postgres-plain _test-integration-plain

.PHONY: _test-unit-plain _test-postgres-plain _test-integration-plain
_test-unit-plain:
	$(GO) test $(TEST_UNIT_PKGS) $(TEST_INTERNAL_PKGS) -count=1 -timeout 120s -v
_test-postgres-plain:
	$(GO) test $(TEST_POSTGRES_PKGS) -tags=integration -count=1 -timeout 1500s -parallel $(TEST_POSTGRES_PARALLEL) -v
_test-integration-plain:
	$(GO) test $(TEST_INT_PKGS) -tags=integration -count=1 -timeout 300s -v

.PHONY: test-e2e
test-e2e:
	$(GO) test $(TEST_E2E_PKGS) -tags=e2e -count=1 -timeout 300s -v

.PHONY: test-helm
test-helm:
	$(GO) test $(TEST_HELM_PKGS) -tags=helm -count=1 -timeout 60s -v

.PHONY: helm-access-check
helm-access-check: test-helm

.PHONY: test-smoke
test-smoke:
	bash .github/scripts/smoke-tests.sh

# race: the same suites as test-ci (they already run with -race); the name is
# the one contributors expect before a PR.
.PHONY: race
race:
	$(MAKE) -j3 _test-unit _test-postgres _test-integration

# -----------------------------
# RUN
# -----------------------------

# run: the api locally on HTTP_PORT (default 8080), killing a stale listener
# first. Loads .env. Needs `make docker-up` (the consumer queues) and `make migrate`.
.PHONY: run
run:
	@-lsof -ti :$${HTTP_PORT:-8080} | xargs kill -9 2>/dev/null; true
	bash -c 'set -a && source .env && set +a && BUILD_VERSION=$(BUILD_VERSION) $(GO) run ./cmd/server'

# run-job: one CronJob locally, e.g. `make run-job JOB=period-close`.
.PHONY: run-job
run-job:
	bash -c 'set -a && source .env && set +a && $(GO) run ./cmd/jobs --job=$(JOB)'

# run-worker: the worker beside `make run` (ports 8082/9092); one is active.
.PHONY: run-worker
run-worker:
	bash -c 'set -a && source .env && set +a && HTTP_PORT=8082 METRICS_PORT=9092 BUILD_VERSION=$(BUILD_VERSION) $(GO) run ./cmd/worker'

# run-ingest: the ingest process beside `make run` (its own health and metrics ports).
.PHONY: run-ingest
run-ingest:
	bash -c 'set -a && source .env && set +a && HTTP_PORT=8081 METRICS_PORT=9091 BUILD_VERSION=$(BUILD_VERSION) $(GO) run ./cmd/ingest'

# migrate: apply the library schemas and domain migrations to the database in
# MIGRATION_DATABASE_URL (usage_migrate, direct Postgres; see .env-example).
.PHONY: migrate
migrate:
	bash -c 'set -a && source .env && set +a && $(GO) run ./cmd/migrate'

# -----------------------------
# BUILD
# -----------------------------

# build: compile the five commands to bin/ and check that the library packages
# compile. The image builds the same five from one Dockerfile.
.PHONY: build
build:
	@echo "Building binaries..."
	@mkdir -p bin
	$(GO) build -ldflags "-X main.buildVersion=$(BUILD_VERSION)" -o bin/server ./cmd/server
	$(GO) build -ldflags "-s -w" -o bin/migrate ./cmd/migrate
	$(GO) build -ldflags "-X main.buildVersion=$(BUILD_VERSION)" -o bin/ingest ./cmd/ingest
	$(GO) build -ldflags "-X main.buildVersion=$(BUILD_VERSION)" -o bin/worker ./cmd/worker
	$(GO) build -ldflags "-s -w" -o bin/jobs ./cmd/jobs
	@echo "Verifying library packages compile..."
	$(GO) build ./internal/...

# -----------------------------
# DOCKER
# -----------------------------

# docker-up: local infrastructure. Host ports are offset from the sibling
# stacks (PgBouncer 5436, Postgres 5437, Valkey 6385, floci 4571, floci-ui 4506). floci
# creates the SNS/SQS topology and the Glue schemas (scripts/init-floci.sh).
.PHONY: docker-up
docker-up:
	@echo "Starting local PostgreSQL + PgBouncer + Valkey + Floci (SNS/SQS/Glue) + floci-ui..."
	docker compose up -d postgres pgbouncer valkey floci floci-ui

# docker-down: stop and remove the local containers (data is not kept).
.PHONY: docker-down
docker-down:
	@echo "Stopping local containers..."
	docker compose down

# docker-build: build the service image locally (linux/amd64, one image for all
# five commands). Needs GO_PRIVATE_TOKEN for the private modules.
.PHONY: docker-build
docker-build:
	@test -n "$$GO_PRIVATE_TOKEN" || { echo "GO_PRIVATE_TOKEN is empty: export it or run 'gh auth login'"; exit 1; }
	docker build --platform linux/amd64 \
	  --secret id=go_private_token,env=GO_PRIVATE_TOKEN \
	  -t $(APP_NAME):local .

# -----------------------------
# CI
# -----------------------------

# ci: every local gate CI runs, in order: tidy, format, vet, lint, architecture,
# metric rules, invariant scripts, tests with -race and merged coverage, the
# 95 % coverage gate, build. Also run `make metrics-lint`, `make helm-check` and
# `make test-helm` when a metric, alert or the chart changed.
.PHONY: ci
ci: tidy fmt-check vet lint arch-lint check-metrics invariant-checks test-ci coverage-gate build

# coverage-gate: the 95 % statement gate validate-test.yml enforces, run
# locally too so a phase cannot pass `make ci` below it.
.PHONY: coverage-gate
coverage-gate:
	@GITHUB_OUTPUT=/dev/null bash .github/scripts/coverage-gate.sh

# helm-check: lint the chart, render it with the base values and the dev,
# staging and prod overlays (staging and prod with the pipeline values on top),
# kubeconform-validate each render, and promtool-check the alert rules.
# Mirrors what validate-quality.yml runs in CI.
.PHONY: helm-check
helm-check:
	bash .github/scripts/helm-check.sh

# -----------------------------
# COVERAGE
# -----------------------------

# cover: HTML coverage report from the merged coverage.out (runs test-ci first).
.PHONY: cover
cover: test-ci
	$(GO) tool cover -html=coverage.out

# cover-func: per-function coverage in the terminal (runs test-ci first).
.PHONY: cover-func
cover-func: test-ci
	$(GO) tool cover -func=coverage.out

# -----------------------------
# SCHEMA GOVERNANCE
# -----------------------------

# schema-pull: fetch the platform-schemagov image (published linux/amd64 only).
.PHONY: schema-pull
schema-pull:
	docker pull --platform "$(SCHEMA_GOV_PLATFORM)" "$(SCHEMA_GOV_IMAGE)"

# extract-schemas: derive the JSON Schema files for the events this service
# produces and consumes from api/asyncapi.yaml. Commit the result; the codec
# validates against these at enqueue time.
.PHONY: extract-schemas
extract-schemas:
	@echo "Extracting event schemas from api/asyncapi.yaml..."
	docker run --rm --platform "$(SCHEMA_GOV_PLATFORM)" \
	  -v "$(CURDIR)":/workspace \
	  "$(SCHEMA_GOV_IMAGE)" extract \
	  --asyncapi   api/asyncapi.yaml \
	  --schema-dir internal/adapter/outbound/eventbus/schemas
	@echo "Done. Run 'git add internal/adapter/outbound/eventbus/schemas/' to stage."

# schema-validate: extract, then run schema-gov's validation passes (JSON syntax,
# draft meta-schema, enum semantics, coverage of every event).
.PHONY: schema-validate
schema-validate: extract-schemas
	docker run --rm --platform "$(SCHEMA_GOV_PLATFORM)" \
	  -v "$(CURDIR)":/workspace \
	  "$(SCHEMA_GOV_IMAGE)" validate \
	  --asyncapi   api/asyncapi.yaml \
	  --schema-dir internal/adapter/outbound/eventbus/schemas

# schema-diff: backward-compatibility diff of one schema, e.g.
#   make schema-diff CURRENT=old.json PROPOSED=new.json [SCHEMA_NAME=TenantQuotaWarning]
.PHONY: schema-diff
schema-diff:
	@test -n "$(CURRENT)" && test -n "$(PROPOSED)" || { \
	  echo "Usage: make schema-diff CURRENT=<current.json> PROPOSED=<proposed.json>"; \
	  exit 1; \
	}
	docker run --rm --platform "$(SCHEMA_GOV_PLATFORM)" \
	  -v "$(CURDIR)":/workspace \
	  "$(SCHEMA_GOV_IMAGE)" diff \
	  --current     "$(CURRENT)" \
	  --proposed    "$(PROPOSED)" \
	  --schema-name "$(or $(SCHEMA_NAME),$(notdir $(basename $(PROPOSED))))"

# schema-register: register the produced events' schemas in the Glue registry
# (scripts/glue-schemas.sh): create each schema or add a version. `make
# docker-up` already does this in floci; use it after a schema change without
# recreating the containers, or against real AWS (no AWS_ENDPOINT_URL, real
# credentials). Needs the aws CLI and python3.
.PHONY: schema-register
schema-register:
	bash scripts/glue-schemas.sh register

# schema-verify: check that each produced schema's current definition resolves
# to an AVAILABLE version in the registry. This is what the api's codec does at
# start, so run it against an environment before deploying to it (LLD rev 0.6 B-70).
.PHONY: schema-verify
schema-verify:
	bash scripts/glue-schemas.sh verify

# -----------------------------
# CLEAN
# -----------------------------

.coverage:
	@mkdir -p .coverage

# clean: remove build and coverage artefacts.
.PHONY: clean
clean:
	rm -rf bin .coverage
	rm -f coverage.out coverage.html

# -----------------------------
# DOCS
# -----------------------------
# OpenAPI (docs/swagger/) is generated from swag annotations via `make swag`.
# AsyncAPI (api/asyncapi.yaml, from P3) is hand-maintained; event schemas are
# extracted from it (make extract-schemas).

# swag: regenerate docs/swagger/ from the handler annotations; commit the result
# (swag-check and the pre-commit hook fail on drift).
.PHONY: swag
swag:
	@echo "Generating Swagger docs..."
	$(GO) tool swag init \
	  -g swagger_info.go \
	  -d cmd/server,internal/adapter/inbound/http \
	  --output docs/swagger \
	  --parseDependency \
	  --parseInternal
	@python3 scripts/patch-swagger-extensions.py
	@echo "Swagger docs written to docs/swagger/"

# swag-check: fail if regenerating the Swagger docs would change docs/swagger/.
.PHONY: swag-check
swag-check:
	bash .github/scripts/check-swagger-stale.sh

# docs-serve: run the api and print the docs URLs (Swagger UI; /asyncapi).
.PHONY: docs-serve
docs-serve: run
	@echo "Docs available at:"
	@echo "  http://localhost:8080/swagger/index.html — Swagger UI"
