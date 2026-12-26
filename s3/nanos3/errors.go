package nanos3

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// The kinds of error. Test for them with errors.Is.
var (
	// ErrNotFound means that no object has the key. A Head cannot tell a
	// missing bucket from a missing key, because S3 sends no body.
	ErrNotFound = errors.New("object not found")
	// ErrBucketNotFound means that the bucket does not exist.
	ErrBucketNotFound = errors.New("bucket not found")
	// ErrPreconditionFailed means that the object exists (IfAbsent) or that
	// its ETag is another one (IfMatch).
	ErrPreconditionFailed = errors.New("precondition failed")
	// ErrAccessDenied means that the store refused the key, the signature or
	// the permission.
	ErrAccessDenied = errors.New("access denied")
	// ErrUnavailable means that the store did not answer, or answered that it
	// cannot now. Every attempt is used up. A write may still have happened.
	ErrUnavailable = errors.New("store unavailable")
	// ErrFull means that the store has no space left, or that a quota is used
	// up. Nothing was stored.
	ErrFull = errors.New("store full")
	// ErrInvalidRange means that the object has no byte in the range. An
	// empty object has no range at all.
	ErrInvalidRange = errors.New("range not satisfiable")
	// ErrRejected means that the store refused the request for another
	// reason. The message has its code.
	ErrRejected = errors.New("request rejected")
	// ErrInvalidArgument means that the call is wrong: a key, a size or an
	// option. Nothing was sent.
	ErrInvalidArgument = errors.New("invalid argument")
	// ErrSizeMismatch means that the body has another size than PutOptions
	// says. Nothing was stored.
	ErrSizeMismatch = errors.New("the body does not have the declared size")
	// ErrUploadMismatch means that CheckUpload found an object that is larger,
	// or has another content type, than the limits allow.
	ErrUploadMismatch = errors.New("the upload does not match its limits")
	// ErrInvalidConfig wraps every wrong setting that NewBucket finds.
	ErrInvalidConfig = errors.New("nanos3: invalid config")
)

// codeNoSuchUpload is the S3 code of a multipart upload that is gone.
const codeNoSuchUpload = "NoSuchUpload"

// Error is a failed operation. errors.Is finds its Kind, and also
// context.Canceled or context.DeadlineExceeded when the caller's context
// ended.
type Error struct {
	// Op is the operation, such as put.
	Op string
	// Key is the caller's key, without KeyPrefix. It is empty for an operation
	// on the bucket.
	Key string
	// Kind is one of the kinds of this package, or nil when the caller's
	// context was cancelled or its reader failed.
	Kind error
	// Status is the HTTP status, or 0 without an answer.
	Status int
	// Code is the S3 error code, such as SlowDown, or "" without one.
	Code string
	// RequestID identifies the request to the provider's support.
	RequestID string

	detail string
	cause  error
}

// Error describes the failure. It holds the key, and never a credential.
func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString("nanos3: " + e.Op)
	if e.Key != "" {
		fmt.Fprintf(&b, " %q", e.Key)
	}
	if e.Kind != nil {
		b.WriteString(": " + e.Kind.Error())
	}
	switch {
	case e.Status != 0 && e.Code != "":
		fmt.Fprintf(&b, " (%d %s)", e.Status, e.Code)
	case e.Status != 0:
		fmt.Fprintf(&b, " (%d)", e.Status)
	case e.Code != "":
		fmt.Fprintf(&b, " (%s)", e.Code)
	}
	if e.detail != "" {
		b.WriteString(": " + e.detail)
	}
	if e.cause != nil {
		b.WriteString(": " + e.cause.Error())
	}
	return b.String()
}

// Unwrap returns the kind and the cause.
func (e *Error) Unwrap() []error {
	var errs []error
	if e.Kind != nil {
		errs = append(errs, e.Kind)
	}
	if e.cause != nil {
		errs = append(errs, e.cause)
	}
	return errs
}

func invalid(op, key, detail string) *Error {
	return &Error{Op: op, Key: key, Kind: ErrInvalidArgument, detail: detail}
}

// answer is what the SDK's error says of the store's answer.
type answer struct {
	status                   int
	code, message, requestID string
}

func answerOf(err error) answer {
	var a answer
	if response, ok := errors.AsType[*smithyhttp.ResponseError](err); ok {
		a.status = response.HTTPStatusCode()
		if response.Response != nil && response.Response.Response != nil {
			a.requestID = response.Response.Header.Get("X-Amz-Request-Id")
		}
	}
	if api, ok := errors.AsType[smithy.APIError](err); ok && api.ErrorCode() != "UnknownError" {
		// UnknownError is the SDK's word for an answer without a body.
		a.code, a.message = api.ErrorCode(), api.ErrorMessage()
	}
	return a
}

