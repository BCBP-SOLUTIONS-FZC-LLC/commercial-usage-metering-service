# Usage & Metering — Follow-up to Retrieval & Generation (AI team): `usage-rag-q` still has no Glue decoding

| Field | Value |
|---|---|
| From | Commercial Team (Usage & Metering) |
| To | AI team — Retrieval & Generation |
| Date | 3 December 2026 |
| Checked | `llm-retrieval-generation` @ `18cf335`; eventcommon 0.4.0 (`uv.lock`) |
| Follows | `2026-12-01-retrieval-generation.md` |

## `glue=True` on `usage-rag-q`: fixed and merged in your PR #32 (`99db4f5`)

We made the change in your repo as `llm-retrieval-generation` PR #32 (branch `fix/usage-queue-glue-decoding`); it is merged on your main at `99db4f5` (`runtime.py:66` has `glue=True`). The description below is the problem as found at `18cf335` and the three edits the PR contains.

As found at `18cf335` (nothing had changed since 1 December), `src/rag/infrastructure/events/runtime.py:61` still builds the `usage-rag-q` consumer without a codec (`QueueSpec.glue` defaults to `False`, line 38), and `tests/unit/test_events_runtime.py:48-58` pins that state: `test_six_queues_with_glue_decoding_on_the_iam_queue_only` asserts only `membership-rag-q` has `glue`. `docs/implementation-plan.md:114` ("`GlueDecodeCodec` on the two IAM queues only (LD-75)") predates our `usage-events` carrying `dataschema`.

The three changes, all in the merged PR:

1. `QueueSpec("usage-rag-q", "usage_queue_url", c.CONSUMER_QUOTA_RESUME, h.quota_resume, glue=True)`.
2. The test's expected set becomes `{"membership-rag-q", "usage-rag-q"}`.
3. `implementation-plan.md:114` names three queues.

**Done when** the sample below reaches `quota_resume` with `resource = "llm_tokens"`.

## The sample you asked for

`internal/adapter/outbound/eventbus/testdata/tenant_quota_restored_glue_envelope.json` in our repo (pinned by `TestQuotaRestoredGlueEnvelope_Sample`). It is the envelope as it sits on the queue after raw delivery: `dataschema` set, `data` a base64 string of the Glue-framed JSON (header `0x03 0x00`, a 16-byte schema version id, then the payload). Our test decodes it with platform-events' `GlueDecodeCodec` and gets the payload back unchanged.

The schema version id in it is a fake registry's, so it is illustrative. A real one comes from registry `usage-events`; the decode codec ignores the id.

## Answer to your open question: the `resource` value

A token quota is `llm_tokens`. The other value we emit is `api_requests`, which your handler rightly ignores. Your `TOKEN_QUOTA_RESOURCES = {"tokens", "llm_tokens"}` can narrow to `{"llm_tokens"}`; `docs/reply-to-usage-metering-um-oq.md:116` and `implementation-plan.md:191` can drop the question.

## Not verified by either side

- eventcommon 0.4.0 against platform-events v2.4.0 envelope wire format: run the sample above through your `SQSConsumer` in a test to close it.
- The `usage-rag-q` subscription (`EventType = TenantQuotaRestored`, raw delivery) is Platform's to provision; neither repo defines it.
