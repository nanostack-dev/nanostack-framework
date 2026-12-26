package nanos3

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/ratelimit"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

const (
	dialTimeout  = 10 * time.Second
	maxBackoff   = 5 * time.Second
	maxIdleConns = 32
)

// newClient returns the SDK client of one endpoint. It reads no AWS_*
// variable and no shared config file: Config is the whole configuration.
func newClient(cfg Config, endpoint string, client *http.Client) *s3.Client {
	return s3.New(s3.Options{
		BaseEndpoint: aws.String(endpoint),
		Region:       cfg.Region,
		UsePathStyle: cfg.PathStyle,
		Credentials:  credentials.NewStaticCredentialsProvider(cfg.AccessKeyID, cfg.SecretAccessKey.Reveal(), ""),
		HTTPClient:   client,
		// The default sends a CRC32 with every upload, which some stores
		// refuse. The signature already covers the SHA-256 of the body.
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
		Retryer: retry.NewStandard(func(o *retry.StandardOptions) {
			o.MaxAttempts = cfg.MaxAttempts
			o.MaxBackoff = maxBackoff
			// MaxAttempts is the bound. The SDK's token bucket would also
			// stop the retries of one caller because of another one.
			o.RateLimiter = ratelimit.None
			o.Retryables = append(o.Retryables, retry.IsErrorRetryableFunc(retryUnavailable))
		}),
	})
}

// retryUnavailable retries every answer that this package calls
// ErrUnavailable, such as 520 of a proxy, which the SDK's own list leaves out.
func retryUnavailable(err error) aws.Ternary {
	if a := answerOf(err); a.status != 0 && a.code != codeNoSuchUpload &&
		errors.Is(kindOf(a.status, a.code, false), ErrUnavailable) {
		return aws.TrueTernary
	}
	return aws.UnknownTernary
}

// withoutRetry sends a request once.
func withoutRetry(o *s3.Options) { o.Retryer = aws.NopRetryer{} }

func newHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Transport: &attemptTransport{timeout: timeout, base: &http.Transport{
			Proxy:             http.ProxyFromEnvironment,
			DialContext:       (&net.Dialer{Timeout: dialTimeout}).DialContext,
			ForceAttemptHTTP2: true,
			// One HTTP/2 connection carries every request. When a proxy drops
			// it without a word, only a ping finds out before every retry
			// has used it.
			HTTP2:                 &http.HTTP2Config{SendPingTimeout: timeout / 4, PingTimeout: timeout / 4},
			MaxIdleConns:          maxIdleConns,
			MaxIdleConnsPerHost:   maxIdleConns,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   dialTimeout,
			ExpectContinueTimeout: time.Second,
		}},
		// A redirect means a wrong endpoint or region, and the signature is
		// not valid for another host. The SDK reports the answer itself.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// timeoutError is the error of an attempt that the store did not answer.
type timeoutError struct{}

func (timeoutError) Error() string   { return "no answer within the request timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

var errAttemptTimeout error = timeoutError{}

// attemptTransport bounds each attempt: the request with its body up to the
// answer's header, then each read of the answer's body. The time that the
// caller takes between two reads does not count.
type attemptTransport struct {
	base    http.RoundTripper
	timeout time.Duration
}

func (t *attemptTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancelCause(req.Context())
	timer := time.AfterFunc(t.timeout, func() { cancel(errAttemptTimeout) })
	resp, err := t.base.RoundTrip(req.WithContext(ctx))
	timer.Stop()
	if err != nil {
		err = timedOut(ctx, err)
		cancel(nil)
		return nil, err
	}
	resp.Body = &guardedBody{ReadCloser: resp.Body, ctx: ctx, cancel: cancel, timeout: t.timeout}
	return resp, nil
}

// CloseIdleConnections lets http.Client.CloseIdleConnections reach the base.
func (t *attemptTransport) CloseIdleConnections() {
	if c, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

type guardedBody struct {
	io.ReadCloser

	ctx     context.Context //nolint:containedctx // The request's own context; it lives as long as the body.
	cancel  context.CancelCauseFunc
	timeout time.Duration
}

func (b *guardedBody) Read(p []byte) (int, error) {
	timer := time.AfterFunc(b.timeout, func() { b.cancel(errAttemptTimeout) })
	defer timer.Stop()
	n, err := b.ReadCloser.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		err = timedOut(b.ctx, err)
	}
	return n, err
}

func (b *guardedBody) Close() error {
	defer b.cancel(nil)
	return b.ReadCloser.Close()
}

// timedOut returns errAttemptTimeout when the timer ended ctx, else err.
func timedOut(ctx context.Context, err error) error {
	if errors.Is(context.Cause(ctx), errAttemptTimeout) {
		return errAttemptTimeout
	}
	return err
}
