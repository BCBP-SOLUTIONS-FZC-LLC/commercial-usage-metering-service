package service

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFailureReason_RedactsStorageDetail(t *testing.T) {
	err := errors.New(`operation error S3: GetObject, https response error StatusCode: 403, RequestID: ABC123XYZ, ` +
		`api error AccessDenied: User: arn:aws:sts::123456789012:assumed-role/usage-metering/pod is not authorized ` +
		`on https://finance-bedrock-reconciliation.s3.ap-south-1.amazonaws.com/2026/11/x.csv`)
	got := failureReason(err)
	for _, leak := range []string{"ABC123XYZ", "arn:aws", "123456789012", "https://", "amazonaws"} {
		assert.NotContains(t, got, leak)
	}
	assert.Contains(t, got, "AccessDenied", "the useful part stays")
	assert.Contains(t, got, "[redacted]")
}

func TestFailureReason_Cut(t *testing.T) {
	assert.Len(t, []rune(failureReason(errors.New(strings.Repeat("é", 900)))), 500)
	assert.Equal(t, "export is missing column model_id", failureReason(errors.New("export is missing column model_id")))
}
