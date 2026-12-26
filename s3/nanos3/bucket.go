package nanos3

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/nanostack-dev/nanostack-framework/core/log"
	"github.com/nanostack-dev/nanostack-framework/core/nano"
)

const (
	// startTimeout bounds the check of NewBucket.
	startTimeout = 15 * time.Second
	// healthyFor is how long a passed health check stands. A provider bills
	// each request, and a load balancer probes every few seconds.
	healthyFor = 30 * time.Second
	tracerName = "github.com/nanostack-dev/nanostack-framework/s3/nanos3"
)

// Module provides *Bucket.
var Module = nano.Module(
	"s3",
	nano.Providers(NewBucket),
) //nolint:gochecknoglobals // A nano module is a package-level value.

// Bucket is one bucket of an S3 store. It is safe for concurrent use. It is a
// nano Stopper, which closes the idle connections, and a HealthChecker.
type Bucket struct {
	cfg     Config
	prefix  string // KeyPrefix with its slash, or "".
	api     *s3.Client
	presign *s3.PresignClient
	http    *http.Client
	logger  *slog.Logger
	tracer  trace.Tracer
	healthy atomic.Pointer[time.Time] // The last passed check, with its monotonic clock.
}

// Object describes a stored object.
type Object struct {
	// Key is the caller's key, without KeyPrefix.
	Key string
	// Size is the size of the whole object in bytes.
	Size int64
	// ContentType is empty in a listing: S3 does not list it.
	ContentType string
	// ETag identifies this version of the content. It has quotes and is not
	// always a hash. PutOptions.IfMatch takes it.
	ETag string
	// LastModified is zero in the answer of Put.
	LastModified time.Time
}

// NewBucket checks cfg, then asks the store for one key. A wrong setting, a
// refused key and a missing bucket fail the build. So does a store that does
// not answer, unless cfg.Required is false.
//
// A nil tp records no span.
func NewBucket(ctx context.Context, cfg Config, logger *slog.Logger, tp trace.TracerProvider) (*Bucket, error) {
	cfg = cfg.withDefaults()
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return newBucket(ctx, cfg, newHTTPClient(cfg.RequestTimeout), logger, tp)
}

func newBucket(
	ctx context.Context, cfg Config, client *http.Client, logger *slog.Logger, tp trace.TracerProvider,
) (*Bucket, error) {
	if tp == nil {
		tp = noop.NewTracerProvider()
	}
	b := &Bucket{
		cfg:     cfg,
		api:     newClient(cfg, cfg.Endpoint, client),
		presign: s3.NewPresignClient(newClient(cfg, cfg.PublicEndpoint, client)),
		http:    client,
		logger:  logger.With(slog.String(log.KeyComponent, "s3"), slog.String("bucket", cfg.Bucket)),
		tracer:  tp.Tracer(tracerName),
	}
	if cfg.KeyPrefix != "" {
		b.prefix = cfg.KeyPrefix + "/"
	}
	b.logger.InfoContext(ctx, "connecting to object storage", slog.String("endpoint", cfg.Endpoint))
	startCtx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	err := b.probe(startCtx, "start")
	if errors.Is(err, ErrUnavailable) && !cfg.Required && ctx.Err() == nil {
		b.logger.WarnContext(ctx, "object storage does not answer; starting without it", log.Err(err))
		return b, nil
	}
	if err != nil {
		client.CloseIdleConnections()
		return nil, fmt.Errorf("%w: %s", err, b.startHint(err))
	}
	return b, nil
}

// startHint says what to check when the first request fails.
func (b *Bucket) startHint(err error) string {
	switch {
	case errors.Is(err, ErrAccessDenied):
		return "check access_key_id, secret_access_key and region, and that the key may list the bucket"
	case errors.Is(err, ErrBucketNotFound):
		return fmt.Sprintf("bucket %q must exist at %s; this module does not create it", b.cfg.Bucket, b.cfg.Endpoint)
	case errors.Is(err, ErrUnavailable):
		return "check that endpoint " + b.cfg.Endpoint + " is right and reachable"
	}
	return "check endpoint " + b.cfg.Endpoint + ", region and path_style"
}

// Stop closes the idle connections. A request in progress goes on.
func (b *Bucket) Stop(context.Context) error {
	b.http.CloseIdleConnections()
	return nil
}

// CheckHealth asks the store for one key, for /readyz. A passed check stands
// for 30 seconds. It always passes when Config.Required is false.
func (b *Bucket) CheckHealth(ctx context.Context) error {
	if !b.cfg.Required {
		return nil
	}
	if last := b.healthy.Load(); last != nil && time.Since(*last) < healthyFor {
		return nil
	}
	return b.probe(ctx, "health")
}

// probe lists one key. It proves the endpoint, the key and the bucket at once,
// and unlike HeadBucket its errors have a code.
func (b *Bucket) probe(ctx context.Context, op string) error {
	_, err := call(ctx, b, op, "", func(ctx context.Context) (*s3.ListObjectsV2Output, error) {
		out, err := b.api.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
			Bucket: aws.String(b.cfg.Bucket), Prefix: optional(b.prefix), MaxKeys: aws.Int32(1),
		})
		if err == nil && aws.ToString(out.Name) != b.cfg.Bucket {
			// Another server that answers 200 to everything would take every
			// Put and store nothing.
			return nil, &Error{Op: op, Kind: ErrRejected, detail: "the answer is not a listing of the bucket"}
		}
		return out, err
	})
	if err == nil {
		now := time.Now()
		b.healthy.Store(&now)
	}
	return err
}

// call runs one operation in a span and turns its error into an *Error.
func call[T any](
	ctx context.Context, b *Bucket, op, key string, fn func(context.Context) (T, error),
) (T, error) {
	spanCtx, end := b.span(ctx, op)
	out, err := fn(spanCtx)
	if err == nil {
		end(nil)
		return out, nil
	}
	failure := storeError(ctx, op, key, err)
	end(failure)
	return out, failure
}

// span starts a child span when ctx has one, as pg/nanopg does. It has no key:
// a key names a tenant.
func (b *Bucket) span(ctx context.Context, op string) (context.Context, func(*Error)) {
	if !trace.SpanContextFromContext(ctx).IsValid() {
		return ctx, func(*Error) {}
	}
	ctx, span := b.tracer.Start(ctx, "s3."+op, trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(
		attribute.String("aws.s3.bucket", b.cfg.Bucket),
	))
	return ctx, func(err *Error) {
		defer span.End()
		if err == nil {
			return
		}
		if err.Status != 0 {
			span.SetAttributes(attribute.Int("http.response.status_code", err.Status))
		}
		if err.Code != "" {
			span.SetAttributes(attribute.String("aws.error.code", err.Code))
		}
		switch {
		case errors.Is(err.Kind, ErrNotFound), errors.Is(err.Kind, ErrPreconditionFailed):
		case err.Kind != nil:
			span.SetStatus(codes.Error, err.Kind.Error())
		case errors.Is(err.cause, context.Canceled):
			span.SetStatus(codes.Error, context.Canceled.Error())
		default: // The text of the caller's reader may hold a key.
			span.SetStatus(codes.Error, "the body could not be read")
		}
	}
}

// optional returns nil for "", which leaves the parameter out of the request.
func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
