# .githooks

Local git hooks that run the gates CI would otherwise run later, so a commit or push CI would reject never leaves the machine. They are plain shell, kept in the repo, and **installed as copies** by `make setup` or `make install-hooks` (re-run it after a hook changes).

```bash
make install-hooks      # copies every hook below into .git/hooks
```

| Hook | When | Time | Runs |
|---|---|---|---|
| [`pre-commit`](pre-commit) | `git commit` | instant for docs, ~15 s with Go changes | branch, secrets and migration guards; then the Go gates |
| [`commit-msg`](commit-msg) | `git commit`, after the message is written | instant | the commit style in `CONTRIBUTING.md` |
| [`pre-push`](pre-push) | `git push` | a few minutes (Docker image build) | protected-branch guard, then the Trivy image scan |

Everything the hooks run is also a `make` target and a CI gate, so skipping a hook only moves the failure to the pull request.

## pre-commit

1. **Branch.** Refuses a commit on `main`: branch first (`feat/…`, `fix/…`, `docs/…`, `test/…`, `chore/…`) and open a PR. Override: `ALLOW_COMMIT_ON_MAIN=1 git commit`.
2. **Secrets.** Refuses a staged `.env` or `.go_private_token`. Both are git-ignored; edit `.env-example` instead.
3. **Migrations.** Refuses to modify, rename or delete a migration that is already on `origin/main` (`internal/adapter/outbound/postgres/migrations/*.sql`): a shipped migration may have run in an environment, so schema changes are a **new** `NNNNNN_<name>.{up,down}.sql` (MIG-1). This is the same rule as the Claude Code guard hook, for edits made outside it.
4. **Go gates**, only when a Go file, `go.mod`/`go.sum`, `.golangci.yml`, `.go-arch-lint.yml`, `api/`, `docs/swagger/` or `scripts/check-metrics.sh` is staged (a docs-only or chart-only commit skips them):

   | Gate | Target | Catches |
   |---|---|---|
   | tidy | `make tidy` | a stale `go.mod` / `go.sum` |
   | format | `make fmt-check` | unformatted Go |
   | lint | `make lint` | `golangci-lint` including the platform-library `forbidigo` rules (no `slog`, `prometheus` registration, pgx/pgconn, raw SQS) |
   | architecture | `make arch-lint` | layer and vendor violations (LLD §3.2) |
   | invariants | `make invariant-checks` | RLS-6 GUC binding, USG-INV-12 Valkey read-only, database, outbox and events isolation |
   | metrics | `make check-metrics` | metric names, labels, suffixes, tiers |
   | Swagger | `.github/scripts/check-swagger-stale.sh` | `docs/swagger/` out of date with the handler annotations |
5. **CHANGELOG reminder** (never blocks): when `internal/`, `cmd/`, `api/` or `deploy/` is staged without `CHANGELOG.md`, it prints a note, because `changelog-check.yml` fails the PR without an `[Unreleased]` entry.

Not in the hook, because it is slower or needs services: the test suites (`make test-unit`, `make test-postgres`), the coverage gate, `make metrics-lint`, `make helm-check` and `make test-helm`. Run those before a PR (`make ci` covers most).

## commit-msg

- **Blocks** an empty subject.
- **Warns** when the subject is longer than 72 characters, or when there is no blank line between the subject and the body.
- Leaves `Merge`, `Revert`, `fixup!`, `squash!` and `amend!` messages alone.

Style: a short imperative subject saying the *why*; reference the LLD section, invariant or `B-n` in the body when it helps (see `CONTRIBUTING.md`, Commit style).

## pre-push

1. **Protected branch.** Refuses a push to `refs/heads/main`: push a branch and open a PR. Override: `ALLOW_PUSH_MAIN=1 git push`. Not affected by `SKIP_TRIVY`.
2. **Full gate (opt-in).** `PREPUSH_FULL=1 git push` runs `make ci` first.
3. **Trivy.** Builds the image and scans it for CRITICAL/HIGH/UNKNOWN CVEs with a fix (`make trivy`), the same check as CI's "Trivy CVE scan" job. Needs Docker, `trivy`, and `GO_PRIVATE_TOKEN` (or `gh auth login`). A cold cache takes a few minutes.

A push that only **deletes** remote refs (`git push origin --delete <branch>`) is skipped entirely: nothing is uploaded, so there is no image to check.

## Skipping, on purpose

| Switch | Skips |
|---|---|
| `git commit --no-verify` | `pre-commit` and `commit-msg` for this commit |
| `git push --no-verify` | `pre-push` for this push, the protected-branch guard included |
| `ALLOW_COMMIT_ON_MAIN=1` | only the commit-on-main guard |
| `ALLOW_PUSH_MAIN=1` | only the push-to-main guard |
| `SKIP_TRIVY=1` | only the Trivy scan |

CI runs the same gates, so a skipped hook is caught at the PR. Use the switches for a release commit or an emergency, not as a habit.

## Changing a hook

1. Edit the file here, keep it POSIX-ish bash that also works on macOS (bash 3.2): no associative arrays, no `mapfile`.
2. Keep every check a `make` target or a script CI also runs; a hook-only check drifts from CI.
3. Test it in a scratch repository with a stub `make` (the hook's branch, secret and migration logic does not need the real gates), then re-run `make install-hooks`.
4. Update this file, and `CONTRIBUTING.md` (Development setup) if the behaviour contributors see changes.
