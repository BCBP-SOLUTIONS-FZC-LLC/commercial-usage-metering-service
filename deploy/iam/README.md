# AWS IAM policy for commercial-usage-metering

This directory holds the reference IAM policy for the service's IRSA role. The application doesn't create the role; platform Terraform owns it. Copy `policy.json` into the Terraform module and fill in the placeholders.

The role is assumed by the ServiceAccount `commercial-usage-metering` in namespace `commercial`. Every pod runs as that ServiceAccount (LLD §13.1), including the migrate hook, which makes no AWS call. The ARN is not kept in any values file: the deploy pipeline sets it from the GitHub environment variable `USAGE_METERING_IRSA_ROLE_ARN` (`release.yml`):

```yaml
serviceAccount:
  annotations:
    eks.amazonaws.com/role-arn: arn:aws:iam::<account-id>:role/commercial-usage-metering
```

For `APP_ENV` `staging` and `prod`, the chart refuses to render when the annotation is missing, isn't an IAM role ARN, or carries the placeholder account `000000000000`. The same applies to `networkPolicy.postgresCIDRs` (`USAGE_METERING_POSTGRES_CIDRS`).

## What the service needs

| Sid | Who | Actions | Purpose | LLD |
|---|---|---|---|---|
| `PublishUsageEvents` | api (outbox runner) | SNS `Publish`, `GetTopicAttributes` | Quota events and `UsagePeriodClosed` to `usage-events` | §7.2 |
| `ConsumeQueues` | ingest (`gateway-usage-q`); api (`entitlement-usage-q`, `tenant-usage-q`, `membership-usage-q`); jobs (`GetQueueAttributes` on `gateway-usage-q`, the close's watermark) | SQS receive, delete, attributes, visibility | The usage feed and the envelope consumers. `GetQueueAttributes` also feeds `platform_queue_depth` for the api's queues | §7.3, §8.6 |
| `ForwardToDeadLetterQueues` | api, ingest | SQS `SendMessage` on the DLQs | Rejected envelopes (api) and rejected feed records (ingest) go to the DLQ; `GetQueueAttributes` feeds `platform_dlq_depth` (api, `SQS_QUEUE_DEPTH_INTERVAL`) | §7.3 |
| `GlueSchemaRegistryReadOnly` | api | Glue read | The encode codec resolves the produced schemas in `usage-events` at start-up | §7.2 |
| `ReadReconciliationExports` | api | S3 `GetObject` on the reconciliation bucket | UM-O2 reads Finance's CUR export (`RECON_SOURCE_BUCKET`). Production: `finance-bedrock-reconciliation`; dev and staging: their own anonymised bucket (FN-C) | §8.11 |

## Not needed

- **No S3 write, no `ListBucket`.** UM-O2 reads only the key it is given.
- **No Secrets Manager or SSM.** Secrets come from OpenBao through External Secrets Operator; the operator's identity reads them.
- **No CloudWatch.** Metrics are scraped (ServiceMonitor) or pushed to the Pushgateway (CronJobs). Logs go to stdout.
- **Nothing on the rate-limit Valkey or Entitlements.** Those are in-cluster (read-only Valkey ACL user, mesh mTLS).

**Network path (go-live check).** The NetworkPolicies admit HTTPS to public addresses by default. If SNS, SQS, Glue, S3 or STS are reached through VPC interface endpoints (private addresses), set `networkPolicy.awsEndpointCIDRs` (`USAGE_METERING_AWS_ENDPOINT_CIDRS`).
