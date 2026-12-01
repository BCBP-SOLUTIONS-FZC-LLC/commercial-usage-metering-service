# Reply: Finance and Product to Usage & Metering, reconciliation export (UM-OQ-13) and P-4A

| Field | Value |
|---|---|
| **To** | Commercial Team (Usage & Metering) |
| **From** | Finance; Product (FN-E) |
| **Date** | 1 December 2026 |
| **Replying to** | `usage-metering-note-to-finance-reconciliation-export.md` (1 Dec 2026) |
| **Our follow-up** | `usage-metering-note-to-finance-reconciliation-follow-up.md` (four points, below) |

## Decisions and what we did

| # | Decision | Our side |
|---|---|---|
| FN-A | Columns `usage_date` (UTC day or timestamp), `model_id`, `input_tokens`, `output_tokens` (integers ≥ 0). Other columns ignored; names case-sensitive; a missing column fails the import; rows for the same day and model are summed | **Matches the build.** It is now the default (no longer provisional); B-55 |
| FN-B | One full month is enough for sign-off: at least three models, zero-usage days omitted, one model several times a day, production-shaped (values may be anonymised) | Waiting for the file |
| FN-C | Bucket `finance-bedrock-reconciliation`, key `yyyy/mm/bedrock-usage-export-YYYY-MM.csv`. Finance owns production and retention; we read only | Recorded (B-55, `.env-example`). P8 sets the bucket and read access. **Follow-up 3:** re-running a month needs a new key |
| FN-D | Provider model ids are the system of record. First map: `anthropic.claude-sonnet-*`, `anthropic.claude-opus-*`, `amazon.nova-lite-*`, `amazon.nova-pro-*`, `amazon.nova-premier-*`, `meta.llama-*`, `mistral.*`, `cohere.*`. Suffix wildcards only; unknown ids become `unmapped_model` findings; new families need Product approval | **Built:** suffix-wildcard matching, exact key first, else the longest prefix. **Follow-up 2:** the backend names in the map are display names, not our feed's values |
| FN-E-1 | A tenant that converts in the same month it exhausts its add-on is excluded from P-4A | **Matches the build** (B-61) |
| FN-E-2 | Only purchased capacity counts. Operator, support, goodwill, fraud-remediation and promotional grants are excluded | **Follow-up 4:** our data can't tell them apart |
| Threshold | `threshold = MAX(2 % of provider tokens, 1,000,000)`; a finding only when `|delta| > threshold` | **Not applied. Follow-up 1:** this conflicts with HLD v0.73 FN-1 ("2 % **or** 1,000,000") |
| Closure | UM-OQ-13 closes once FN-A to FN-E are agreed and an end-to-end run completes with no schema or mapping errors | Agreed |
