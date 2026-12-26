package nanos3

import (
	"context"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/nanostack-dev/nanostack-framework/core/secret"
)

const (
	opPresignUpload   = "presign_upload"
	opPresignDownload = "presign_download"
	opCheckUpload     = "check_upload"
	// MaxLifetime is the longest life of a presigned address in S3.
	MaxLifetime = 7 * 24 * time.Hour
	// amzDate is the time format of X-Amz-Date.
	amzDate = "20060102T150405Z"
)

// SignedRequest is a request that anyone can send until ExpiresAt, without the
// storage key. URL is a credential: do not log it. The printing methods of the
// type hide its query.
type SignedRequest struct {
	// Method is PUT or GET.
	Method string `json:"method"`
	// URL is the address, on Config.PublicEndpoint.
	URL string `json:"url"`
	// Headers must be sent as they are. The store refuses the request without
	// one of them, or with another value.
	Headers map[string]string `json:"headers"`
	// ExpiresAt is when the store stops accepting the request. A transfer that
	// started before goes on.
	ExpiresAt time.Time `json:"expires_at"`
}

// String returns the method and the address without its query.
func (r SignedRequest) String() string {
	address, _, _ := strings.Cut(r.URL, "?")
	return r.Method + " " + address + "?" + secret.Redacted
}

// GoString is String, for %#v.
func (r SignedRequest) GoString() string { return r.String() }

// Format makes every fmt verb print String.
func (r SignedRequest) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(r.String())) }

// LogValue keeps the signature out of slog.
func (r SignedRequest) LogValue() slog.Value { return slog.StringValue(r.String()) }

// UploadOptions says what an upload address accepts.
type UploadOptions struct {
	// Lifetime is how long the address works, from a second to MaxLifetime.
	Lifetime time.Duration
	// ContentType is the only type that the address accepts. It is required.
	ContentType string
	// Size is the only size in bytes that the address accepts. S3 cannot
	// limit a presigned PUT to a maximum, so the client says its size first,
	// and the service refuses one that is too large. Zero is refused, because
	// a signature cannot bind it: store an empty object with Put.
	Size int64
	// AnySize accepts every size, up to the store's own limit, and then Size
	// must be zero. Call CheckUpload after the upload.
	AnySize bool
	// IfAbsent accepts the upload only while the key has no object. Without
	// it the address can replace the object until it expires, also after
	// CheckUpload.
	IfAbsent bool
}

// PresignUpload signs an address that accepts one object for key. It sends
// nothing: it does not check that the store answers.
//
// The client sends Method to URL with Headers and the body. Its HTTP library
// adds Content-Length, which the signature covers unless AnySize is set.
func (b *Bucket) PresignUpload(ctx context.Context, key string, opts UploadOptions) (SignedRequest, error) {
	full, err := b.objectKey(opPresignUpload, key, keyProblem)
	if err != nil {
		return SignedRequest{}, err
	}
	put := PutOptions{Size: opts.Size, ContentType: opts.ContentType, IfAbsent: opts.IfAbsent}
	why := put.problem()
	switch {
	case why != "":
	case opts.ContentType == "":
		why = "the content type is empty"
	case opts.AnySize && opts.Size != 0:
		why = "AnySize and Size exclude each other"
	case !opts.AnySize && opts.Size <= 0:
		why = "the size is not over 0; set the size of the file, or AnySize"
	default:
		why = lifetimeProblem(opts.Lifetime)
	}
	if why != "" {
		return SignedRequest{}, invalid(opPresignUpload, key, why)
	}
	in := &s3.PutObjectInput{
		Bucket: aws.String(b.cfg.Bucket), Key: aws.String(full),
		ContentType: aws.String(opts.ContentType), IfNoneMatch: put.ifNoneMatch(),
	}
	if !opts.AnySize {
		in.ContentLength = aws.Int64(opts.Size)
	}
	signed, err := b.presign.PresignPutObject(ctx, in, s3.WithPresignExpires(opts.Lifetime))
	if err != nil {
		return SignedRequest{}, storeError(ctx, opPresignUpload, key, err)
	}
	return signedRequest(opPresignUpload, key, signed)
}

// DownloadOptions says what a download address gives.
type DownloadOptions struct {
	// Lifetime is how long the address works, from a second to MaxLifetime.
	Lifetime time.Duration
	// Filename makes a browser save the object under this name, and never show
	// it.
	Filename string
	// ContentType replaces the stored type in the answer. Without a Filename it
	// is required, and it must be a type that runs no script: an image other
	// than SVG, a video, an audio, text/plain or application/json. The stored
	// type is what the client that uploaded said.
	ContentType string
}

