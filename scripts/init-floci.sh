#!/usr/bin/env bash
# Local SNS/SQS for docker compose (floci). Mirrors LLD §7.1:
#   produced topic  usage-events
#   owned queues    gateway-usage-q, entitlement-usage-q, tenant-usage-q,
#                   membership-usage-q, each with a -dlq (maxReceiveCount 5)
#   upstream topics model-gateway-usage (proposed, LD-104), entitlement-events,
#                   iam-tenant-events, iam-membership-events — created here so the
#                   subscriptions exist locally; in AWS they belong to their owners.
# The Glue registry `usage-events` and its schemas arrive with the first
# produced event (phase P3).
set -euo pipefail

REGION="${FLOCI_DEFAULT_REGION:-ap-south-1}"
ACCOUNT="${FLOCI_DEFAULT_ACCOUNT_ID:-000000000000}"
aws_() { aws --region "$REGION" "$@"; }

topic_arn() { echo "arn:aws:sns:${REGION}:${ACCOUNT}:$1"; }

for t in usage-events model-gateway-usage entitlement-events iam-tenant-events iam-membership-events; do
  aws_ sns create-topic --name "$t" >/dev/null
done

subscribe() { # queue topic
  local q="$1" topic="$2"
  local dlq_url dlq_arn q_url q_arn
  dlq_url=$(aws_ sqs create-queue --queue-name "${q}-dlq" --query QueueUrl --output text)
  dlq_arn=$(aws_ sqs get-queue-attributes --queue-url "$dlq_url" --attribute-names QueueArn --query Attributes.QueueArn --output text)
  q_url=$(aws_ sqs create-queue --queue-name "$q" \
    --attributes "{\"RedrivePolicy\":\"{\\\"deadLetterTargetArn\\\":\\\"${dlq_arn}\\\",\\\"maxReceiveCount\\\":\\\"5\\\"}\"}" \
    --query QueueUrl --output text)
  q_arn=$(aws_ sqs get-queue-attributes --queue-url "$q_url" --attribute-names QueueArn --query Attributes.QueueArn --output text)
  aws_ sns subscribe --topic-arn "$(topic_arn "$topic")" --protocol sqs \
    --notification-endpoint "$q_arn" --attributes RawMessageDelivery=true >/dev/null
}

subscribe gateway-usage-q     model-gateway-usage
subscribe entitlement-usage-q entitlement-events
subscribe tenant-usage-q      iam-tenant-events
subscribe membership-usage-q  iam-membership-events

echo "floci: usage-metering topics and queues ready"