// storeError turns an error of the SDK into an *Error. It copies what it needs
// and does not wrap the SDK's error. ctx is the caller's context.
func storeError(ctx context.Context, op, key string, err error) *Error {
	if own, ok := errors.AsType[*Error](err); ok {
		return own
	}
	a := answerOf(err)
	e := &Error{Op: op, Key: key, Status: a.status, Code: a.code, RequestID: a.requestID}
	if a.code != "" || a.status >= http.StatusMultipleChoices {
		e.Kind, e.detail = kindOf(a.status, a.code, key == ""), a.message
		return e
	}
	if cause := ctx.Err(); cause != nil {
		e.cause = cause
		if errors.Is(cause, context.DeadlineExceeded) {
			e.Kind = ErrUnavailable
		}
		return e
	}
	_, sent := errors.AsType[*smithyhttp.RequestSendError](err)
	switch {
	case a.status != 0 && notS3(err):
		e.Kind, e.detail = ErrRejected, "the answer is not an S3 answer; check the endpoint"
	case a.status == 0 && !sent && !isNetError(err):
		e.Kind, e.detail = ErrRejected, "the request was not sent: "+err.Error()
	default:
		e.Kind, e.detail = ErrUnavailable, transportDetail(err)
	}
	return e
}

// readError is storeError for the body of an answer.
func readError(ctx context.Context, op, key string, err error) *Error {
	e := &Error{Op: op, Key: key, Kind: ErrUnavailable}
	switch cause := ctx.Err(); {
	case cause == nil:
		e.detail = transportDetail(err)
	case errors.Is(cause, context.DeadlineExceeded):
		e.cause = cause
	default:
		e.Kind, e.cause = nil, cause
	}
	return e
}

// kindOf classifies an answer: by its code, then by its status. onBucket is
// true for an operation without a key, where 404 means the bucket.
func kindOf(status int, code string, onBucket bool) error {
	switch code {
	case "NoSuchBucket":
		return ErrBucketNotFound
	case "NoSuchKey":
		return ErrNotFound
	case codeNoSuchUpload:
		// The upload is gone: another attempt completed it, or the store
		// expired it. The object may exist, so this is not ErrNotFound.
		return ErrUnavailable
	case "PreconditionFailed":
		return ErrPreconditionFailed
	case "ConditionalRequestConflict", "OperationAborted", "SlowDown", "InternalError",
		"ServiceUnavailable", "RequestTimeout", "Throttling", "ThrottlingException", "TooManyRequests":
		return ErrUnavailable
	case "AccessDenied", "InvalidAccessKeyId", "SignatureDoesNotMatch", "RequestTimeTooSkewed",
		"ExpiredToken", "InvalidToken":
		return ErrAccessDenied
	case "InsufficientStorage", "QuotaExceeded":
		return ErrFull
	case "InvalidRange":
		return ErrInvalidRange
	}
	switch {
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return ErrAccessDenied
	case status == http.StatusNotFound && onBucket:
		return ErrBucketNotFound
	case status == http.StatusNotFound:
		return ErrNotFound
	case status == http.StatusPreconditionFailed:
		return ErrPreconditionFailed
	case status == http.StatusRequestedRangeNotSatisfiable:
		return ErrInvalidRange
	case status == http.StatusInsufficientStorage:
		return ErrFull
	case status == http.StatusNotImplemented: // A header or an operation; another attempt does not help.
		return ErrRejected
	case status == http.StatusRequestTimeout, status == http.StatusTooManyRequests,
		status >= http.StatusInternalServerError:
		return ErrUnavailable
	}
	return ErrRejected
}

// notS3 reports whether a successful answer could not be decoded, and not
// because the connection broke in the middle of it.
func notS3(err error) bool {
	if errors.Is(err, io.ErrUnexpectedEOF) || isNetError(err) {
		return false
	}
	_, syntax := errors.AsType[*xml.SyntaxError](err)
	_, decode := errors.AsType[*smithy.DeserializationError](err)
	return syntax || decode
}

func isNetError(err error) bool {
	_, ok := errors.AsType[net.Error](err)
	return ok
}

// transportDetail describes a failed connection without the request URL and
// the local port. The readiness log repeats a line only when its text changes.
func transportDetail(err error) string {
	if errors.Is(err, errAttemptTimeout) {
		return errAttemptTimeout.Error()
	}
	if op, ok := errors.AsType[*net.OpError](err); ok {
		return op.Op + ": " + op.Err.Error()
	}
	if u, ok := errors.AsType[*url.Error](err); ok {
		return u.Err.Error()
	}
	return err.Error()
}
