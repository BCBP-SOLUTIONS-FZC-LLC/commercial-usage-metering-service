package s3source

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/domain"
)

type fakeS3 struct {
	in   *s3.GetObjectInput
	body string
	size *int64
	err  error
}

func (f *fakeS3) GetObject(_ context.Context, in *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	f.in = in
	if f.err != nil {
		return nil, f.err
	}
	return &s3.GetObjectOutput{Body: io.NopCloser(strings.NewReader(f.body)), ContentLength: f.size}, nil
}

// The export is read from s3://bucket/key; an oversized one is refused, never
// truncated.
func TestOpen(t *testing.T) {
	ctx := context.Background()
	f := &fakeS3{body: "a,b\n"}
	r, err := New(f).Open(ctx, "s3://recon/2026/10/bedrock.csv")
	require.NoError(t, err)
	b, err := io.ReadAll(r)
	require.NoError(t, err)
	require.NoError(t, r.Close())
	assert.Equal(t, "a,b\n", string(b))
	assert.Equal(t, "recon", aws.ToString(f.in.Bucket))
	assert.Equal(t, "2026/10/bedrock.csv", aws.ToString(f.in.Key))

	for _, ref := range []string{"recon/x", "s3://", "s3://recon/", "s3:///x"} {
		_, err := New(f).Open(ctx, ref)
		assert.ErrorIs(t, err, domain.ErrInvalidSource, ref)
	}
	_, err = New(&fakeS3{err: errors.New("NoSuchKey")}).Open(ctx, "s3://recon/x")
	assert.Error(t, err)
	big := int64(MaxSize + 1)
	_, err = New(&fakeS3{size: &big}).Open(ctx, "s3://recon/x")
	assert.ErrorIs(t, err, domain.ErrInvalidSource)

	c := &capped{r: io.NopCloser(strings.NewReader("0123456789")), left: 4}
	_, err = io.ReadAll(c)
	assert.ErrorIs(t, err, domain.ErrInvalidSource, "no Content-Length: the read itself stops")
}