// PresignDownload signs an address that gives the content of key. It sends
// nothing: an address for a missing object gives 404.
func (b *Bucket) PresignDownload(ctx context.Context, key string, opts DownloadOptions) (SignedRequest, error) {
	full, err := b.objectKey(opPresignDownload, key, storedKeyProblem)
	if err != nil {
		return SignedRequest{}, err
	}
	why := lifetimeProblem(opts.Lifetime)
	if why == "" {
		why = contentTypeProblem(opts.ContentType)
	}
	disposition := ""
	if opts.Filename != "" && why == "" {
		if disposition = mime.FormatMediaType(
			"attachment",
			map[string]string{"filename": opts.Filename},
		); disposition == "" {
			why = "the file name is not valid"
		}
	}
	if opts.Filename == "" && why == "" && !inert(opts.ContentType) {
		why = "without a file name, the content type must be one that runs no script in a browser"
	}
	if why != "" {
		return SignedRequest{}, invalid(opPresignDownload, key, why)
	}
	signed, err := b.presign.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(b.cfg.Bucket), Key: aws.String(full),
		ResponseContentType: optional(opts.ContentType), ResponseContentDisposition: optional(disposition),
	}, s3.WithPresignExpires(opts.Lifetime))
	if err != nil {
		return SignedRequest{}, storeError(ctx, opPresignDownload, key, err)
	}
	return signedRequest(opPresignDownload, key, signed)
}

// inert reports whether a browser shows the type without running a script. A
// page with scripts would run them on the store's host, which may be the
// service's own.
func inert(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	kind, _, _ := strings.Cut(mediaType, "/")
	switch kind {
	case "video", "audio":
		return true
	case "image":
		return !strings.Contains(mediaType, "xml")
	}
	return mediaType == "text/plain" || mediaType == "application/json"
}

func lifetimeProblem(lifetime time.Duration) string {
	if lifetime < time.Second || lifetime > MaxLifetime {
		return "the lifetime is not between 1 second and 7 days"
	}
	return ""
}

// signedRequest keeps the headers that the client must set. Its HTTP library
// sets the host and the length itself, and a browser refuses to set them.
func signedRequest(op, key string, signed *v4.PresignedHTTPRequest) (SignedRequest, error) {
	u, err := url.Parse(signed.URL)
	if err != nil {
		return SignedRequest{}, &Error{Op: op, Key: key, Kind: ErrRejected, detail: "the signed address is not a URL"}
	}
	query := u.Query()
	start, dateErr := time.Parse(amzDate, query.Get("X-Amz-Date"))
	seconds, expiresErr := strconv.Atoi(query.Get("X-Amz-Expires"))
	if dateErr != nil || expiresErr != nil {
		return SignedRequest{}, &Error{
			Op:     op,
			Key:    key,
			Kind:   ErrRejected,
			detail: "the signed address has no lifetime",
		}
	}
	headers := map[string]string{}
	for name := range signed.SignedHeader {
		if name = http.CanonicalHeaderKey(name); name != "Host" && name != "Content-Length" {
			headers[name] = signed.SignedHeader.Get(name)
		}
	}
	return SignedRequest{
		Method: signed.Method, URL: signed.URL, Headers: headers,
		ExpiresAt: start.Add(time.Duration(seconds) * time.Second),
	}, nil
}

// UploadLimits is what CheckUpload accepts.
type UploadLimits struct {
	// MaxSize is the largest size in bytes. Zero does not check it.
	MaxSize int64
	// ContentType is the expected type. Empty does not check it.
	ContentType string
}

// CheckUpload describes the object that a client uploaded to a presigned
// address, and fails with ErrUploadMismatch when it breaks the limits. It fails
// with ErrNotFound when the client did not upload. It does not delete the
// object, and it does not read the content: a client can name any type.
func (b *Bucket) CheckUpload(ctx context.Context, key string, limits UploadLimits) (Object, error) {
	if limits.MaxSize < 0 {
		return Object{}, invalid(opCheckUpload, key, "the largest size is negative")
	}
	found, err := b.head(ctx, opCheckUpload, key)
	if err != nil {
		return Object{}, err
	}
	detail := ""
	switch {
	case limits.MaxSize > 0 && found.Size > limits.MaxSize:
		detail = fmt.Sprintf("it has %d bytes, the limit is %d", found.Size, limits.MaxSize)
	case limits.ContentType != "" && !strings.EqualFold(limits.ContentType, found.ContentType):
		detail = fmt.Sprintf("its type is %q, want %q", found.ContentType, limits.ContentType)
	}
	if detail != "" {
		return found, &Error{Op: opCheckUpload, Key: key, Kind: ErrUploadMismatch, detail: detail}
	}
	return found, nil
}
