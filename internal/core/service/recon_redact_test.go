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
	for _, leak := range []string{"ABC123XYZ", "arn:aws", "https://", "amazonaws"} {
		assert.NotContains(t, got, leak)
	}
	assert.Contains(t, got, "AccessDenied", "the useful part stays")
	assert.Contains(t, got, "[redacted]")
}

func TestFailureReason_KeepsOrdinaryNumbers(t *testing.T) {
	got := failureReason(errors.New("row 123456789012 of 12 has request id missing"))
	assert.Contains(t, got, "123456789012", "a bare 12-digit number is not an account id")
	assert.Contains(t, got, "request id missing")
}

func TestFailureReason_Cut(t *testing.T) {
	assert.Len(t, []rune(failureReason(errors.New(strings.Repeat("é", 900)))), 500)
	assert.Equal(t, "export is missing column model_id", failureReason(errors.New("export is missing column model_id")))
}

// A NUL in an error text would make platform-audit drop the AL-5 entry.
func TestFailureReason_DropsNUL(t *testing.T) {
	got := failureReason(errors.New("parse\x00 error at row 3"))
	if strings.ContainsRune(got, 0) || got != "parse error at row 3" {
		t.Fatalf("got %q", got)
	}
}
