// Package s3source reads the provider usage export for reconciliation from
// the S3 reconciliation bucket (LLD §8.11, §10.2: read only).
package s3source

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// Getter is the one S3 call used (s3.Client implements it).
type Getter interface {
	GetObject(ctx context.Context, in *s3.GetObjectInput, opts ...func(*s3.Options)) (*s3.GetObjectOutput, error)
}

// MaxSize bounds the export read (a month of per-day, per-model rows is far
// smaller).
const MaxSize = 64 << 20

// Source implements port.ReconSource over GetObject.
type Source struct{ s3 Getter }

var _ port.ReconSource = Source{}

// New wraps an S3 client.
func New(c Getter) Source { return Source{s3: c} }

// Open fetches s3://bucket/key. The service has already checked the bucket.
func (s Source) Open(ctx context.Context, ref string) (io.ReadCloser, error) {
	rest, ok := strings.CutPrefix(ref, "s3://")
	bucket, key, _ := strings.Cut(rest, "/")
	if !ok || bucket == "" || key == "" {
		return nil, fmt.Errorf("%w: %q is not s3://bucket/key", domain.ErrInvalidSource, ref)
	}
	out, err := s.s3.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	if err != nil {
		return nil, err
	}
	if out.ContentLength != nil && *out.ContentLength > MaxSize {
		_ = out.Body.Close()
		return nil, fmt.Errorf("%w: export is %d bytes (max %d)", domain.ErrInvalidSource, *out.ContentLength, MaxSize)
	}
	return &capped{r: out.Body, left: MaxSize}, nil
}

// capped fails the read past MaxSize instead of truncating, so an oversized
// export is never reconciled in part.
type capped struct {
	r    io.ReadCloser
	left int64
}

func (c *capped) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.left -= int64(n)
	if c.left < 0 {
		return n, fmt.Errorf("%w: export larger than %d bytes", domain.ErrInvalidSource, MaxSize)
	}
	return n, err
}

func (c *capped) Close() error { return c.r.Close() }
