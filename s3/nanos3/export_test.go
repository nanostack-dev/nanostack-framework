package nanos3

import (
	"context"
	"crypto/tls"
	"log/slog"
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// ExpireHealth forgets the last passed health check.
func ExpireHealth(b *Bucket) { b.healthy.Store(nil) }

// OpenUploads counts the multipart uploads in progress.
func OpenUploads(t *testing.T, b *Bucket) int {
	t.Helper()
	out, err := b.api.ListMultipartUploads(t.Context(), &s3.ListMultipartUploadsInput{
		Bucket: aws.String(b.cfg.Bucket), Prefix: optional(b.prefix),
	})
	if err != nil {
		t.Fatal(err)
	}
	return len(out.Uploads)
}

// StartUpload starts a multipart upload and leaves it, as a killed process
// does.
func StartUpload(t *testing.T, b *Bucket, key string) {
	t.Helper()
	_, err := b.api.CreateMultipartUpload(t.Context(), &s3.CreateMultipartUploadInput{
		Bucket: aws.String(b.cfg.Bucket), Key: aws.String(b.prefix + key),
	})
	if err != nil {
		t.Fatal(err)
	}
}

// FullKey returns the bucket and the key in it, as a copy source.
func FullKey(b *Bucket, key string) string { return b.cfg.Bucket + "/" + b.prefix + key }

// NewTrusting is NewBucket for a test server with its own certificate.
func NewTrusting(ctx context.Context, cfg Config, conf *tls.Config) (*Bucket, error) {
	cfg = cfg.withDefaults()
	client := newHTTPClient(cfg.RequestTimeout)
	if attempts, ok := client.Transport.(*attemptTransport); ok {
		if base, isHTTP := attempts.base.(*http.Transport); isHTTP {
			base.TLSClientConfig = conf
		}
	}
	return newBucket(ctx, cfg, client, slog.New(slog.DiscardHandler), nil)
}
